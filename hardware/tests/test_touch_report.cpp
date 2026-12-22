// botfingers: the touch screen's report and gesture paths (src/hid/touch_report.h).
#include <assert.h>
#include <stdio.h>
#include "../hid_bridge/src/hid/touch_report.h"

int main() {
  uint8_t r[TOUCH_REPORT_LEN];
  touch_contact c[TOUCH_FINGERS] = {};
  assert(touch_encode(r, c) == 0 && r[TOUCH_FINGERS * 6] == 0);

  // Contacts pack to the front, keep their ids (from 1: never 0, touch_report.h), and the lift report still lists a contact (tip 0, in range).
  c[2] = {1, 1, 0x1234, 0x7fff};
  c[4] = {1, 0, 10, 20};
  assert(touch_encode(r, c) == 2);
  assert(r[0] == 3 && r[1] == 3 && r[2] == 0x34 && r[3] == 0x12 && r[4] == 0xff && r[5] == 0x7f);
  assert(r[6] == 2 && r[7] == 5 && r[8] == 10 && r[10] == 20);
  assert(r[12] == 0 && r[TOUCH_FINGERS * 6] == 2);

  touch_contact first[TOUCH_FINGERS] = {{1, 1, 5, 6}};
  assert(touch_encode(r, first) == 1 && r[1] == 1);

  // One finger, three keyframes: halfway is the middle keyframe, the ends are the ends.
  long kf[] = {0, 0, 1000, 2000, 1000, 0};
  uint16_t x, y;
  touch_path_at(kf, 1, 3, 0, 10, 0, &x, &y);
  assert(x == 0 && y == 0);
  touch_path_at(kf, 1, 3, 5, 10, 0, &x, &y);
  assert(x == 1000 && y == 2000);
  touch_path_at(kf, 1, 3, 10, 10, 0, &x, &y);
  assert(x == 1000 && y == 0);
  touch_path_at(kf, 1, 3, 1, 4, 0, &x, &y);
  assert(x == 500 && y == 1000);

  // Two fingers apart (a pinch out), clamped to the screen.
  long pinch[] = {100, 100, 200, 200, -50, 0, 40000, 300};
  touch_path_at(pinch, 2, 2, 2, 2, 0, &x, &y);
  assert(x == 0 && y == 0);
  touch_path_at(pinch, 2, 2, 2, 2, 1, &x, &y);
  assert(x == TOUCH_FULL && y == 300);

  // A single keyframe holds still.
  touch_path_at(kf, 1, 1, 3, 9, 0, &x, &y);
  assert(x == 0 && y == 0);
  puts("touch_report ok");
  return 0;
}
