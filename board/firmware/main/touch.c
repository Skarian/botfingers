#include "app.h"
#include "hands.h"
#include "esp_log.h"
#include "esp_mac.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "host/ble_hs.h"
#include "host/util/util.h"
#include "nimble/nimble_port.h"
#include "nimble/nimble_port_freertos.h"
#include "nvs.h"
#include "services/gap/ble_svc_gap.h"
#include "services/gatt/ble_svc_gatt.h"
#include <stdatomic.h>
#include <string.h>

// The phone's Bluetooth touch screen and keyboard. What fingers do is worked out in board/hands; this is the radio's side.

static const char *TAG = "touch";
#define PAIRING_MS (3 * 60 * 1000)
#define LATE_MS 25  // half of what makes Android forget a finger's speed, and some
#define PRIORITY 18 // above the video
#define SEND_MS 1000 // how long a report may take
#define LIFT_MS 5000 // the one that lifts the fingers: longer than a link lives without a word

void ble_store_config_init(void); // has no header

static uint8_t address[6];
static atomic_int phone = -1; // the connection that takes the reports
static ble_addr_t owner;      // who may; its type is 255 while there is none
static ble_addr_t afresh;     // the last one that paired again
static int64_t pairing_until;
static uint16_t inputs[4]; // by report id
static SemaphoreHandle_t one; // action at a time

static bool pairing(void) { return esp_timer_get_time() < pairing_until; }

// What each characteristic holds; the argument of `value` is one of these.
enum { MAP, INFO, CONTROL, MODE, TOUCH_IN, KEYS_IN, MEDIA_IN, LIGHTS, COUNT, PNP, MAKER, BATTERY, REFERENCE = 0x100 };

static int value(uint16_t conn, uint16_t handle, struct ble_gatt_access_ctxt *c, void *arg) {
    static const uint8_t none[31], info[] = {0x11, 1, 0, 3}, mode = 1, count = HANDS_FINGERS, full = 100;
    static const uint8_t pnp[] = {2, 0x3a, 0x30, 0x1f, 0x84, 1, 1}; // the USB identity of firmware/usb_id.h
    // The report that a characteristic holds: its id, and input 1, output 2, feature 3.
    static const uint8_t refs[][2] = {[TOUCH_IN] = {HANDS_TOUCH, 1}, [KEYS_IN] = {HANDS_KEYS, 1}, [MEDIA_IN] = {HANDS_MEDIA, 1},
                                      [LIGHTS] = {HANDS_KEYS, 2}, [COUNT] = {HANDS_TOUCH, 3}};
    if (c->op == BLE_GATT_ACCESS_OP_WRITE_CHR || c->op == BLE_GATT_ACCESS_OP_WRITE_DSC) return 0;
    const void *p = none;
    size_t n = 0;
    int what = (int)arg;
    if (what & REFERENCE) p = refs[what & 0xff], n = 2;
    else
        switch (what) {
        case MAP: p = hands_map, n = hands_map_len; break;
        case INFO: p = info, n = sizeof info; break;
        case MODE: p = &mode, n = 1; break;
        case TOUCH_IN: n = 31; break;
        case KEYS_IN: n = 8; break;
        case MEDIA_IN: n = 2; break;
        case LIGHTS: n = 1; break;
        case COUNT: p = &count, n = 1; break;
        case PNP: p = pnp, n = sizeof pnp; break;
        case MAKER: p = "botfingers", n = 10; break;
        case BATTERY: p = &full, n = 1; break; // it has none, and 0 would show as an empty one
        }
    return os_mbuf_append(c->om, p, n) ? BLE_ATT_ERR_INSUFFICIENT_RES : 0;
}

