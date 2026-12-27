#include "app.h"
#include "esp_heap_caps.h"
#include "esp_http_server.h"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_netif.h"
#include "esp_random.h"
#include "esp_timer.h"
#include "esp_wifi.h"
#include "freertos/FreeRTOS.h"
#include "freertos/event_groups.h"
#include "nvs.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// The home Wi-Fi. There is one radio, so our own network must be on the router's channel: join first, then open it there.

static const char *TAG = "home";
static EventGroupHandle_t state;
static wifi_config_t sta;
static char key[17];
#define ONLINE BIT0

void home_save(const char *ssid, const char *password) {
    nvs_handle_t h;
    ESP_ERROR_CHECK(nvs_open("board", NVS_READWRITE, &h));
    ESP_ERROR_CHECK(nvs_set_str(h, "ssid", ssid));
    ESP_ERROR_CHECK(nvs_set_str(h, "password", password));
    ESP_ERROR_CHECK(nvs_commit(h));
    nvs_close(h);
}

static bool load(void) {
    nvs_handle_t h;
    if (nvs_open("board", NVS_READWRITE, &h) != ESP_OK) return false;
    size_t a = sizeof sta.sta.ssid, b = sizeof sta.sta.password, c = sizeof key;
    bool ok = nvs_get_str(h, "ssid", (char *)sta.sta.ssid, &a) == ESP_OK && nvs_get_str(h, "password", (char *)sta.sta.password, &b) == ESP_OK;
    if (nvs_get_str(h, "key", key, &c) != ESP_OK) {
        snprintf(key, sizeof key, "%08lx%08lx", esp_random(), esp_random());
        nvs_set_str(h, "key", key);
        nvs_commit(h);
    }
    nvs_close(h);
    return ok;
}

static void event(void *arg, esp_event_base_t base, int32_t id, void *data) {
    if (base == IP_EVENT && id == IP_EVENT_STA_GOT_IP) {
        ESP_LOGI(TAG, "on the home Wi-Fi: http://" IPSTR "/picture.jpg?key=%s", IP2STR(&((ip_event_got_ip_t *)data)->ip_info.ip), key);
        xEventGroupSetBits(state, ONLINE);
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_DISCONNECTED) {
        ESP_LOGW(TAG, "off the home Wi-Fi, reason %d", ((wifi_event_sta_disconnected_t *)data)->reason);
        xEventGroupClearBits(state, ONLINE);
        esp_wifi_connect();
    } else if (base == WIFI_EVENT && id == WIFI_EVENT_STA_BEACON_TIMEOUT) ESP_LOGW(TAG, "the router's beacons are missing");
}

// Of the three channels that do not overlap, the one where other networks are fewest and weakest.
static uint8_t quietest(void) {
    EXT_RAM_BSS_ATTR static wifi_ap_record_t r[40];
    uint16_t n = sizeof r / sizeof *r;
    float busy[3] = {0};
    wifi_scan_config_t scan = {.show_hidden = true};
    if (esp_wifi_scan_start(&scan, true) != ESP_OK || esp_wifi_scan_get_ap_records(&n, r) != ESP_OK) return CHANNEL;
    for (int i = 0; i < n; i++)
        for (int c = 0; c < 3; c++) {
            int apart = abs(r[i].primary - (1 + 5 * c));
            if (apart < 5 && r[i].rssi > -95) busy[c] += (95 + r[i].rssi) * (5 - apart) / 5.f;
        }
    ESP_LOGI(TAG, "%d networks; channel 1: %.0f, 6: %.0f, 11: %.0f", n, busy[0], busy[1], busy[2]);
    int best = 0;
    for (int c = 1; c < 3; c++)
        if (busy[c] < busy[best]) best = c;
    return 1 + 5 * best;
}

