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
#define QUICK_MS 100 // two reports in a row that arrive this fast: the link is good enough for a finger to go down
#define HELD_MS 55000 // how long a drag may leave its finger down
#define LIFT_MS 5000 // the one that lifts the fingers: longer than a link lives without a word

void ble_store_config_init(void); // has no header

static atomic_int phone = -1; // the connection that takes the reports
static int64_t pairing_until;

// Each device pairs with an address of its own, and only the address of the one that is wanted is on the air. The others do
// not see the board: otherwise they keep connecting to it, or ask their users to pair again.
typedef struct { ble_addr_t who; uint8_t tag; } known; // type 255: nobody
#define KNOWN 8
static struct { known all[KNOWN]; uint8_t wanted, next; } kept; // next: the tag for a new device, not used before
static uint8_t address[6]; // the one with tag 0
static SemaphoreHandle_t showing;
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

static atomic_uint links; // how many have ended
static int event(struct ble_gap_event *e, void *arg);

static void address_of(uint8_t tag, uint8_t out[6]) {
    memcpy(out, address, 6);
    out[0] ^= tag;
}

// Is on the air for the device that is wanted, or for a new one, until that is here.
static void show(void) {
    static const ble_uuid16_t hid[] = {BLE_UUID16_INIT(0x1812), BLE_UUID16_INIT(0x180f)};
    struct ble_hs_adv_fields f = {.flags = BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP, .uuids16 = hid, .num_uuids16 = 2,
                                  .uuids16_is_complete = 1, .appearance = 0x03c2, .appearance_is_present = 1}; // a mouse
    struct ble_hs_adv_fields named = {.name = (const uint8_t *)NAME, .name_len = strlen(NAME), .name_is_complete = 1};
    struct ble_gap_adv_params p = {.conn_mode = BLE_GAP_CONN_MODE_UND, .disc_mode = BLE_GAP_DISC_MODE_GEN};
    xSemaphoreTake(showing, portMAX_DELAY);
    ble_gap_adv_stop();
    int64_t left = pairing_until - esp_timer_get_time();
    const known *w = &kept.all[kept.wanted];
    if (phone < 0 && (left > 0 || w->who.type != 255)) {
        uint8_t a[6];
        address_of(left > 0 ? kept.next : w->tag, a);
        int e = ble_hs_id_set_rnd(a);
        ble_gap_adv_set_fields(&f);
        ble_gap_adv_rsp_set_fields(&named);
        if (!e) e = ble_gap_adv_start(BLE_OWN_ADDR_RANDOM, NULL, left > 0 ? left / 1000 + 1 : BLE_HS_FOREVER, &p, event, NULL);
        if (e) ESP_LOGE(TAG, "not on the air: %d", e);
    }
    xSemaphoreGive(showing);
}

static void save(void) {
    nvs_handle_t h;
    if (nvs_open("board", NVS_READWRITE, &h) != ESP_OK) return;
    nvs_set_blob(h, "known", &kept, sizeof kept);
    nvs_commit(h);
    nvs_close(h);
}

static known *find(const ble_addr_t *who) {
    for (known *k = kept.all; k < kept.all + KNOWN; k++)
        if (k->who.type != 255 && !ble_addr_cmp(&k->who, who)) return k;
    return NULL;
}

// A new device takes a free place, or one of a device that was never registered.
static bool take(const ble_addr_t *who) {
    known *k = find(who);
    for (known *f = kept.all; !k && f < kept.all + KNOWN; f++)
        if (f->who.type == 255) k = f;
    for (known *f = kept.all; !k && f < kept.all + KNOWN; f++)
        if (!devices_know((uint8_t *)&f->who)) ble_store_util_delete_peer(&f->who), k = f;
    if (!k) return false;
    *k = (known){*who, kept.next};
    kept.wanted = k - kept.all;
    kept.next = kept.next == 255 ? 1 : kept.next + 1;
    pairing_until = 0;
    save();
    return true;
}

