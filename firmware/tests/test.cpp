// The firmware's parts that need no radio.
#undef NDEBUG
#include <cassert>
#include <cstdio>
#include <cstring>
#include "../keys.h"
#include "../logring.h"
#include "../slots.h"
#include "../target.h"
#include "../touch.h"

static void testKeys() {
  uint8_t layout[128] = {}, report[8] = {};
  layout['h'] = 0x0b;
  layout['H'] = 0x8b;
  assert(hid_key_press(report, 0x83, layout));
  assert(hid_key_press(report, 'h', layout));
  assert(report[0] == 8 && report[2] == 0x0b);
  assert(hid_key_press(report, 'h', layout) && report[3] == 0);
  memset(report, 0, sizeof report);
  assert(hid_key_press(report, 'H', layout));
  assert(report[0] == 2 && report[2] == 0x0b);
  memset(report, 0, sizeof report);
  assert(hid_key_press(report, 0xb0, layout) && report[2] == 0x28);
  for (int i = 0; i < 8; i++) report[i] = i;
  uint8_t before[8];
  memcpy(before, report, sizeof report);
  assert(!hid_key_press(report, 0, layout));
  assert(memcmp(before, report, sizeof report) == 0);
  assert(!hid_key_press(report, 0xc2, layout));
  assert(memcmp(before, report, sizeof report) == 0);
}

static void testTarget() {
  IpadTarget t;
  assert(IpadTarget::conn(t.session()) == -1);
  assert(t.claim(1));
  const auto first = t.session();
  assert(IpadTarget::conn(first) == 1);
  assert(!t.claim(2));  // a second iPad waits
  t.leave(2);
  assert(t.session() == first);
  t.leave(1);
  assert(IpadTarget::conn(t.session()) == -1);
  assert(t.claim(1) && t.session() != first);  // the same number again is another session
}

static void testSlots() {
  // {up, computer, job, fresh}; stranger: a Mac that paired and does nothing.
  const Peer none = {}, ipad = {true, false, true, false}, stranger = {true, false, false, false},
             newcomer = {true, false, false, true}, computer = {true, true, true, false}, newComputer = {true, true, false, true};
  assert(slot_idle(stranger) && !slot_idle(newcomer) && !slot_idle(ipad) && !slot_idle(computer));
  assert(!slot_idle(newComputer) && !slot_idle(none));
  auto face = [](Peer a, Peer b, bool turn) {
    Peer p[] = {a, b};
    return wanted_face(p, 2, turn);
  };
  assert(face(none, none, true) == FACE_COMPUTER && face(none, none, false) == FACE_IPAD);
  assert(face(ipad, none, false) == FACE_COMPUTER);
  assert(face(computer, none, true) == FACE_IPAD && face(newComputer, none, true) == FACE_IPAD);
  assert(face(newcomer, none, true) == FACE_COMPUTER && face(newcomer, none, false) == FACE_IPAD);  // no job: no say
  assert(face(ipad, computer, true) == FACE_NONE && face(ipad, newcomer, true) == FACE_NONE);
}

static void testTouch() {
  uint8_t r[TOUCH_REPORT_LEN];
  touch_contact c[TOUCH_FINGERS] = {};
  assert(touch_encode(r, c) == 0 && r[TOUCH_FINGERS * 6] == 0);

  // Contacts pack to the front, keep their ids (from 1), and the lift report still lists a contact (tip 0, in range).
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
}

static void testLogring() {
  char buf[32], out[64];
  logring r;
  logring_init(&r, buf, sizeof buf);
  assert(logring_read(&r, 0, out, sizeof out) == 0 && out[0] == 0);
  logring_add(&r, "boot a\\b");
  uint32_t next = logring_read(&r, 0, out, sizeof out);
  assert(next == 9 && strcmp(out, "boot a\\\\b\\n") == 0);
  logring_add(&r, "link: got up");
  logring_add(&r, "hid: down");  // 9 + 13 + 10 = 32 bytes: still fits
  assert(r.start == 0 && r.end == 32);
  logring_add(&r, "pinged");  // wraps: the oldest line goes, whole
  logring_read(&r, 0, out, sizeof out);
  assert(strncmp(out, "link: got up\\n", 14) == 0 && r.end - r.start <= sizeof buf);
  uint32_t from = r.start, pages = 0;  // paging: small pages join up to the same text
  char all[128] = "", page[6];
  while (from < r.end && pages++ < 40) { from = logring_read(&r, from, page, sizeof page); strcat(all, page); }
  assert(strcmp(all, out) == 0);
  assert(logring_read(&r, r.end, out, sizeof out) == r.end && out[0] == 0);  // caught up
  logring_add(&r, "0123456789012345678901234567890123456789");  // longer than the ring: its tail is kept
  logring_read(&r, 0, out, sizeof out);
  assert(strlen(out) > 0 && strstr(out, "789\\n") != NULL);
}

int main() {
  testKeys();
  testTarget();
  testSlots();
  testTouch();
  testLogring();
  puts("firmware ok");
}