uint8_t home_join(void) {
    state = xEventGroupCreate();
    esp_netif_create_default_wifi_sta();
    bool known = load();
    ESP_ERROR_CHECK(esp_wifi_set_mode(WIFI_MODE_STA));
    ESP_ERROR_CHECK(esp_wifi_start());
    ESP_ERROR_CHECK(esp_wifi_set_ps(WIFI_PS_NONE));
    if (!known) {
        ESP_LOGI(TAG, "no home Wi-Fi set");
        return quietest();
    }
    esp_event_handler_instance_t a, b;
    ESP_ERROR_CHECK(esp_event_handler_instance_register(WIFI_EVENT, ESP_EVENT_ANY_ID, event, NULL, &a));
    ESP_ERROR_CHECK(esp_event_handler_instance_register(IP_EVENT, IP_EVENT_STA_GOT_IP, event, NULL, &b));
    sta.sta.scan_method = WIFI_ALL_CHANNEL_SCAN; // the strongest of several access points
    ESP_ERROR_CHECK(esp_wifi_set_config(WIFI_IF_STA, &sta));
    esp_wifi_connect();
    wifi_ap_record_t ap;
    if (!(xEventGroupWaitBits(state, ONLINE, false, true, pdMS_TO_TICKS(20000)) & ONLINE) || esp_wifi_sta_get_ap_info(&ap) != ESP_OK) {
        ESP_LOGE(TAG, "the home Wi-Fi does not let us in");
        esp_event_handler_instance_unregister(WIFI_EVENT, ESP_EVENT_ANY_ID, a);
        esp_wifi_disconnect();
        return quietest();
    }
    // Looking for it again must not take the radio through all channels while a phone streams.
    sta.sta.scan_method = WIFI_FAST_SCAN;
    sta.sta.channel = ap.primary;
    esp_wifi_set_config(WIFI_IF_STA, &sta);
    ESP_LOGI(TAG, "the router is on channel %d, %d dBm", ap.primary, ap.rssi);
    return ap.primary;
}

bool home_online(void) { return state && xEventGroupGetBits(state) & ONLINE; }

int home_signal(void) {
    wifi_ap_record_t ap;
    return esp_wifi_sta_get_ap_info(&ap) == ESP_OK ? ap.rssi : 0;
}

static bool allowed(httpd_req_t *r) {
    char q[64], k[sizeof key] = "";
    if (httpd_req_get_url_query_str(r, q, sizeof q) == ESP_OK && httpd_query_key_value(q, "key", k, sizeof k) == ESP_OK && !strcmp(k, key)) return true;
    httpd_resp_send_err(r, HTTPD_403_FORBIDDEN, "wrong key");
    return false;
}

static esp_err_t send_picture(httpd_req_t *r, int held) {
    int behind = sink_catch_up();
    screen_catch_up();
    char ms[12];
    if (behind) {
        ESP_LOGW(TAG, "the video is %d ms behind", behind);
        snprintf(ms, sizeof ms, "%d", behind);
        httpd_resp_set_hdr(r, "X-Behind-Ms", ms); // the agent must know that this is not the present
    }
    char late[12];
    if (held > 200) { // a tap may have become a long press
        snprintf(late, sizeof late, "%d", held);
        httpd_resp_set_hdr(r, "X-Held-Ms", late);
    }
    size_t n;
    const uint8_t *d = screen_jpeg(&n);
    if (!n) return httpd_resp_send_err(r, HTTPD_404_NOT_FOUND, "no picture yet");
    httpd_resp_set_type(r, "image/jpeg");
    int64_t t = esp_timer_get_time();
    esp_err_t e = httpd_resp_send(r, (const char *)d, n);
    ESP_LOGI(TAG, "picture sent in %d ms", (int)((esp_timer_get_time() - t) / 1000));
    return e;
}

static esp_err_t picture(httpd_req_t *r) { return allowed(r) ? send_picture(r, 0) : ESP_OK; }