// Every how many 1.25 ms the two talk. Often, because Wi-Fi spoils some of it, and Android takes a finger that it has not
// heard of for 40 ms for one that stands still: a flick then has no speed. On a weak link 4 s may pass without a word.
static int wish;
static void pace(int interval) {
    wish = interval;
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
        show(); // until it has shown who it is
        break;
    case BLE_GAP_EVENT_ADV_COMPLETE:
        show();
        break;
    case BLE_GAP_EVENT_DISCONNECT:
        ESP_LOGI(TAG, "the phone left, reason 0x%x", e->disconnect.reason);
        if (phone == e->disconnect.conn.conn_handle) {
            phone = -1;
            links++;
        }
        show();
        break;
    case BLE_GAP_EVENT_CONN_UPDATE:
        if (!ble_gap_conn_find(e->conn_update.conn_handle, &d))
            ESP_LOGI(TAG, "pace: every %d us, latency %d, status %d", d.conn_itvl * 1250, d.conn_latency, e->conn_update.status);
        // Both asked for a change at once: that is no refusal, so ask again. But some take no less than 11.25 or 15 ms.
        if (e->conn_update.status && phone >= 0) pace(e->conn_update.status == BLE_HS_HCI_ERR(BLE_ERR_DIFF_TRANS_COLL) ? wish : 12);
        // An iPad then goes to a latency of 4 by itself, and refuses every wish for less.
        break;
    case BLE_GAP_EVENT_ENC_CHANGE:
        if (e->enc_change.status || ble_gap_conn_find(e->enc_change.conn_handle, &d)) {
            ESP_LOGW(TAG, "no encryption: %d", e->enc_change.status);
            break;
        }
        const known *k = find(&d.peer_id_addr);
        uint8_t new[6], its[6];
        address_of(kept.next, new);
        if (k) address_of(k->tag, its);
        if (pairing() && !memcmp(d.our_ota_addr.val, new, 6)) {
            if (!take(&d.peer_id_addr)) {
                ESP_LOGW(TAG, "no place for another device");
                ble_gap_terminate(e->enc_change.conn_handle, BLE_ERR_REM_USER_CONN_TERM);
                break;
            }
            devices_session_over();
            ESP_LOGI(TAG, "paired");
        } else if (pairing() || !k || k != &kept.all[kept.wanted] || memcmp(d.our_ota_addr.val, its, 6)) {
            ESP_LOGW(TAG, "not the device that is wanted");
            if (!k) ble_store_util_delete_peer(&d.peer_id_addr);
            ble_gap_terminate(e->enc_change.conn_handle, BLE_ERR_REM_USER_CONN_TERM);
            break;
        }
        int before = atomic_exchange(&phone, e->enc_change.conn_handle);
        if (before >= 0 && before != phone) ble_gap_terminate(before, BLE_ERR_REM_USER_CONN_TERM);
        show(); // no more
        pace(6);
        break;
    case BLE_GAP_EVENT_REPEAT_PAIRING: // it has forgotten us, or somebody uses its address
        if (!pairing()) return BLE_GAP_REPEAT_PAIRING_IGNORE;
        if (!ble_gap_conn_find(e->repeat_pairing.conn_handle, &d)) {
            ble_store_util_delete_peer(&d.peer_id_addr);
        }
        return BLE_GAP_REPEAT_PAIRING_RETRY;
    case BLE_GAP_EVENT_PHY_UPDATE_COMPLETE:
        ESP_LOGI(TAG, "mode: %d and %d, status %d", e->phy_updated.tx_phy, e->phy_updated.rx_phy, e->phy_updated.status);
        break;
    case BLE_GAP_EVENT_SUBSCRIBE:
        ESP_LOGI(TAG, "takes reports of %d: %d", e->subscribe.attr_handle, e->subscribe.cur_notify);
        break;
    }
    return 0;
}

static void synced(void) { show(); }

static void host(void *arg) {
    nimble_port_run();
    nimble_port_freertos_deinit();
}

uint16_t ble_hs_hci_get_avail_pkts(void); // NimBLE's own: free places in the radio's queue
static uint16_t places;                   // all of them
static int64_t delivered;                 // when the last report was
static int longest;                       // ms between two of this action's
static int64_t held_since;                // the last action's end
static int held;                          // the most that one of them came later than it should, after the one before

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

// The radio is shared with the video, and now and then nothing gets through for a while. A finger that is down then stays down,
// and a tap becomes a long press. So before it goes down, reports without a finger show whether the link is quick.
static bool quick(void) {
    static const hands_report none = {.id = HANDS_TOUCH, .len = 31};
    int64_t start = esp_timer_get_time();
    for (int good = 0; good < 2;) {
        int64_t t = esp_timer_get_time();
        if (t - start > 3000000 || !send(&none, LIFT_MS)) return false;
        good = esp_timer_get_time() - t > QUICK_MS * 1000 ? 0 : good + 1;
    }
    return true;
}

int touch_held(void) { return held; }

