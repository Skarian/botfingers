#include "app.h"
#include "rtsp.h"
#include "video.h"
#include "esp_attr.h"
#include "esp_log.h"
#include "esp_system.h"
#include "esp_timer.h"
#include "esp_wifi.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "lwip/sockets.h"
#include <errno.h>
#include <string.h>

static const char *TAG = "sink";
static uint32_t phone;
static volatile bool running, leaving;

// When the newest video that is here was sent, on our clock: over a weak link it can queue up in the phone for seconds. The
// packets carry the phone's time. The one that came through fastest shows how far apart the clocks are; as no two run
// equally fast, that is allowed to creep.
#define CREEP 20000 // 50 millionths
static portMUX_TYPE lock = portMUX_INITIALIZER_UNLOCKED;
static int64_t sent; // us
static int note_time(const uint8_t *p) { // how late it is, in ms
    static bool begun;
    static uint32_t before;
    static int64_t its, apart, at;
    uint32_t t = (uint32_t)p[4] << 24 | p[5] << 16 | p[6] << 8 | p[7]; // 90 kHz
    int64_t now = esp_timer_get_time();
    if ((int32_t)(t - before) < -90000) begun = false; // its clock began anew
    its += begun ? (int32_t)(t - before) : 0;
    before = t;
    int64_t d = now - its * 100 / 9;
    if (!begun) apart = d, at = now;
    int64_t crept = (now - at) / CREEP;
    apart += crept;
    at += crept * CREEP;
    if (d < apart) apart = d;
    begun = true;
    taskENTER_CRITICAL(&lock);
    sent = its * 100 / 9 + apart;
    taskEXIT_CRITICAL(&lock);
    return (d - apart) / 1000;
}

static int64_t sent_at(void) {
    taskENTER_CRITICAL(&lock);
    int64_t s = sent;
    taskEXIT_CRITICAL(&lock);
    return s;
}

// Waits until the video is here that was sent from now on. How many ms it is still behind after 6 s.
int sink_catch_up(void) {
    int64_t now = esp_timer_get_time();
    for (;; vTaskDelay(pdMS_TO_TICKS(10))) {
        int64_t s = sent_at(), t = esp_timer_get_time();
        if (!s || s >= now - 100000) return 0; // no Miracast, or it is up to date
        if (t - now > 6000000) return (t - s) / 1000;
    }
}

static void video(void *arg) {
    int s = socket(AF_INET, SOCK_DGRAM, 0), size = 64 * 1024;
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(RTP_PORT)};
    setsockopt(s, SOL_SOCKET, SO_RCVBUF, &size, sizeof size);
    struct timeval wait = {.tv_sec = 1};
    setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &wait, sizeof wait);
    ESP_ERROR_CHECK(bind(s, (struct sockaddr *)&a, sizeof a) ? ESP_FAIL : ESP_OK);
    static uint8_t p[2048];
    int64_t since = esp_timer_get_time(), last = since;
    int packets = 0, bytes = 0, late = 0;
    uint32_t lost = 0, lost_before = 0;
    bool first = true;
    for (;;) {
        int n = recv(s, p, sizeof p, 0);
        if (n > 12) {
            if (first) ESP_LOGI(TAG, "STEP 7: the first video packet, type %d, %d bytes", p[1] & 0x7f, n);
            first = false;
            int l = note_time(p);
            if (l > late) late = l;
            lost = video_rtp(p, n);
            packets++;
            bytes += n;
        }
        int64_t now = esp_timer_get_time();
        if (n > 0) last = now;
        if (!first && now - last > 5000000) { // a still screen sends packets too
            ESP_LOGW(TAG, "the video stopped: starting again");
            // A source that is left without a word may keep a dead session: Windows then takes no new one.
            leaving = true;
            for (int i = 0; i < 30 && running; i++) vTaskDelay(pdMS_TO_TICKS(100));
            vTaskDelay(pdMS_TO_TICKS(300));
            esp_restart();
        }
        if (now - since >= 1000000) {
            wifi_sta_list_t near = {0};
            esp_wifi_ap_get_sta_list(&near);
            if (packets) ESP_LOGI(TAG, "%d packets, %d kbit/s, %u missing; channel %d, %d dBm; home %d dBm; at most %d ms late", packets, (int)(bytes * 8LL * 1000 / (now - since)), (unsigned)(lost - lost_before), channel, near.sta[0].rssi, home_signal(), late);
            packets = bytes = late = 0;
            lost_before = lost;
            since = now;
        }
    }
}