// Does an action, such as "tap 100 200" (board/hands). The answer is the picture a moment later: the device's wait for this
// kind of action, or "&wait=3000" for an action that is known to take longer, or shorter. If something still moves, the agent can look again.
static esp_err_t act(httpd_req_t *r) {
    if (!allowed(r)) return ESP_OK;
    char line[300], q[64], v[8], *end;
    long wait = -1;
    esp_err_t given = httpd_req_get_url_query_str(r, q, sizeof q) == ESP_OK ? httpd_query_key_value(q, "wait", v, sizeof v) : ESP_ERR_NOT_FOUND;
    if (given != ESP_ERR_NOT_FOUND) {
        wait = given == ESP_OK && *v ? strtol(v, &end, 10) : -1;
        if (wait < 0 || wait > WAIT_MOST || *end) return httpd_resp_send_err(r, HTTPD_400_BAD_REQUEST, "wait is 0 to 15000 ms");
    }
    int n = r->content_len < sizeof line ? httpd_req_recv(r, line, r->content_len) : 0;
    if (n <= 0) return httpd_resp_send_err(r, HTTPD_400_BAD_REQUEST, "no action");
    line[n] = 0;
    const char *wrong = touch_do(line);
    if (wrong) return httpd_resp_send_err(r, HTTPD_400_BAD_REQUEST, wrong);
    vTaskDelay(pdMS_TO_TICKS(wait < 0 ? devices_wait(line) : wait));
    air_catch_up();
    return send_picture(r, touch_held());
}

// The devices, see devices.c: each request's name is what the agent wants done.
static esp_err_t devices(httpd_req_t *r) {
    if (!allowed(r)) return ESP_OK;
    if (!strncmp(r->uri, "/pair", 5)) {
        touch_pair();
        return httpd_resp_sendstr(r, "For 3 minutes a new device may pair: in its Bluetooth settings the user taps \"" NAME "\". Then register it.");
    }
    if (r->method == HTTP_POST) {
        char body[900];
        int n = 0;
        for (int k; r->content_len < sizeof body && n < r->content_len; n += k)
            if ((k = httpd_req_recv(r, body + n, r->content_len - n)) <= 0) return ESP_FAIL;
        body[n] = 0;
        const char *wrong = !n ? "nothing was sent, or too much"
                            : !strncmp(r->uri, "/register", 9) ? devices_register(body)
                            : !strncmp(r->uri, "/connect", 8) ? devices_connect(body) : devices_remove(body);
        if (wrong) return httpd_resp_send_err(r, HTTPD_400_BAD_REQUEST, wrong);
    }
    char *list = devices_list();
    if (!list) return httpd_resp_send_err(r, HTTPD_500_INTERNAL_SERVER_ERROR, "no memory");
    httpd_resp_set_type(r, "application/json");
    esp_err_t e = httpd_resp_sendstr(r, list);
    free(list);
    return e;
}

void home_serve(void) {
    httpd_handle_t s;
    httpd_config_t c = HTTPD_DEFAULT_CONFIG();
    c.stack_size = 6144;
    c.core_id = 1;       // where pictures are made
    c.task_priority = 6; // above decoding, or it would have to wait for a pause in the video
    c.task_caps = MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT;
    c.max_open_sockets = 2;
    c.lru_purge_enable = true;
    httpd_uri_t u = {.uri = "/picture.jpg", .method = HTTP_GET, .handler = picture};
    ESP_ERROR_CHECK(httpd_start(&s, &c));
    ESP_ERROR_CHECK(httpd_register_uri_handler(s, &u));
    httpd_uri_t d = {.uri = "/do", .method = HTTP_POST, .handler = act};
    ESP_ERROR_CHECK(httpd_register_uri_handler(s, &d));
    static const char *const posts[] = {"/pair", "/register", "/connect", "/remove"};
    for (int i = 0; i < 4; i++) ESP_ERROR_CHECK(httpd_register_uri_handler(s, &(httpd_uri_t){.uri = posts[i], .method = HTTP_POST, .handler = devices}));
    ESP_ERROR_CHECK(httpd_register_uri_handler(s, &(httpd_uri_t){.uri = "/devices", .method = HTTP_GET, .handler = devices}));
}
