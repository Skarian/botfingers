#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

// What fingers and keys do (board/hands), one action at a time.
typedef struct {
    uint32_t at; // when it is due, in ms from the action's start
    uint8_t id, len, data[31];
} hands_report;

enum { HANDS_TOUCH = 1, HANDS_KEYS, HANDS_MEDIA }; // report ids
#define HANDS_FINGERS 5
extern const uint8_t hands_map[]; // the report map
extern const size_t hands_map_len;

// line: such as "tap 100 200", see parse() there. Its places are pixels of a picture
// of that size. turn: how many quarter turns, 0 to 3, that is from the touch screen. Returns what is wrong with it, or NULL.
const char *hands_start(const char *line, size_t width, size_t height, int turn);
void hands_late(void); // the last report reached the device late: a flick goes on for a moment
bool hands_next(hands_report *r); // false: it is over
bool hands_held(void); // the last drag left its finger down: another one goes on from there, "lift" lifts it
void hands_forget(void); // there is no such finger any more