static const char *run(const char *line, size_t width, size_t height, int turn) {
    bool down = hands_held(); // then a report without a finger would lift it
    const char *wrong = hands_start(line, width, height, turn);
    // A report that waits for the decoder comes too late, and Android sees a finger that stands still.
    UBaseType_t usual = uxTaskPriorityGet(NULL);
    vTaskPrioritySet(NULL, PRIORITY);
    places = ble_hs_hci_get_avail_pkts();
    held = 0;
    if (!wrong && !down && !quick()) wrong = "nothing was touched: the Bluetooth link is too slow just now.\nNEXT: Try again. If it stays so, ask the user to bring the device closer to the board.";
    int64_t start = esp_timer_get_time();
    delivered = longest = 0;
    uint32_t last = 0;
    for (hands_report r; !wrong && hands_next(&r); last = r.at) {
        int64_t before = delivered;
        int64_t early = start + r.at * 1000LL - esp_timer_get_time();
        if (early > 0) vTaskDelay(pdMS_TO_TICKS((early + 999) / 1000));
        else if (early < -20000) start -= early; // the link held it up: go on at the right pace from here
        if (!send(&r, SEND_MS)) {
            wrong = "the Bluetooth link broke off in the middle of the action.\nNEXT: Take a screenshot before you go on.";
            let_go(r);
        }
        int more = before ? (delivered - before) / 1000 - (int)(r.at - last) : 0;
        if (more > held) held = more;
    }
    ESP_LOGI(TAG, "%s; at most %d ms between two reports", wrong ?: "done", longest);
    vTaskPrioritySet(NULL, usual);
    return wrong;
}

const char *touch_do(const char *line) {
    if (!strncmp(line, "orientation ", 12)) return devices_orientation(line + 12);
    if (phone < 0) return "no device is connected over Bluetooth. Nothing was sent.\nNEXT: Call connect: it says what the user must do.";
    int turn;
    const char *stranger = devices_turn(&turn);
    if (stranger) return stranger;
    size_t width, height;
    if (!screen_size(&width, &height)) return "the device does not mirror its screen. Nothing was sent.\nNEXT: Call connect: it says what the user must do.";
    xSemaphoreTake(one, portMAX_DELAY);
    static unsigned link; // the one on which a finger may be down
    if (link != links) hands_forget();
    link = links;
    bool on = !strncmp(line, "drag ", 5) || !strcmp(line, "lift");
    const char *wrong = hands_held() && !on ? run("lift", width, height, turn) : NULL;
    if (!wrong) wrong = run(line, width, height, turn);
    held_since = esp_timer_get_time();
    xSemaphoreGive(one);
    return wrong;
}

// Now and then: a finger does not stay down for ever.
void touch_watch(void) {
    if (xSemaphoreTake(one, 0)) { // or an action is going on, which starts the time anew
        bool long_ago = hands_held() && esp_timer_get_time() - held_since > HELD_MS * 1000LL;
        xSemaphoreGive(one);
        if (long_ago) touch_do("lift");
    }
    int8_t dbm;
    uint8_t out = 0, in = 0;
    if (phone < 0 || !screen_size(&(size_t){0}, &(size_t){0}) || ble_gap_conn_rssi(phone, &dbm)) return;
    ble_gap_read_le_phy(phone, &out, &in);
    ESP_LOGI(TAG, "signal %d dBm, mode %d and %d", dbm, out, in);
}

_Static_assert(sizeof(ble_addr_t) == 7, "devices.c takes it as 7 bytes");

bool touch_device(uint8_t a[7]) {
    struct ble_gap_conn_desc d;
    if (phone < 0 || ble_gap_conn_find(phone, &d)) return false;
    memcpy(a, &d.peer_id_addr, 7);
    return true;
}

// Touches must never go to one device while the picture is of another.
static void leave(void) {
    air_end();
    sink_end();
    if (phone >= 0) ble_gap_terminate(phone, BLE_ERR_REM_USER_CONN_TERM);
}

bool touch_expect(const uint8_t a[7]) {
    known *k = find((const ble_addr_t *)a);
    if (!k) return false;
    pairing_until = 0;
    kept.wanted = k - kept.all;
    save();
    leave();
    show();
    return true;
}

void touch_forget(const uint8_t a[7]) {
    ble_addr_t gone;
    memcpy(&gone, a, 7);
    known *k = find(&gone);
    if (k) {
        k->who.type = 255;
        save();
        if (k == &kept.all[kept.wanted]) leave();
        show();
    }
    ble_store_util_delete_peer(&gone);
}

void touch_pair(void) {
    pairing_until = esp_timer_get_time() + PAIRING_MS * 1000LL;
    leave();
    show();
    ESP_LOGI(TAG, "a new device may pair now");
}

void touch_start(void) {
    devices_start();
    one = xSemaphoreCreateMutex();
    showing = xSemaphoreCreateMutex();
    for (int i = 0; i < KNOWN; i++) kept.all[i].who.type = 255;
    kept.next = 1;
    nvs_handle_t h;
    if (nvs_open("board", NVS_READONLY, &h) == ESP_OK) {
        size_t n = sizeof kept, m = sizeof kept.all[0].who;
        if (nvs_get_blob(h, "known", &kept, &n) != ESP_OK) nvs_get_blob(h, "owner", &kept.all[0].who, &m); // from before there were several
        nvs_close(h);
    }
    bool none = true;
    for (int i = 0; i < KNOWN; i++) none &= kept.all[i].who.type == 255;
    if (none) pairing_until = esp_timer_get_time() + PAIRING_MS * 1000LL;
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