static int dial(void) {
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(7236), .sin_addr.s_addr = phone};
    for (int i = 0; i < 60; i++) {
        int s = socket(AF_INET, SOCK_STREAM, 0);
        if (!connect(s, (struct sockaddr *)&a, sizeof a)) return s;
        ESP_LOGI(TAG, "the phone's port 7236 does not answer yet: %s", strerror(errno));
        close(s);
        vTaskDelay(pdMS_TO_TICKS(500));
    }
    return -1;
}

static void control(void *arg) {
    EXT_RAM_BSS_ATTR static char in[4096], msg[4096], out[2048];
    int s = dial(), len = 0;
    rtsp_t r = {0};
    int64_t asked = 0, began = esp_timer_get_time(), left = 0;
    struct timeval wait = {.tv_usec = 100000};
    if (s >= 0) setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &wait, sizeof wait);
    if (s >= 0) ESP_LOGI(TAG, "STEP 6: connected to the phone's port 7236");
    while (s >= 0) {
        int n = recv(s, in + len, sizeof in - 1 - len, 0);
        if (n < 0 && errno == EAGAIN) {
            int64_t now = esp_timer_get_time();
            if (!r.playing && now - began > 20000000) leaving = true; // it will not start any more
            if (leaving && !left) {
                left = now;
                ESP_LOGI(TAG, "ending the session");
                if (r.url[0]) send(s, out, rtsp_teardown(&r, out, sizeof out), 0);
            }
            if (left) {
                if (now - left > 2000000) break;
                continue;
            }
            // Without a key frame the picture stays as it is after a loss. If the video is late, so is the key frame: asking
            // again before it can be here only makes the phone send more of them, the largest pictures, over the same weak link.
            if (r.playing && sent_at() - asked > 500000 && screen_wants_key()) {
                asked = esp_timer_get_time();
                send(s, out, rtsp_ask_key(&r, out, sizeof out), 0);
                ESP_LOGI(TAG, "asked for a key frame");
            }
            continue;
        }
        if (n <= 0) {
            ESP_LOGW(TAG, "the phone closed the conversation (%d, %s)", n, n ? strerror(errno) : "end");
            break;
        }
        len += n;
        for (size_t m; (m = rtsp_message(in, len));) {
            memcpy(msg, in, m);
            msg[m] = 0;
            memmove(in, in + m, len -= m);
            ESP_LOGI(TAG, "phone:\n%s", msg);
            bool was = r.playing;
            int k = rtsp_handle(&r, msg, out, sizeof out);
            if (k < 0) ESP_LOGE(TAG, "the phone refused");
            if (k > 0) {
                ESP_LOGI(TAG, "board:\n%s", out);
                send(s, out, k, 0);
            }
            if (r.playing && !was) ESP_LOGI(TAG, "the phone says it plays");
        }
    }
    if (s >= 0) close(s);
    running = false;
    vTaskDelay(pdMS_TO_TICKS(4000)); // a source leaves the network now, and that starts the board again; or it is gone
    ESP_LOGW(TAG, "the source is still here: starting again");
    esp_restart();
    vTaskDelete(NULL);
}

// Takes video from anyone, also over the home Wi-Fi: tests play a recording to the board.
void sink_listen(void) {
    static bool started;
    if (!started) configASSERT(xTaskCreatePinnedToCore(video, "video", 4096, NULL, 15, NULL, 0) == pdPASS);
    started = true;
}

bool sink_busy(void) { return running; }
void sink_end(void) { leaving = running; } // the board starts again after that

void sink_start(uint32_t ip) {
    phone = ip;
    sink_listen();
    if (running) return;
    running = true;
    configASSERT(xTaskCreate(control, "control", 6144, NULL, 10, NULL) == pdPASS);
}
