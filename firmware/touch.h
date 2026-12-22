#pragma once
// The touch screen's reports and the paths of gestures, without the radio, so tests/ can run them on a computer.
//
// One report holds up to TOUCH_FINGERS contacts, then how many there are. Each contact is 6 bytes: flags (bit 0 Tip
// Switch, bit 1 In Range), its identifier, X and Y little-endian in 0..TOUCH_FULL over the iPad held upright. iPadOS
// takes them as touches only while Settings > Accessibility > Zoom is on.
#include <stdint.h>
#include <stddef.h>

#define TOUCH_FINGERS 5
#define TOUCH_FULL 32767
#define TOUCH_REPORT_LEN (TOUCH_FINGERS * 6 + 1)
// The first finger's contact identifier; the others' follow. Never 0: with id 0 iPadOS drew a dragged Home Screen icon
// under the finger but dropped it at half the finger's coordinates (seen on an iPad Air 4). Empty slots are all zero.
#define TOUCH_FIRST_ID 1

typedef struct {
  uint8_t on;   // in the report (down, or the lift report that ends it)
  uint8_t tip;  // touching
  uint16_t x, y;
} touch_contact;

// The report for these contacts; the ones not on are left out. Returns how many are in it.
static inline int touch_encode(uint8_t *r, const touch_contact *c) {
  int n = 0;
  for (int i = 0; i < TOUCH_REPORT_LEN; i++) r[i] = 0;
  for (int i = 0; i < TOUCH_FINGERS; i++) {
    if (!c[i].on) continue;
    uint8_t *p = r + n * 6;
    p[0] = (uint8_t)((c[i].tip ? 1 : 0) | 2);
    p[1] = (uint8_t)(TOUCH_FIRST_ID + i);
    p[2] = (uint8_t)c[i].x;
    p[3] = (uint8_t)(c[i].x >> 8);
    p[4] = (uint8_t)c[i].y;
    p[5] = (uint8_t)(c[i].y >> 8);
    n++;
  }
  r[TOUCH_FINGERS * 6] = (uint8_t)n;
  return n;
}

static inline uint16_t touch_clamp(long v) { return (uint16_t)(v < 0 ? 0 : v > TOUCH_FULL ? TOUCH_FULL : v); }

// A gesture: k keyframes, each n points (x, y), in kf (k * n * 2 values). At step s of steps (0..steps), finger f is
// on the line between the two keyframes around s, the steps spread evenly over the k - 1 segments.
static inline void touch_path_at(const long *kf, int n, int k, int s, int steps, int f, uint16_t *x, uint16_t *y) {
  if (k <= 1 || steps <= 0) {
    *x = touch_clamp(kf[f * 2]);
    *y = touch_clamp(kf[f * 2 + 1]);
    return;
  }
  long t = (long)s * (k - 1) * 1000 / steps;  // in thousandths of a segment
  int seg = (int)(t / 1000);
  if (seg >= k - 1) seg = k - 2;
  long frac = t - (long)seg * 1000;
  const long *a = kf + (seg * n + f) * 2, *b = kf + ((seg + 1) * n + f) * 2;
  *x = touch_clamp(a[0] + (b[0] - a[0]) * frac / 1000);
  *y = touch_clamp(a[1] + (b[1] - a[1]) * frac / 1000);
}
