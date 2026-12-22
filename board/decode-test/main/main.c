// Measures how fast the board decodes a recorded phone screen (H.264), and prints a checksum of
// every picture so that check.py can compare them with ffmpeg's.
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "esp_heap_caps.h"
#include "esp_rom_crc.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "esp_freertos_hooks.h"
#include "xtensa_context.h"

#include "video.h"

uint8_t *video_room(size_t *len) { *len = 0; return NULL; } // no packets here
void video_got(size_t len) {}

extern const uint8_t clip_start[] asm("_binary_clip_h264_start");
extern const uint8_t clip_end[] asm("_binary_clip_h264_end");

#define MAX_FRAMES 500
static struct { uint32_t at, len; bool key; } frames[MAX_FRAMES];
static int frame_count;

// One slice per picture: a frame runs until just after its slice.
static void split(void)
{
    const uint32_t size = clip_end - clip_start;
    uint32_t begin = 0;
    int slice = 0;
    for (uint32_t i = 0; i + 3 <= size && frame_count < MAX_FRAMES; i++) {
        bool end = i + 3 == size;
        if (!end && (clip_start[i] || clip_start[i + 1] || clip_start[i + 2] != 1)) continue;
        if (slice) {
            frames[frame_count].at = begin;
            frames[frame_count].len = (end ? size : i) - begin;
            frames[frame_count++].key = slice == 5;
            begin = i;
            slice = 0;
        }
        if (end) break;
        int type = clip_start[i + 3] & 31;
        if (type == 1 || type == 5) slice = type;
        i += 2;
    }
}

// Where the processor is, sampled at every tick while decoding: profile.py turns it into functions.
#define MAX_SAMPLES 40000
#define WATCH 1 // the processor: 1 makes the pixels, 0 reads the stream
static uint32_t *samples;
static volatile int sample_count;
static volatile bool sampling;
extern void *volatile pxCurrentTCBs[];
static void IRAM_ATTR sample(void)
{
    if (sampling && sample_count < MAX_SAMPLES) samples[sample_count++] = (*(XtExcFrame **)pxCurrentTCBs[WATCH])->pc;
}

static int by_size(const void *a, const void *b) { return *(const int *)a - *(const int *)b; }

static void report(const char *name, int *us, int n)
{
    if (!n) return;
    qsort(us, n, sizeof *us, by_size);
    int64_t all = 0;
    for (int i = 0; i < n; i++) all += us[i];
    printf("%s: %d, mean %.1f, median %.1f, 90%% %.1f, worst %.1f ms\n", name, n, all / 1e3 / n, us[n / 2] / 1e3,
           us[n * 9 / 10] / 1e3, us[n - 1] / 1e3);
}

static void run(void *arg)
{
    split();
    const size_t bytes = 1280 * 720 * 3 / 2;
    uint8_t *a = heap_caps_aligned_calloc(64, 1, bytes, MALLOC_CAP_SPIRAM), *b = heap_caps_aligned_calloc(64, 1, bytes, MALLOC_CAP_SPIRAM);
    uint8_t *data = heap_caps_malloc(256 * 1024, MALLOC_CAP_SPIRAM);
    printf("%d frames, %u bytes; internal memory free %u\n", frame_count, (unsigned)(clip_end - clip_start),
           (unsigned)heap_caps_get_free_size(MALLOC_CAP_INTERNAL));
    static int us_key[MAX_FRAMES], us_other[MAX_FRAMES];
    samples = heap_caps_malloc(MAX_SAMPLES * 4, MALLOC_CAP_SPIRAM);
    esp_register_freertos_tick_hook_for_cpu(sample, WATCH);
    dec_new(a, b, bytes);
    int keys = 0, others = 0;
    for (int i = 0; i < frame_count; i++) {
        memcpy(data, clip_start + frames[i].at, frames[i].len);   // video arrives in PSRAM, not in flash
        int64_t t = esp_timer_get_time();
        if (sample_count < MAX_SAMPLES) samples[sample_count++] = i; // marks where this picture begins
        sampling = true;
        int r = dec_frame(data, frames[i].len);
        sampling = false;
        int us = esp_timer_get_time() - t;
        if (r == 1) {
            if (frames[i].key) us_key[keys++] = us; else us_other[others++] = us;
            size_t len, changed;
            const uint8_t *p = dec_picture(&len, &changed);
            printf("crc %d %08lx %d us, %lu bytes, %u changed\n", i, (unsigned long)esp_rom_crc32_le(0, p, len), us,
                   (unsigned long)frames[i].len, (unsigned)changed);
        } else {
            printf("frame %d: %d\n", i, r);
        }
        if (i % 8 == 0) vTaskDelay(1);
    }
    for (int q = 60; q <= 90; q += 15) {
        int64_t t = esp_timer_get_time();
        size_t n = dec_jpeg(464, 0, 352, 720, q, data, 256 * 1024);
        printf("others: JPEG at quality %d: %u bytes, %.1f ms\n", q, (unsigned)n, (esp_timer_get_time() - t) / 1e3);
    }
    report("key frames", us_key, keys);
    report("others", us_other, others);
    for (int i = 0; i < sample_count; i++) printf("%s%08lx", i % 12 ? " " : "\npc ", (unsigned long)samples[i]);
    printf("\nstack left %u, helper %u\ndone\n", (unsigned)uxTaskGetStackHighWaterMark(NULL), (unsigned)uxTaskGetStackHighWaterMark(xTaskGetHandle("helper")));
    vTaskDelete(NULL);
}

void app_main(void)
{
    vTaskDelay(pdMS_TO_TICKS(3000));
    xTaskCreatePinnedToCore(run, "decode", 24 * 1024, NULL, 5, NULL, 1);
}
