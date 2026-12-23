// AirPlay for the board (GPL, see LICENSE). All of it belongs to one task.
#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// This board, as senders see it.
typedef struct {
    const char *name, *id;     // id: such as 02:42:4F:54:00:01
    uint16_t width, height;    // the picture must fit in this
    uint16_t timing_port, video_port; // UDP and TCP
    uint16_t sound_ports[2];   // UDP; what comes there is not needed, but an iPad insists on sending it
    uint8_t fps;
} air_receiver;

// What the network's list of services must say of it, as _airplay._tcp or, for sound, as _raop._tcp.
void air_service(const air_receiver *us, bool sound, void (*each)(const char *name, size_t name_len, const char *value, size_t value_len));

// The conversation, over a TCP connection.
typedef struct {
    uint16_t timing; // not 0: ask the sender's clock at this UDP port from now on
    bool video;      // the video will come: a new connection to our port for it
    bool ended;      // no more video
} air_news;
void air_begin(void);
// The length of the first whole request, 0 if more has to come.
size_t air_length(const uint8_t *d, size_t len);
// Writes the answer to one request and returns its length. 0: hang up.
size_t air_answer(const air_receiver *us, const uint8_t *request, size_t len, uint8_t *out, size_t cap, air_news *news);

// The video, over the other connection. Pictures go through video_room and video_got, see video.h.
void air_video(void); // a connection is there
// Where the next bytes go, and how many at most. NULL: there is no room now, try again later.
// 0 bytes: the picture is too large, hang up.
uint8_t *air_want(size_t *len);
// So many have come. False: hang up.
bool air_got(size_t len);
uint64_t air_time(void); // when the sender took the last whole picture, by its own clock: seconds, and 32 bits of a fraction
uint32_t air_skips(void); // how often the sender went on in the key stream without sending

// It calls these, which the program must have: AES-128 in counter mode, from this counter on.
void air_key(const uint8_t key[16]);
void air_cipher(const uint8_t counter[16], uint8_t *data, size_t len);
