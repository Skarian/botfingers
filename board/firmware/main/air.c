#include "app.h"
#include "airplay.h"
#include "aes/esp_aes.h"
#include "esp_log.h"
#include "esp_mac.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/idf_additions.h"
#include "freertos/task.h"
#include "hal/aes_hal.h"
#include "lwip/sockets.h"
#include "mdns.h"
#include <errno.h>
#include <stdio.h>
#include <string.h>

// AirPlay over the home Wi-Fi: the sockets. What is said on them is worked out in board/airplay.

static const char *TAG = "air";
#define PORT 7000
#define SILENCE_US 10000000 // the sender says something every 2 s
#define CLOCK_US 3000000    // how often it must be asked for the time, as UxPlay does
#define BEHIND 1            // pictures that may wait for the decoder; then the sender has to wait, and leaves some out
// Every picture must be decoded, as each builds on the one before, and a sender can't be asked for a new start. While all
// of the screen moves one takes 0.2 to 0.5 s: with more of them a second, what the agent gets to see is over a second old.
#define FPS 5

static char id[18];
static air_receiver us = {.name = NAME, .id = id, .width = 1280, .height = 720, .timing_port = 7010, .video_port = 7100, .sound_ports = {7011, 7012}, .fps = FPS};
static int talk = -1, video = -1, clock_socket;
static uint32_t sender;
static uint16_t clock_port;
static volatile bool showing, enough;
static int64_t ahead;          // the sender's clock before ours, in us
static bool knows_clock;
static _Atomic int64_t taken;  // when the sender took the last picture that is here, by our clock
static int64_t slowest;        // from there to here, since the last report

bool air_busy(void) { return showing; }
void air_end(void) { enough = true; }

// The answers about the clock count from 1900, the pictures' times do not.
static int64_t in_us(uint64_t t) { return (t >> 32) % 2208988800u * 1000000LL + ((t & UINT32_MAX) * 1000000 >> 32); }

// Waits until a picture is here that was taken no more than one picture's time before now. A second at most: a sender may
// send less while nothing changes.
void air_catch_up(void) {
    int64_t now = esp_timer_get_time();
    while (showing && knows_clock && taken < now - 1000000 / FPS && esp_timer_get_time() - now < 1000000) vTaskDelay(pdMS_TO_TICKS(10));
}

static uint8_t aes_key[16];
void air_key(const uint8_t key[16]) { memcpy(aes_key, key, 16); }
// AES in counter mode, block by block. The library's own uses DMA: that allocates memory for every call, and is
// not to be trusted with the external memory.
void air_cipher(const uint8_t counter[16], uint8_t *d, size_t n) {
    uint32_t next[4], stream[4], data[4];
    memcpy(next, counter, 16);
    esp_aes_acquire_hardware();
    aes_hal_setkey(aes_key, sizeof aes_key, ESP_AES_ENCRYPT);
    for (size_t k; n; d += k, n -= k) {
        k = n < 16 ? n : 16;
        aes_hal_transform_block(next, stream);
        for (uint8_t *c = (uint8_t *)next + 15; !++*c && c > (uint8_t *)next; c--) {}
        memcpy(data, d, k);
        for (int i = 0; i < 4; i++) data[i] ^= stream[i];
        memcpy(d, data, k);
    }
    esp_aes_release_hardware();
}

static int door(int port) {
    int s = socket(AF_INET, SOCK_STREAM, 0), yes = 1;
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    setsockopt(s, SOL_SOCKET, SO_REUSEADDR, &yes, sizeof yes);
    ESP_ERROR_CHECK(s < 0 || bind(s, (struct sockaddr *)&a, sizeof a) || listen(s, 2) ? ESP_FAIL : ESP_OK);
    return s;
}

static int box(int port) {
    int s = socket(AF_INET, SOCK_DGRAM, 0);
    struct sockaddr_in a = {.sin_family = AF_INET, .sin_port = htons(port)};
    ESP_ERROR_CHECK(s < 0 || bind(s, (struct sockaddr *)&a, sizeof a) ? ESP_FAIL : ESP_OK);
    return s;
}

static void shut(int *s) {
    if (*s >= 0) close(*s);
    *s = -1;
}

