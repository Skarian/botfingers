#include "app.h"
#include "video.h"
#include "esp_heap_caps.h"
#include "esp_log.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/queue.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "mbedtls/base64.h"
#include <stdatomic.h>

// From packets to the last picture. Packets come in on processor 0. Pictures are decoded on processor 1,
// with help from what is left of processor 0. Between them pictures wait in a ring; if they pile up, decoding goes on at the newest key frame.

static const char *TAG = "screen";
#define PICTURE (1280 * 720 * 3 / 2)
#define RING (1024 * 1024)
#define LARGEST (256 * 1024) // one picture's data
#define JPEG (512 * 1024)

typedef struct { uint32_t at, len; bool key; int64_t came; } unit_t;
static uint8_t *ring;
static uint32_t head;               // where the picture being received goes
static atomic_uint used_from, keys; // the oldest data still needed; key frames waiting
static QueueHandle_t waiting;
static SemaphoreHandle_t picture;   // held while the picture changes or is read
static atomic_bool want_key;
static atomic_bool broken;      // the picture is not up to date until the next good one
static atomic_bool watching;
static atomic_llong changed_at; // while watching: when it last clearly changed
static uint8_t *looks;

uint8_t *video_room(size_t *len) {
    uint32_t from = used_from;
    bool empty = !uxQueueMessagesWaiting(waiting) && from == head;
    if (RING - head < LARGEST && (empty || from <= head)) { // continue at the start, if that is free
        if (!empty && from < LARGEST) return *len = 0, NULL;
        head = 0;
        if (empty) used_from = 0;
        from = used_from;
        empty = empty && from == head;
    }
    *len = empty || from <= head || from - head > LARGEST ? LARGEST : 0;
    return ring + head;
}

static bool is_key(const uint8_t *d, size_t len) {
    for (size_t i = 0; i + 3 < len && i < 64; i++)
        if (!d[i] && !d[i + 1] && d[i + 2] == 1 && ((d[i + 3] & 31) == 5 || (d[i + 3] & 31) == 7)) return true;
    return false;
}

void video_got(size_t len) {
    if (!len) { // a loss: no picture can build on this one
        want_key = broken = true;
        return;
    }
    unit_t u = {head, len, is_key(ring + head, len), esp_timer_get_time()};
    if (u.key) keys++;
    if (xQueueSend(waiting, &u, 0) != pdTRUE) {
        if (u.key) keys--;
        want_key = broken = true;
        return;
    }
    head += (len + 3) & ~3;
}

bool screen_wants_key(void) { return atomic_exchange(&want_key, false); }

static bool moved(void);

static void decode(void *arg) {
    int64_t since = esp_timer_get_time(), busy = 0, slowest = 0, late = 0, asked = 0;
    int shown = 0, passed = 0, bad = 0;
    size_t touched = 0;
    for (;;) {
        unit_t u;
        if (xQueueReceive(waiting, &u, pdMS_TO_TICKS(200)) == pdTRUE) {
            if (u.key) keys--;
            if (keys && !u.key) {
                passed++;
            } else {
                xSemaphoreTake(picture, portMAX_DELAY);
                int64_t t = esp_timer_get_time();
                int r = dec_frame(ring + u.at, u.len);
                int64_t now = esp_timer_get_time();
                size_t len, changed;
                if (r == 1) {
                    dec_picture(&len, &changed);
                    touched += changed;
                    if (watching && changed && moved()) changed_at = esp_timer_get_time();
                    broken = false;
                }
                xSemaphoreGive(picture);
                busy += now - t;
                if (now - t > slowest) slowest = now - t;
                if (now - u.came > late) late = now - u.came;
                if (r == 1) shown++;
                else bad++;
                if (r == -1 || r == -2) want_key = broken = true;
                // Half a second behind: go on at a new key frame. Not too often, they take long themselves.
                if (now - u.came > 500000 && !keys && now - asked > 3000000) {
                    asked = now;
                    want_key = true;
                }
                if (r == -3) ESP_LOGE(TAG, "this kind of video is not supported");
            }
            used_from = u.at + ((u.len + 3) & ~3);
        }
        int64_t now = esp_timer_get_time();
        if (now - since >= 2000000) {
            if (shown + bad + passed)
                ESP_LOGI(TAG, "%.1f pictures/s, %d passed over, %d not decoded; %d%% busy, slowest %d ms, latest %d ms after arrival; %u blocks changed; free: %u",
                         shown * 1e6 / (now - since), passed, bad, (int)(busy * 100 / (now - since)), (int)(slowest / 1000), (int)(late / 1000),
                         (unsigned)touched, (unsigned)heap_caps_get_free_size(MALLOC_CAP_INTERNAL));
            since = now;
            busy = slowest = late = 0;
            shown = passed = bad = 0;
            touched = 0;
        }
    }
}

