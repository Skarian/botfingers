#include "app.h"
#include "esp_heap_caps.h"
#include "esp_log.h"
#include "esp_timer.h"
#include "esp_wifi.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/task.h"
#include <string.h>

// ESP-IDF has no Wi-Fi Direct. Its access point becomes a group by three things added here: the P2P and WFD elements in
// its own beacons and probe responses, probe responses to the name phones search for ("DIRECT-", which the driver leaves
// unanswered because it is not our name), and an answer to the "provision discovery" request a phone sends before joining.

static const char *TAG = "p2p";
static uint8_t self[6];
static void (*on_press)(void);
static volatile bool active; // the button is "pressed": a phone asked to join
static QueueHandle_t queue;
static volatile int heard, heard_p2p, dropped;

typedef struct {
    uint16_t len;
    int8_t rssi;
    uint8_t data[600];
} frame_t;

#define PUSH_BUTTON 0x0080
#define DISPLAY_TYPE 0x00, 0x07, 0x00, 0x50, 0xF2, 0x04, 0x00, 0x01 // display, television

typedef struct {
    uint8_t *p, *end;
} buf_t;
static void put(buf_t *b, const void *d, size_t n) {
    configASSERT(b->p + n <= b->end);
    memcpy(b->p, d, n);
    b->p += n;
}
#define PUT(b, ...) do { const uint8_t d_[] = {__VA_ARGS__}; put(b, d_, sizeof d_); } while (0)

static void wps_attr(buf_t *b, uint16_t id, const void *d, uint16_t n) {
    PUT(b, id >> 8, id, n >> 8, n);
    put(b, d, n);
}
static uint8_t *ie_begin(buf_t *b, uint8_t o1, uint8_t o2, uint8_t o3, uint8_t type) {
    uint8_t *start = b->p;
    PUT(b, 0xDD, 0, o1, o2, o3, type);
    return start;
}
static void ie_end(buf_t *b, uint8_t *start) { start[1] = b->p - start - 2; }

static void put_p2p(buf_t *b, bool beacon) {
    uint8_t *ie = ie_begin(b, 0x50, 0x6F, 0x9A, 0x09);
    PUT(b, 2, 2, 0, 0x00, 0x01); // capability: group owner
    if (beacon) {
        PUT(b, 3, 6, 0); // device id
        put(b, self, 6);
    } else {
        uint16_t n = 6 + 2 + 8 + 1 + 4 + strlen(NAME);
        PUT(b, 13, n, n >> 8); // device info
        put(b, self, 6);
        PUT(b, PUSH_BUTTON >> 8, PUSH_BUTTON & 0xff, DISPLAY_TYPE, 0);
        wps_attr(b, 0x1011, NAME, strlen(NAME));
    }
    ie_end(b, ie);
}

static void put_wfd(buf_t *b) {
    uint8_t *ie = ie_begin(b, 0x50, 0x6F, 0x9A, 0x0A);
    // Device information: a primary sink, free for a session; RTSP port 7236; 50 Mbit/s at most.
    PUT(b, 0, 0, 6, 0x00, 0x11, 0x1C, 0x44, 0x00, 0x32);
    ie_end(b, ie);
}

static void put_wps(buf_t *b) {
    uint8_t *ie = ie_begin(b, 0x00, 0x50, 0xF2, 0x04);
    static const uint8_t type[] = {DISPLAY_TYPE};
    uint8_t uuid[16] = "botfingers";
    memcpy(uuid + 10, self, 6);
    wps_attr(b, 0x104A, "\x10", 1); // version
    wps_attr(b, 0x1044, "\x02", 1); // configured
    if (active) {
        wps_attr(b, 0x1041, "\x01", 1);     // selected registrar
        wps_attr(b, 0x1012, "\x00\x04", 2); // password: push button
        wps_attr(b, 0x1053, "\x00\x80", 2);
    }
    wps_attr(b, 0x103B, "\x03", 1); // an access point
    wps_attr(b, 0x1047, uuid, 16);
    wps_attr(b, 0x1021, "botfingers", 10);
    wps_attr(b, 0x1023, "board", 5);
    wps_attr(b, 0x1024, "1", 1);
    wps_attr(b, 0x1042, "1", 1);
    wps_attr(b, 0x1054, type, 8);
    wps_attr(b, 0x1011, NAME, strlen(NAME));
    wps_attr(b, 0x1008, "\x00\x80", 2);
    wps_attr(b, 0x1049, "\x00\x37\x2A\x00\x01\x20", 6); // WPS 2.0
    ie_end(b, ie);
}