static void end(const char *why) {
    if (talk >= 0) ESP_LOGI(TAG, "the session is over: %s", why);
    shut(&talk);
    shut(&video);
    clock_port = 0;
    knows_clock = false;
    if (!showing) return;
    showing = false;
    screen_clear();
    devices_session_over();
    p2p_listen(true);
}

static void ask_time(uint8_t packet[32]) {
    int64_t t = esp_timer_get_time();
    uint32_t v[2] = {htonl(t / 1000000 + 2208988800u), htonl(((t % 1000000) << 32) / 1000000)};
    memcpy(packet + 24, v, 8);
    struct sockaddr_in to = {.sin_family = AF_INET, .sin_port = htons(clock_port), .sin_addr.s_addr = sender};
    sendto(clock_socket, packet, 32, 0, (struct sockaddr *)&to, sizeof to);
}

// False: hang up.
static bool converse(void) {
    EXT_RAM_BSS_ATTR static uint8_t in[8192], out[4096];
    static size_t len;
    int n = recv(talk, in + len, sizeof in - len, MSG_DONTWAIT);
    if (n <= 0) return len = 0, n < 0 && errno == EAGAIN;
    len += n;
    for (size_t m; (m = air_length(in, len));) {
        air_news news = {0};
        char *line = memchr(in, '\r', len);
        int64_t t = esp_timer_get_time();
        size_t k = air_answer(&us, in, m, out, sizeof out, &news);
        if (memcmp(in, "POST /feedback", 14))
            ESP_LOGI(TAG, "%.*s: %d bytes in, %d out, %d ms", line ? (int)((uint8_t *)line - in) : 0, (char *)in, (int)m, (int)k, (int)((esp_timer_get_time() - t) / 1000));
        if (!k || send(talk, out, k, 0) != k) return len = 0, false;
        memmove(in, in + m, len -= m);
        if (news.timing) clock_port = news.timing;
        if (news.video) shut(&video); // a new one comes
        if (news.ended) return len = 0, false;
    }
    if (len == sizeof in) return len = 0, false;
    return true;
}

// Takes what has come of the video. False: hang up.
static bool watch(bool *full, int *bytes) {
    for (int i = 0; i < 32; i++) {
        size_t want;
        uint8_t *p = screen_behind() < BEHIND ? air_want(&want) : NULL;
        if ((*full = !p)) return true;
        if (!want) return false;
        int n = recv(video, p, want, MSG_DONTWAIT);
        if (n < 0 && errno == EAGAIN) return true;
        uint64_t last = air_time();
        if (n <= 0 || !air_got(n)) return false;
        if (air_time() != last && knows_clock) {
            int64_t now = esp_timer_get_time();
            taken = in_us(air_time()) - ahead;
            if (now - taken > slowest) slowest = now - taken;
        }
        *bytes += n;
    }
    return true;
}