// A phone held upright has black bars beside its picture. They are left out, but only what was black in every picture so
// far: a dark app must not move the edges.
static struct { int from, to, wide; } part = {.from = 1000};
static void find_part(const uint8_t *p, int wide, int rows) {
    if (part.wide != wide) part.from = 1000, part.to = 0, part.wide = wide;
    for (int y = 0; y < rows; y++) {
        const uint8_t *row = p + y * wide * 384; // macroblocks of 256 Y, 64 U, 64 V
        for (int x = 0; x < wide; x++) {
            if (x >= part.from && x < part.to) x = part.to; // known
            if (x >= wide) break;
            const uint8_t *line = row + x * 384 + 8 * 16; // its middle line is enough
            for (int k = 0; k < 16; k++)
                if (line[k] > 20) {
                    if (x < part.from) part.from = x;
                    if (x >= part.to) part.to = x + 1;
                    break;
                }
        }
    }
}

// The last picture's size in macroblocks; false: there is none, or of a size we do not know.
static bool picture_size(size_t len, int *wide, int *high) {
    *wide = len == PICTURE / 720 * 736 || len == PICTURE ? 80 : len == 960 * 544 * 3 / 2 ? 60 : 0;
    *high = *wide == 80 ? 720 : 540;
    return *wide;
}

bool screen_area(int *left, int *width, int *height, int *whole_width) {
    if (part.to <= part.from) { // nobody has asked for a picture yet
        size_t len, changed;
        int wide, high;
        xSemaphoreTake(picture, portMAX_DELAY);
        const uint8_t *p = dec_picture(&len, &changed);
        if (picture_size(len, &wide, &high)) find_part(p, wide, high / 16);
        xSemaphoreGive(picture);
    }
    *left = part.from * 16;
    *width = (part.to - part.from) * 16;
    *whole_width = part.wide * 16;
    *height = part.wide == 80 ? 720 : 540;
    return *width > 0;
}

static bool moved(void) { return dec_moved(looks, part.from * 16, (part.to - part.from) * 16, part.wide == 80 ? 720 : 540); }

void screen_watch(bool on) {
    watching = false;
    if (!on) return;
    int left, width, height, whole;
    if (!screen_area(&left, &width, &height, &whole)) return;
    xSemaphoreTake(picture, portMAX_DELAY);
    moved();
    changed_at = 0;
    watching = true;
    xSemaphoreGive(picture);
}

bool screen_settle(int64_t began, int64_t ended) {
    for (;; vTaskDelay(pdMS_TO_TICKS(20))) {
        int64_t now = esp_timer_get_time();
        int r = look_wait(now / 1000, began / 1000, ended / 1000, changed_at / 1000);
        if (r == 1 && (broken || uxQueueMessagesWaiting(waiting) > 2) && now - ended < 3000000) continue; // pictures are missing
        if (!r) continue;
        watching = false;
        return r == 1;
    }
}

const uint8_t *screen_jpeg(size_t *size) {
    static uint8_t *out;
    if (!out) out = heap_caps_malloc(JPEG, MALLOC_CAP_SPIRAM);
    int64_t t = esp_timer_get_time();
    xSemaphoreTake(picture, portMAX_DELAY);
    size_t len, changed;
    int64_t got = esp_timer_get_time();
    const uint8_t *p = dec_picture(&len, &changed);
    int wide, high;
    *size = 0;
    if (picture_size(len, &wide, &high)) {
        find_part(p, wide, high / 16);
        if (part.to > part.from) *size = dec_jpeg(part.from * 16, 0, (part.to - part.from) * 16, high, 80, out, JPEG);
    }
    xSemaphoreGive(picture);
    int64_t end = esp_timer_get_time();
    ESP_LOGI(TAG, "picture from x %d, %d wide: waited %d ms, made in %d ms, %u bytes", part.from * 16, (part.to - part.from) * 16, (int)((got - t) / 1000),
             (int)((end - got) / 1000), (unsigned)*size);
    return out;
}

// Writes the picture to the serial port as a JPEG in base64.
void screen_send(void) {
    int64_t t = esp_timer_get_time();
    size_t size, n;
    const uint8_t *out = screen_jpeg(&size);
    int ms = (esp_timer_get_time() - t) / 1000;
    static unsigned char line[80];
    esp_log_level_set("*", ESP_LOG_NONE);
    printf("\n--- %u bytes, %d ms\n", (unsigned)size, ms);
    for (size_t i = 0; i < size; i += 57) {
        mbedtls_base64_encode(line, sizeof line, &n, out + i, size - i < 57 ? size - i : 57);
        printf("%s\n", line);
    }
    printf("--- end\n");
    esp_log_level_set("*", ESP_LOG_INFO);
}

void screen_start(void) {
    ring = heap_caps_aligned_alloc(64, RING, MALLOC_CAP_SPIRAM);
    uint8_t *a = heap_caps_aligned_calloc(64, 1, PICTURE, MALLOC_CAP_SPIRAM), *b = heap_caps_aligned_calloc(64, 1, PICTURE, MALLOC_CAP_SPIRAM);
    looks = heap_caps_calloc(2, LOOK, MALLOC_CAP_SPIRAM);
    configASSERT(ring && a && b && looks);
    dec_new(a, b, PICTURE);
    waiting = xQueueCreate(128, sizeof(unit_t));
    picture = xSemaphoreCreateMutex();
    configASSERT(xTaskCreatePinnedToCore(decode, "decode", 5120, NULL, 5, NULL, 1) == pdPASS);
}
