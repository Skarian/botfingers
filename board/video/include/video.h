// The Rust parts of the board's video: unpacking, decoding (H.264) and encoding (JPEG).
#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// Takes one RTP packet of a Miracast stream. Returns how many packets were lost so far.
uint32_t video_rtp(const uint8_t *packet, size_t len);
// It calls these two, which the program must have. The first gives the place for the current picture's
// data; it must stay the same until the second one is called: with the length when the picture is whole,
// with 0 when a part of one was lost.
uint8_t *video_room(size_t *len);
void video_got(size_t len);

// The rest uses both processors: call it from tasks on processor 1, one at a time.
// Starts the decoder over, with memory for two pictures of `len` bytes (width * height * 1.5).
void dec_new(uint8_t *a, uint8_t *b, size_t len);
// Decodes the data of one picture. 1: a new picture, 0: none yet, -1: a key frame is
// needed, -2: damaged, -3: not supported.
int dec_frame(const uint8_t *data, size_t len);
// How many macroblocks of the last picture changed.
size_t dec_changed(void);
// Its size in pixels. False: there is none.
bool dec_size(size_t *width, size_t *height);
// The last picture as a JPEG, all of it. A device whose shape is not the picture's has black beside it; that is left in,
// because dark content looks the same. The length, or 0 if one of its halves does not fit into half of `out`.
size_t dec_jpeg(int quality, uint8_t *out, size_t len);

// Whether the screen has clearly changed since the call that last said so. `memory` is 2 * LOOK bytes, kept from call to call.
#define LOOK (160 * 120)
bool dec_moved(uint8_t *memory);
// Has the screen answered an action that lasted from `began` to `ended`, if it last changed at `changed` (all in ms)?
// 0: wait on, 1: it is at rest, 2: it moves on and on.
int look_wait(int64_t now, int64_t began, int64_t ended, int64_t changed);