static void work(void *arg) {
    int front = door(PORT), side = door(us.video_port);
    int sound[] = {box(us.sound_ports[0]), box(us.sound_ports[1])};
    clock_socket = box(us.timing_port);
    uint8_t ask[32] = {0x80, 0xd2, 0, 7}, said[64];
    int64_t heard = 0, asked = 0, since = 0;
    int bytes = 0, waits = 0;
    bool full = false;
    for (;;) {
        fd_set ready;
        FD_ZERO(&ready);
        int all[] = {front, side, clock_socket, sound[0], sound[1], talk, full ? -1 : video}, most = 0;
        for (int i = 0; i < sizeof all / sizeof *all; i++)
            if (all[i] >= 0) {
                FD_SET(all[i], &ready);
                if (all[i] > most) most = all[i];
            }
        struct timeval wait = {.tv_usec = full ? 5000 : 100000};
        if (select(most + 1, &ready, NULL, NULL, &wait) < 0) FD_ZERO(&ready);
        int64_t now = esp_timer_get_time();
        struct sockaddr_in who;
        socklen_t len = sizeof who;
        if (FD_ISSET(front, &ready)) {
            int s = accept(front, (struct sockaddr *)&who, &len);
            // A device that comes again has given up the session it had.
            if (s >= 0 && (sink_busy() || (showing && who.sin_addr.s_addr != sender))) {
                ESP_LOGW(TAG, "another device wants to connect");
                close(s);
            } else if (s >= 0) {
                end("it connects again");
                talk = s;
                sender = who.sin_addr.s_addr;
                heard = now;
                air_begin();
                int yes = 1;
                setsockopt(s, IPPROTO_TCP, TCP_NODELAY, &yes, sizeof yes);
                ESP_LOGI(TAG, "somebody is here");
                continue;
            }
        }
        if (FD_ISSET(side, &ready)) {
            int s = accept(side, (struct sockaddr *)&who, &len);
            if (s >= 0 && (talk < 0 || who.sin_addr.s_addr != sender)) close(s);
            else if (s >= 0) {
                shut(&video);
                video = s;
                air_video();
                p2p_listen(false);
                showing = true;
                ESP_LOGI(TAG, "the video begins");
                continue;
            }
        }
        if (FD_ISSET(clock_socket, &ready)) {
            int n = recv(clock_socket, said, sizeof said, MSG_DONTWAIT);
            if (n >= 32) {
                memcpy(ask + 8, said + 24, 8);
                uint32_t v[2];
                memcpy(v, said + 24, 8);
                int64_t a = in_us((uint64_t)ntohl(v[0]) << 32 | ntohl(v[1])) - now;
                if (!knows_clock || a > ahead) ahead = a; // the fastest answer is the closest
                knows_clock = true;
            }
        }
        for (int i = 0; i < 2; i++)
            if (FD_ISSET(sound[i], &ready))
                while (recv(sound[i], said, sizeof said, MSG_DONTWAIT) >= 0) {} // nobody listens here
        if (talk >= 0 && FD_ISSET(talk, &ready)) {
            heard = now;
            if (!converse()) end("it said goodbye");
        }
        if (clock_port && now - asked > CLOCK_US) {
            asked = now;
            ask_time(ask);
        }
        if (enough) {
            enough = false;
            end("another device is wanted");
        }
        waits += full;
        if (video >= 0 && (full || FD_ISSET(video, &ready))) {
            int before = bytes;
            if (!watch(&full, &bytes)) end("the video stopped");
            if (bytes != before) heard = now;
        }
        if (video < 0) full = false;
        if (talk >= 0 && now - heard > SILENCE_US) end("it is silent");
        if (now - since >= 2000000) {
            if (bytes) ESP_LOGI(TAG, "%d kbit/s, %d waits for room, %u skips; pictures at most %d ms old; home %d dBm", (int)(bytes * 8LL * 1000 / (now - since)), waits, (unsigned)air_skips(), (int)(slowest / 1000), home_signal());
            bytes = waits = slowest = 0;
            since = now;
        }
    }
}

static const char *kind;
static void note(const char *name, size_t name_len, const char *value, size_t value_len) {
    char k[16];
    snprintf(k, sizeof k, "%.*s", (int)name_len, name);
    ESP_ERROR_CHECK(mdns_service_txt_item_set_with_explicit_value_len(kind, "_tcp", k, value, value_len));
}
static void announce(const char *name, const char *as, bool sound) {
    ESP_ERROR_CHECK(mdns_service_add(name, as, "_tcp", PORT, NULL, 0));
    kind = as;
    air_service(&us, sound, note);
}

void air_start(void) {
    uint8_t m[6];
    char sound[13 + sizeof NAME];
    ESP_ERROR_CHECK(esp_read_mac(m, ESP_MAC_WIFI_STA));
    snprintf(id, sizeof id, MACSTR, MAC2STR(m));
    snprintf(sound, sizeof sound, "%02X%02X%02X%02X%02X%02X@%s", MAC2STR(m), NAME);
    ESP_ERROR_CHECK(mdns_init());
    ESP_ERROR_CHECK(mdns_hostname_set("botfingers-board"));
    announce(NAME, "_airplay", false);
    announce(sound, "_raop", true);
    configASSERT(xTaskCreatePinnedToCoreWithCaps(work, "air", 12288, NULL, 15, NULL, 0, MALLOC_CAP_SPIRAM) == pdPASS);
}