#define READ BLE_GATT_CHR_F_READ
#define SAFE (READ | BLE_GATT_CHR_F_READ_ENC)
#define INPUT (SAFE | BLE_GATT_CHR_F_NOTIFY)
#define OUTPUT (SAFE | BLE_GATT_CHR_F_WRITE | BLE_GATT_CHR_F_WRITE_ENC)
#define HAS(id, what, how, ...) {.uuid = BLE_UUID16_DECLARE(id), .access_cb = value, .arg = (void *)(what), .flags = (how), ##__VA_ARGS__}
#define REPORT(what, how, ...)                                                                                                  \
    HAS(0x2a4d, what, how, .descriptors = (struct ble_gatt_dsc_def[]){{.uuid = BLE_UUID16_DECLARE(0x2908), .access_cb = value,  \
        .arg = (void *)(what | REFERENCE), .att_flags = BLE_ATT_F_READ | BLE_ATT_F_READ_ENC}, {0}}, ##__VA_ARGS__)

static const struct ble_gatt_svc_def services[] = {
    {.type = BLE_GATT_SVC_TYPE_PRIMARY, .uuid = BLE_UUID16_DECLARE(0x180a), .characteristics = (struct ble_gatt_chr_def[]){
        HAS(0x2a50, PNP, READ), HAS(0x2a29, MAKER, READ), {0}}},
    {.type = BLE_GATT_SVC_TYPE_PRIMARY, .uuid = BLE_UUID16_DECLARE(0x1812), .characteristics = (struct ble_gatt_chr_def[]){
        HAS(0x2a4a, INFO, READ), HAS(0x2a4b, MAP, READ), HAS(0x2a4c, CONTROL, BLE_GATT_CHR_F_WRITE_NO_RSP),
        HAS(0x2a4e, MODE, READ | BLE_GATT_CHR_F_WRITE_NO_RSP),
        REPORT(TOUCH_IN, INPUT, .val_handle = &inputs[HANDS_TOUCH]), REPORT(KEYS_IN, INPUT, .val_handle = &inputs[HANDS_KEYS]),
        REPORT(MEDIA_IN, INPUT, .val_handle = &inputs[HANDS_MEDIA]),
        REPORT(LIGHTS, OUTPUT | BLE_GATT_CHR_F_WRITE_NO_RSP), REPORT(COUNT, OUTPUT), {0}}},
    {.type = BLE_GATT_SVC_TYPE_PRIMARY, .uuid = BLE_UUID16_DECLARE(0x180f), .characteristics = (struct ble_gatt_chr_def[]){
        HAS(0x2a19, BATTERY, READ | BLE_GATT_CHR_F_NOTIFY), {0}}},
    {0},
};

static int event(struct ble_gap_event *e, void *arg);

static void show(void) {
    static const ble_uuid16_t hid[] = {BLE_UUID16_INIT(0x1812), BLE_UUID16_INIT(0x180f)};
    struct ble_hs_adv_fields f = {.flags = BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP, .uuids16 = hid, .num_uuids16 = 2,
                                  .uuids16_is_complete = 1, .appearance = 0x03c2, .appearance_is_present = 1}; // a mouse
    struct ble_hs_adv_fields named = {.name = (const uint8_t *)NAME, .name_len = strlen(NAME), .name_is_complete = 1};
    struct ble_gap_adv_params p = {.conn_mode = BLE_GAP_CONN_MODE_UND, .disc_mode = BLE_GAP_DISC_MODE_GEN};
    ble_gap_adv_set_fields(&f);
    ble_gap_adv_rsp_set_fields(&named);
    // Beside a device that is here, only while another may pair.
    int32_t ms = phone < 0 ? BLE_HS_FOREVER : (pairing_until - esp_timer_get_time()) / 1000;
    if (ms <= 0) return;
    ble_gap_adv_stop();
    int e = ble_gap_adv_start(BLE_OWN_ADDR_RANDOM, NULL, ms, &p, event, NULL);
    if (e && e != BLE_HS_EALREADY) ESP_LOGE(TAG, "not on the air: %d", e);
}

static void remember(const ble_addr_t *who) {
    owner = *who;
    nvs_handle_t h;
    if (nvs_open("board", NVS_READWRITE, &h) != ESP_OK) return;
    nvs_set_blob(h, "owner", &owner, sizeof owner);
    nvs_commit(h);
    nvs_close(h);
}

// Every how many 1.25 ms the two talk. Often, because Wi-Fi spoils some of it, and Android takes a finger that it has not
// heard of for 40 ms for one that stands still: a flick then has no speed. On a weak link 4 s may pass without a word.
static void pace(int interval) {
    struct ble_gap_upd_params p = {.itvl_min = interval > 9 ? 9 : interval, .itvl_max = interval, .latency = 0, .supervision_timeout = 400};
    ble_gap_update_params(phone, &p);
}

static int event(struct ble_gap_event *e, void *arg) {
    struct ble_gap_conn_desc d;
    switch (e->type) {
    case BLE_GAP_EVENT_CONNECT:
        if (e->connect.status) {
            show();
            break;
        }
        ESP_LOGI(TAG, "somebody is here");
        if (pairing()) show();
        break;
    case BLE_GAP_EVENT_ADV_COMPLETE:
        show();
        break;
    case BLE_GAP_EVENT_DISCONNECT:
        ESP_LOGI(TAG, "the phone left, reason 0x%x", e->disconnect.reason);
        if (phone == e->disconnect.conn.conn_handle) phone = -1;
        show();
        break;
    case BLE_GAP_EVENT_CONN_UPDATE:
        if (!ble_gap_conn_find(e->conn_update.conn_handle, &d))
            ESP_LOGI(TAG, "pace: every %d us, latency %d, status %d", d.conn_itvl * 1250, d.conn_latency, e->conn_update.status);
        if (e->conn_update.status && phone >= 0) pace(12); // some take no less than 11.25 or 15 ms
        // An iPad then goes to a latency of 4 by itself, and refuses every wish for less.
        break;
    case BLE_GAP_EVENT_ENC_CHANGE:
        if (e->enc_change.status || ble_gap_conn_find(e->enc_change.conn_handle, &d)) {
            ESP_LOGW(TAG, "no encryption: %d", e->enc_change.status);
            break;
        }
        if (ble_addr_cmp(&d.peer_id_addr, &owner)) {
            bool known = devices_know((uint8_t *)&d.peer_id_addr), new = !known || (pairing() && !ble_addr_cmp(&d.peer_id_addr, &afresh));
            if (known && !new) { // it comes back by itself, but another one is wanted now
                ble_gap_terminate(e->enc_change.conn_handle, BLE_ERR_REM_USER_CONN_TERM);
                break;
            }
            if (!pairing()) {
                ESP_LOGW(TAG, "a stranger wanted to pair");
                ble_store_util_delete_peer(&d.peer_id_addr);
                ble_gap_terminate(e->enc_change.conn_handle, BLE_ERR_REM_USER_CONN_TERM);
                break;
            }
            remember(&d.peer_id_addr);
            pairing_until = 0;
            afresh.type = 255;
            devices_session_over();
            ESP_LOGI(TAG, "paired");
        }
        int before = atomic_exchange(&phone, e->enc_change.conn_handle);
        if (before >= 0 && before != phone) ble_gap_terminate(before, BLE_ERR_REM_USER_CONN_TERM);
        pace(6);
        break;
    case BLE_GAP_EVENT_REPEAT_PAIRING: // it has forgotten us, or somebody uses its address
        if (!pairing()) return BLE_GAP_REPEAT_PAIRING_IGNORE;
        if (!ble_gap_conn_find(e->repeat_pairing.conn_handle, &d)) {
            afresh = d.peer_id_addr;
            ble_store_util_delete_peer(&d.peer_id_addr);
        }
        return BLE_GAP_REPEAT_PAIRING_RETRY;
    case BLE_GAP_EVENT_SUBSCRIBE:
        ESP_LOGI(TAG, "takes reports of %d: %d", e->subscribe.attr_handle, e->subscribe.cur_notify);
        break;
    }
    return 0;
}

static void synced(void) {
    ble_hs_id_set_rnd(address);
    show();
}

static void host(void *arg) {
    nimble_port_run();
    nimble_port_freertos_deinit();
}

uint16_t ble_hs_hci_get_avail_pkts(void); // NimBLE's own: free places in the radio's queue
static uint16_t places;                   // all of them
static int64_t delivered;                 // when the last report was
static int longest;                       // ms between two of this action's

// Returns when the phone has it: only so the next ones keep their distance after a delay.
static bool send(const hands_report *r, int ms) {
    int64_t t = esp_timer_get_time();
    for (bool sent = false; phone >= 0 && esp_timer_get_time() - t < ms * 1000LL; vTaskDelay(1)) {
        if (!sent) {
            struct os_mbuf *m = ble_hs_mbuf_from_flat(r->data, r->len);
            int e = m ? ble_gatts_notify_custom(phone, inputs[r->id], m) : BLE_HS_ENOMEM;
            if (e && e != BLE_HS_ENOMEM) return false;
            sent = !e;
        }
        if (sent && ble_hs_hci_get_avail_pkts() >= places) {
            int64_t now = esp_timer_get_time();
            int gap = delivered ? (now - delivered) / 1000 : 0;
            if (gap > longest) longest = gap;
            if (gap > LATE_MS) hands_late();
            delivered = now;
            return true;
        }
    }
    return false;
}

// Nothing may stay down after an action that broke off. Each finger is first lifted where it was, and only then is none there:
// an iPad takes a finger that is just missing for one that still stands there.
static void let_go(hands_report last) {
    if (last.id == HANDS_TOUCH) {
        for (int i = 0; i < HANDS_FINGERS; i++) last.data[i * 6] &= ~1;
        send(&last, LIFT_MS);
    }
    static const hands_report up[] = {{.id = HANDS_TOUCH, .len = 31}, {.id = HANDS_KEYS, .len = 8}, {.id = HANDS_MEDIA, .len = 2}};
    for (int i = 0; i < 3; i++) send(&up[i], LIFT_MS);
}

const char *touch_do(const char *line) {
    if (!strncmp(line, "orientation ", 12)) return devices_orientation(line + 12);
    if (phone < 0) return "no device is connected over Bluetooth";
    int turn;
    const char *stranger = devices_turn(&turn);
    if (stranger) return stranger;
    size_t width, height;
    if (!screen_size(&width, &height)) return "no picture yet";
    xSemaphoreTake(one, portMAX_DELAY);
    const char *wrong = hands_start(line, width, height, turn);
    // A report that waits for the decoder comes too late, and Android sees a finger that stands still.
    UBaseType_t usual = uxTaskPriorityGet(NULL);
    vTaskPrioritySet(NULL, PRIORITY);
    int64_t start = esp_timer_get_time();
    places = ble_hs_hci_get_avail_pkts();
    delivered = longest = 0;
    for (hands_report r; !wrong && hands_next(&r);) {
        int64_t early = start + r.at * 1000LL - esp_timer_get_time();
        if (early > 0) vTaskDelay(pdMS_TO_TICKS((early + 999) / 1000));
        else if (early < -20000) start -= early; // the link held it up: go on at the right pace from here
        if (!send(&r, SEND_MS)) {
            wrong = "the Bluetooth link broke off in the middle: look at the screen before you go on";
            let_go(r);
        }
    }
    ESP_LOGI(TAG, "%s; at most %d ms between two reports", wrong ?: "done", longest);
    vTaskPrioritySet(NULL, usual);
    xSemaphoreGive(one);
    return wrong;
}

_Static_assert(sizeof(ble_addr_t) == 7, "devices.c takes it as 7 bytes");

bool touch_device(uint8_t a[7]) {
    struct ble_gap_conn_desc d;
    if (phone < 0 || ble_gap_conn_find(phone, &d)) return false;
    memcpy(a, &d.peer_id_addr, 7);
    return true;
}

static void leave(void) {
    if (phone >= 0) ble_gap_terminate(phone, BLE_ERR_REM_USER_CONN_TERM);
}

void touch_expect(const uint8_t a[7]) {
    remember((const ble_addr_t *)a);
    leave();
}

void touch_forget(const uint8_t a[7]) {
    ble_addr_t gone;
    memcpy(&gone, a, 7);
    if (!ble_addr_cmp(&gone, &owner)) {
        remember(&(ble_addr_t){.type = 255});
        leave();
    }
    ble_store_util_delete_peer(&gone);
}

void touch_pair(void) {
    pairing_until = esp_timer_get_time() + PAIRING_MS * 1000LL;
    show();
    ESP_LOGI(TAG, "a phone may pair now");
}

void touch_start(void) {
    devices_start();
    one = xSemaphoreCreateMutex();
    nvs_handle_t h;
    size_t n = sizeof owner;
    owner.type = 255;
    if (nvs_open("board", NVS_READONLY, &h) == ESP_OK) {
        nvs_get_blob(h, "owner", &owner, &n);
        nvs_close(h);
    }
    if (owner.type == 255) pairing_until = esp_timer_get_time() + PAIRING_MS * 1000LL;
    // Not the address of the normal firmware, which the user's devices know.
    esp_read_mac(address, ESP_MAC_BT);
    address[0] ^= 0x5a;
    address[5] = (address[5] ^ 0x3c) | 0xc0; // a random static one

    ESP_ERROR_CHECK(nimble_port_init());
    ble_hs_cfg.sync_cb = synced;
    ble_hs_cfg.store_status_cb = ble_store_util_status_rr;
    ble_hs_cfg.sm_io_cap = BLE_SM_IO_CAP_NO_IO;
    ble_hs_cfg.sm_bonding = 1;
    ble_hs_cfg.sm_sc = 1;
    ble_hs_cfg.sm_our_key_dist = ble_hs_cfg.sm_their_key_dist = BLE_SM_PAIR_KEY_DIST_ENC | BLE_SM_PAIR_KEY_DIST_ID;
    ble_svc_gap_init();
    ble_svc_gatt_init();
    ble_svc_gap_device_name_set(NAME);
    ble_svc_gap_device_appearance_set(0x03c2);
    configASSERT(!ble_gatts_count_cfg(services) && !ble_gatts_add_svcs(services));
    ble_store_config_init();
    ble_att_set_preferred_mtu(185);
    nimble_port_freertos_init(host);
}
