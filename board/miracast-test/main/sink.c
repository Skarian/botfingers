#include "app.h"
#include "rtsp.h"
#include "esp_heap_caps.h"
#include "esp_log.h"
#include "esp_system.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "lwip/sockets.h"
#include "mbedtls/base64.h"
#include <errno.h>
#include <string.h>

static const char *TAG = "sink";
static uint32_t phone;
static bool running;

// The start of the video, kept to look at it on a PC: "d" on the serial port writes it out.
#define KEEP (3 * 1024 * 1024)
static uint8_t *kept;
static volatile size_t kept_len;

static void video(void *arg) {
    int s = socket(AF_INET, SOCK_DGRAM, 0), size = 64 * 1024;
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(RTP_PORT)};
    setsockopt(s, SOL_SOCKET, SO_RCVBUF, &size, sizeof size);
    struct timeval wait = {.tv_sec = 1};
    setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, &wait, sizeof wait);
    ESP_ERROR_CHECK(bind(s, (struct sockaddr *)&a, sizeof a) ? ESP_FAIL : ESP_OK);
    static uint8_t p[2048];
    int64_t since = esp_timer_get_time(), last = since;
    int packets = 0, bytes = 0, lost = 0, next = -1;
    bool first = true;
    for (;;) {
        int n = recv(s, p, sizeof p, 0);
        if (n > 12) {
            if (first) ESP_LOGI(TAG, "STEP 7: the first video packet, type %d, %d bytes", p[1] & 0x7f, n);
            first = false;
            int seq = p[2] << 8 | p[3];
            if (next >= 0) {
                int gap = (seq - next) & 0xffff;
                if (gap < 0x8000) lost += gap;
            }
            next = (seq + 1) & 0xffff;
            packets++;
            bytes += n;
            if (kept_len + n - 12 <= KEEP) {
                memcpy(kept + kept_len, p + 12, n - 12);
                kept_len += n - 12;
            }
        }
        int64_t now = esp_timer_get_time();
        if (n > 0) last = now;
        if (!first && now - last > 5000000) { // a still screen sends packets too
            ESP_LOGW(TAG, "the video stopped: starting again");
            vTaskDelay(pdMS_TO_TICKS(300));
            esp_restart();
        }
        if (now - since >= 1000000) {
            if (packets) ESP_LOGI(TAG, "video: %d packets, %d kbit/s, %d missing, %u KB kept", packets, (int)(bytes * 8LL * 1000 / (now - since)), lost, (unsigned)(kept_len / 1024));
            packets = bytes = lost = 0;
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
    static char in[4096], msg[4096], out[2048];
    int s = dial(), len = 0;
    rtsp_t r = {0};
    if (s >= 0) ESP_LOGI(TAG, "STEP 6: connected to the phone's port 7236");
    while (s >= 0) {
        int n = recv(s, in + len, sizeof in - 1 - len, 0);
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
    vTaskDelete(NULL);
}

void sink_start(uint32_t ip) {
    phone = ip;
    if (!kept) {
        kept = heap_caps_malloc(KEEP, MALLOC_CAP_SPIRAM);
        configASSERT(kept);
        xTaskCreatePinnedToCore(video, "video", 4096, NULL, 15, NULL, 1);
    }
    if (running) return;
    running = true;
    kept_len = 0;
    xTaskCreate(control, "control", 6144, NULL, 10, NULL);
}

void sink_dump(void) {
    static unsigned char line[80];
    size_t n, end = kept_len;
    esp_log_level_set("*", ESP_LOG_NONE);
    printf("\n--- %u bytes\n", (unsigned)end);
    for (size_t i = 0; i < end; i += 57) {
        mbedtls_base64_encode(line, sizeof line, &n, kept + i, end - i < 57 ? end - i : 57);
        printf("%s\n", line);
    }
    printf("--- end\n");
    esp_log_level_set("*", ESP_LOG_INFO);
}