static void header(buf_t *b, uint8_t fc, const uint8_t *to) {
    PUT(b, fc, 0, 0, 0);
    put(b, to, 6);
    put(b, self, 6);
    put(b, self, 6);
    PUT(b, 0, 0);
}

static void send(const char *what, const uint8_t *f, size_t n) {
    esp_err_t e = esp_wifi_80211_tx(WIFI_IF_AP, f, n, true);
    if (e != ESP_OK) ESP_LOGW(TAG, "sending the %s: %s", what, esp_err_to_name(e));
}

static void probe_response(const uint8_t *to) {
    uint8_t f[700];
    buf_t b = {f, f + sizeof f};
    header(&b, 0x50, to);
    int64_t tsf = esp_wifi_get_tsf_time(WIFI_IF_AP);
    put(&b, &tsf, 8);
    PUT(&b, 100, 0, 0x31, 0x04); // beacon interval, capabilities
    PUT(&b, 0, strlen(SSID));
    put(&b, SSID, strlen(SSID));
    PUT(&b, 1, 8, 0x8B, 0x96, 0x82, 0x84, 0x0C, 0x18, 0x30, 0x60);
    PUT(&b, 3, 1, channel);
    PUT(&b, 42, 1, 0);
    // WPA2, AES, password. It must be byte for byte what the driver's beacon has, or phones drop the connection.
    PUT(&b, 48, 20, 1, 0, 0, 0x0F, 0xAC, 4, 1, 0, 0, 0x0F, 0xAC, 4, 1, 0, 0, 0x0F, 0xAC, 2, 0, 0);
    PUT(&b, 50, 4, 0x6C, 0x12, 0x24, 0x48);
    PUT(&b, 45, 26, 0x2C, 0x00, 0x17, 0xFF, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
    PUT(&b, 61, 22, channel, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
    PUT(&b, 0xDD, 24, 0x00, 0x50, 0xF2, 2, 1, 1, 0, 0, 0x03, 0xA4, 0, 0, 0x27, 0xA4, 0, 0, 0x42, 0x43, 0x5E, 0, 0x62, 0x32, 0x2F, 0);
    put_wps(&b);
    put_p2p(&b, false);
    put_wfd(&b);
    send("probe response", f, b.p - f);
}

static void provision_response(const uint8_t *to, uint8_t token, uint16_t method) {
    uint8_t f[200];
    buf_t b = {f, f + sizeof f};
    header(&b, 0xD0, to);
    PUT(&b, 4, 9, 0x50, 0x6F, 0x9A, 0x09, 8, token);
    uint8_t *ie = ie_begin(&b, 0x00, 0x50, 0xF2, 0x04);
    uint8_t m[] = {method >> 8, method};
    wps_attr(&b, 0x1008, m, 2);
    ie_end(&b, ie);
    put_wfd(&b);
    // It asks once and waits long for this answer, which is easily lost: it changes channels in between. One too many
    // does no harm.
    static const uint8_t pause[] = {0, 3, 7, 20, 40};
    for (int i = 0; i < sizeof pause; i++) {
        vTaskDelay(pdMS_TO_TICKS(pause[i]));
        send("provision response", f, b.p - f);
    }
}

// The WPS "config methods" the phone asks for, or 0.
static uint16_t asked_method(const uint8_t *p, const uint8_t *end) {
    for (; p + 2 <= end && p + 2 + p[1] <= end; p += 2 + p[1]) {
        if (p[0] != 0xDD || p[1] < 4 || memcmp(p + 2, "\x00\x50\xF2\x04", 4)) continue;
        const uint8_t *a = p + 6, *e = p + 2 + p[1];
        while (a + 4 <= e) {
            int id = a[0] << 8 | a[1], n = a[2] << 8 | a[3];
            if (a + 4 + n > e) break;
            if (id == 0x1008 && n == 2) return a[4] << 8 | a[5];
            a += 4 + n;
        }
    }
    return 0;
}

static void received(void *arg, wifi_promiscuous_pkt_type_t type) {
    const wifi_promiscuous_pkt_t *p = arg;
    const uint8_t *f = p->payload;
    int len = (int)p->rx_ctrl.sig_len - 4;
    if (type != WIFI_PKT_MGMT || len < 26) return;
    // Searches by name for a group, every action frame of Wi-Fi Direct, and all that is sent to us.
    bool probe = f[0] == 0x40 && f[24] == 0 && f[25] >= 7 && !memcmp(f + 26, "DIRECT-", 7);
    bool p2p = f[0] == 0xD0 && len >= 32 && f[24] == 4 && f[25] == 9 && !memcmp(f + 26, "\x50\x6F\x9A\x09", 4);
    bool ours = f[0] != 0x40 && !memcmp(f + 4, self, 6);
    if (f[0] == 0xD0) heard++;
    if (p2p) heard_p2p++;
    if (!probe && !p2p && !ours) return;
    static frame_t q; // only the Wi-Fi task comes here
    q.len = len < sizeof q.data ? len : sizeof q.data;
    q.rssi = p->rx_ctrl.rssi;
    memcpy(q.data, f, q.len);
    if (!xQueueSend(queue, &q, 0)) dropped++;
}

static void worker(void *arg) {
    static frame_t f;
    static uint8_t last[6];
    static int64_t last_at;
    for (;;) {
        xQueueReceive(queue, &f, portMAX_DELAY);
        const uint8_t *from = f.data + 10, *body = f.data + 24;
        if (f.data[0] == 0x40) {
            if (body[1] == 7) probe_response(from); // the driver answers to our full name
            if (memcmp(last, from, 6) || esp_timer_get_time() - last_at > 5000000)
                ESP_LOGI(TAG, "%02x:%02x:%02x:%02x:%02x:%02x searches for Wi-Fi Direct devices (%d dBm); action frames heard %d, of Wi-Fi Direct %d; %d frames dropped", from[0], from[1],
                         from[2], from[3], from[4], from[5], f.rssi, heard, heard_p2p, dropped);
            memcpy(last, from, 6);
            last_at = esp_timer_get_time();
            continue;
        }
        bool p2p = f.data[0] == 0xD0 && f.len >= 32 && body[0] == 4 && body[1] == 9 && !memcmp(body + 2, "\x50\x6F\x9A\x09", 4);
        bool ours = !memcmp(f.data + 4, self, 6);
        if (p2p && ours && body[6] == 7) {
            uint16_t method = asked_method(body + 8, f.data + f.len);
            if (method == PUSH_BUTTON && !active) {
                active = true;
                on_press();
            }
            provision_response(from, body[7], method == PUSH_BUTTON ? method : 0);
            ESP_LOGI(TAG, "provision discovery, method %04x: %s", method, method == PUSH_BUTTON ? "accepted" : "refused");
        }
        ESP_LOGI(TAG, "frame %02x%s%s from %02x:%02x:%02x:%02x:%02x:%02x, %d bytes", f.data[0], p2p ? " (P2P)" : "", ours ? "" : " to someone else", from[0],
                 from[1], from[2], from[3], from[4], from[5], f.len);
        ESP_LOG_BUFFER_HEX_LEVEL(TAG, body, f.len - 24, ESP_LOG_INFO);
    }
}

static void advertise(wifi_vendor_ie_type_t type, bool beacon) {
    uint8_t d[256];
    buf_t b = {d, d + sizeof d};
    put_p2p(&b, beacon);
    ESP_ERROR_CHECK(esp_wifi_set_vendor_ie(true, type, WIFI_VND_IE_ID_0, d));
    b.p = d;
    put_wfd(&b);
    ESP_ERROR_CHECK(esp_wifi_set_vendor_ie(true, type, WIFI_VND_IE_ID_1, d));
}

void p2p_start(const uint8_t mac[6], void (*pressed)(void)) {
    memcpy(self, mac, 6);
    on_press = pressed;
    queue = xQueueCreateWithCaps(12, sizeof(frame_t), MALLOC_CAP_SPIRAM);
    configASSERT(queue);
    configASSERT(xTaskCreateWithCaps(worker, "p2p", 6144, NULL, 20, NULL, MALLOC_CAP_SPIRAM) == pdPASS);
    advertise(WIFI_VND_IE_TYPE_BEACON, true);
    advertise(WIFI_VND_IE_TYPE_PROBE_RESP, false);
    advertise(WIFI_VND_IE_TYPE_ASSOC_RESP, true);
    wifi_promiscuous_filter_t only = {.filter_mask = WIFI_PROMIS_FILTER_MASK_MGMT};
    ESP_ERROR_CHECK(esp_wifi_set_promiscuous_filter(&only));
    ESP_ERROR_CHECK(esp_wifi_set_promiscuous_rx_cb(received));
    ESP_ERROR_CHECK(esp_wifi_set_promiscuous(true));
}

void p2p_paired(void) { active = false; }

void p2p_listen(bool on) { esp_wifi_set_promiscuous(on); }
