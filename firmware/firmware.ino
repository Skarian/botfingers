// The board, an ESP32-S3: an iPad's Bluetooth touch screen and keyboard. A computer tells it what to do, over Bluetooth
// too. It holds no logic of its own; the commands and the link are described in docs/board-protocol.md.
//
//   firmware.ino  the commands, the status, setup and loop
//   hid.*         the touch screen and keyboard that the iPad sees (touch.h, keys.h, target.h: the parts without radio)
//   link.*        the radio: who is connected, and what the board shows itself as (slots.h)
//   session.*     the computer's pairing and sealed frames (crypto.*)
//   log.*         the log in memory (logring.*)
#include <esp_app_desc.h>
#include <esp_core_dump.h>
#include <esp_task_wdt.h>
#include "USBHIDKeyboard.h"  // key names
#include "hid.h"
#include "link.h"
#include "log.h"
#include "session.h"
#include "touch.h"
#include "version.h"

const int WATCHDOG_MS = 8000;      // a hung loop restarts the board
const long HOLD_MAX_MS = 60000;    // press_for
const long GESTURE_MAX_MS = 10000; // touch
const int GESTURE_STEP_MS = 12;    // between the reports of a gesture: about the Bluetooth link's own pace
const int GESTURE_FRAMES = 16;
const int TAP_MS = 45;             // a finger that does not move is down for at least this long, so it is a tap
const int CLICK_MS = 60;
const int GLIDE_STEP = 245, GLIDE_STEP_MIN = 64;  // of 32767 per report, a finger that `abs` moves while it is down
const int GLIDE_MS = 8;
const uint16_t EJECT = 0x00b8;     // consumer key: shows or hides the on-screen keyboard

static uint32_t holdUntil;  // press_for lifts the finger by itself then, so that a lost `release` can't leave it down
static uint32_t holdIpad;   // the iPad that got the press (hid_session)
static long fingerX, fingerY;

static void waitUntil(uint32_t until) {
  for (int32_t left; (left = (int32_t)(until - millis())) > 0;) {
    delay(min<int32_t>(left, 100));
    esp_task_wdt_reset();
  }
}

static uint8_t keyCode(const String &k) {
  static const struct { const char *name; uint8_t code; } keys[] = {
      {"enter", KEY_RETURN}, {"esc", KEY_ESC}, {"tab", KEY_TAB}, {"backspace", KEY_BACKSPACE}, {"space", ' '},
      {"up", KEY_UP_ARROW}, {"down", KEY_DOWN_ARROW}, {"left", KEY_LEFT_ARROW}, {"right", KEY_RIGHT_ARROW},
      {"cmd", KEY_LEFT_GUI}, {"ctrl", KEY_LEFT_CTRL}, {"alt", KEY_LEFT_ALT}, {"shift", KEY_LEFT_SHIFT}};
  for (auto &key : keys)
    if (k == key.name) return key.code;
  return k.length() == 1 ? k[0] : 0;
}

static void pressMedia(uint16_t usage) {
  hid_media(usage);
  delay(40);
  hid_media(0);
}

static String key(String combo) {
  if (combo == "eject") { pressMedia(EJECT); return "ok"; }
  combo += '+';
  for (int i; (i = combo.indexOf('+')) >= 0; combo = combo.substring(i + 1)) {
    if (!hid_key_down(keyCode(combo.substring(0, i)))) { hid_keys_up(); return "err unknown key"; }
  }
  delay(30);
  hid_keys_up();
  return "ok";
}

static String type(const String &text) {
  for (unsigned i = 0; i < text.length(); i++) {
    if (!hid_key_down((uint8_t)text[i])) return String("err no key for character ") + (i + 1);
    delay(8);
    hid_keys_up();
    delay(8);
    if (!hid_ok()) return String("err typed ") + i + " of " + text.length();
    esp_task_wdt_reset();
  }
  return "ok";
}

// abs X Y [STEP]: where finger 1 is. One that is down glides there: a jump would be a flick.
static String place(const String &arg) {
  long x, y, step = GLIDE_STEP;
  if (sscanf(arg.c_str(), "%ld %ld %ld", &x, &y, &step) < 2) return "err usage: abs X Y [STEP] (0-32767)";
  x = touch_clamp(x), y = touch_clamp(y);
  long x0 = fingerX, y0 = fingerY;
  long steps = hid_finger_down() ? min(max(labs(x - x0), labs(y - y0)) / max<long>(step, GLIDE_STEP_MIN) + 1, 250L) : 0;
  for (long i = 1; i <= steps && hid_ok(); i++) {
    hid_finger(x0 + (x - x0) * i / steps, y0 + (y - y0) * i / steps);
    delay(GLIDE_MS);
  }
  fingerX = x, fingerY = y;
  return "ok";
}

static void press() { hid_finger(fingerX, fingerY); }

static void release() {
  if (hid_finger_down()) hid_lift();
  holdUntil = 0;
}

static String pressFor(const String &arg) {
  long ms = arg.toInt();
  if (ms < 1 || ms > HOLD_MAX_MS) return "err usage: press_for MS (1-60000)";
  press();
  holdIpad = hid_session();
  holdUntil = (millis() + ms) | 1;
  return "ok";
}

// touch MS N X Y...: N fingers go down at the first keyframe, move through the others over MS and lift. With only one
// keyframe they stay there for MS.
static String gesture(const String &arg) {
  static long v[TOUCH_FINGERS * 2 * GESTURE_FRAMES];
  long head[2] = {-1, 0};  // MS, N
  int got = 0, count = 0;
  const char *p = arg.c_str();
  for (char *e; ; p = e) {
    long n = strtol(p, &e, 10);
    if (e == p) break;
    if (got < 2) head[got++] = n;
    else if (count < (int)(sizeof v / sizeof *v)) v[count++] = n;
    else { count = -1; break; }
  }
  long ms = head[0], n = head[1];
  while (*p == ' ') p++;
  if (*p || ms < 0 || ms > GESTURE_MAX_MS || n < 1 || n > TOUCH_FINGERS || count <= 0 || count % (2 * n))
    return "err usage: touch MS N X Y... (MS 0-10000; N 1-5 fingers; up to 16 keyframes of N points, 0-32767)";
  release();
  int frames = count / (2 * n);
  int steps = frames > 1 ? max<long>(ms / GESTURE_STEP_MS, frames - 1) : 0;
  uint16_t x[TOUCH_FINGERS] = {}, y[TOUCH_FINGERS] = {};
  uint32_t start = millis();
  for (int s = 0; s <= steps; s++) {
    for (int f = 0; f < n; f++) touch_path_at(v, n, frames, s, steps, f, &x[f], &y[f]);
    hid_fingers(n, x, y);
    if (!hid_ok()) return "ok";  // run() has the error
    if (!steps) waitUntil(start + max<long>(ms, TAP_MS));
    else if (s < steps) waitUntil(start + ms * (s + 1) / steps);  // on time: a report can wait for the link
  }
  hid_lift();
  return "ok";
}

// The last crash, from the core dump partition: task, PC, backtrace. Read once, then erased, so that the next is fresh.
static String lastCrash = "none";

static void readCrash() {
  auto *c = (esp_core_dump_summary_t *)malloc(sizeof(esp_core_dump_summary_t));
  if (c && esp_core_dump_image_check() == ESP_OK && esp_core_dump_get_summary(c) == ESP_OK) {
    char b[200], sha[17] = {};
    int n = snprintf(b, sizeof b, "%.16s pc %08lx bt", c->exc_task, (unsigned long)c->exc_pc);
    for (int i = 0; i < (int)c->exc_bt_info.depth && i < 12 && n < (int)sizeof b - 10; i++)
      n += snprintf(b + n, sizeof b - n, " %08lx", (unsigned long)c->exc_bt_info.bt[i]);
    esp_app_get_elf_sha256(sha, sizeof sha);
    lastCrash = String(b) + (strncmp((const char *)c->app_elf_sha256, sha, 16) ? " (older build)" : " (this build)");
    esp_core_dump_image_erase();
  }
  free(c);
}

static const char *resetReason() {
  switch (esp_reset_reason()) {
    case ESP_RST_POWERON: return "power-on";
    case ESP_RST_BROWNOUT: return "brownout";
    case ESP_RST_TASK_WDT: case ESP_RST_INT_WDT: case ESP_RST_WDT: return "watchdog";
    case ESP_RST_PANIC: return "crash";
    case ESP_RST_SW: return "software";
    case ESP_RST_USB: return "usb";
    default: return "other";
  }
}

static String status() {
  char s[240];
  snprintf(s, sizeof s, "{\"fw\":\"%s\",\"up\":%lu,\"rst\":\"%s\",\"hid\":\"%s\",\"peer\":\"%s\",\"device\":%d,\"pairing\":%d,\"mtu\":%u,\"heap\":%u}", FW_VERSION, millis(),
           resetReason(), hid_ready() ? "ok" : "off", hid_peer().c_str(), link_device(), link_pairing_left(), session_mtu(), (unsigned)ESP.getFreeHeap());
  return s;
}

// run answers one command: "ok", "ok <value>" or "err <why>". ipad: hid_session() when it came in.
static String run(const String &line, uint32_t ipad) {
  int sp = line.indexOf(' ');
  String cmd = sp < 0 ? line : line.substring(0, sp), arg = sp < 0 ? "" : line.substring(sp + 1);
  if (cmd == "ping") return "ok";
  if (cmd == "logs") return log_page(arg);
  if (cmd == "crash") return String("ok rst ") + resetReason() + ", last dump: " + lastCrash;

  if (cmd == "device") return link_select(arg.toInt()) ? "ok" : "err no device has paired there";
  if (cmd == "forget") return link_forget(arg.toInt()) ? "ok" : "err no device has paired there";
  if (cmd == "pair") {
    int d = link_pair();
    return d < 0 ? String("err 8 devices have paired already: forget one first") : String("ok ") + d;
  }

  if (!hid_ready()) return "err no iPad is connected";
  if (!hid_begin_command(ipad)) return "err the iPad reconnected, so this was not done";
  String reply;
  if (cmd == "abs") reply = place(arg);
  else if (cmd == "press") { press(); holdUntil = 0; reply = "ok"; }
  else if (cmd == "press_for") reply = pressFor(arg);
  else if (cmd == "release") { release(); reply = "ok"; }
  else if (cmd == "click") { press(); delay(CLICK_MS); release(); reply = "ok"; }
  else if (cmd == "touch") reply = gesture(arg);
  else if (cmd == "type") reply = type(arg);
  else if (cmd == "key") reply = key(arg);
  else if (cmd == "media") { pressMedia(arg.toInt()); reply = "ok"; }
  else return "err unknown command";
  if (hid_ok()) return reply;
  holdUntil = 0;  // hid_poll lifts everything
  return reply.startsWith("err typed ") ? reply : "err a Bluetooth report did not reach the iPad";
}

void setup() {
  Serial.begin(115200);
  esp_task_wdt_config_t wdt = {.timeout_ms = WATCHDOG_MS, .idle_core_mask = 0, .trigger_panic = true};
  esp_task_wdt_reconfigure(&wdt);
  esp_task_wdt_add(NULL);
  readCrash();
  session_begin();
  link_begin();
  log_line("firmware %s, reset %s, %u bytes free", FW_VERSION, resetReason(), (unsigned)ESP.getFreeHeap());
}

void loop() {
  static uint32_t statusAt;
  static bool wasUp;
  esp_task_wdt_reset();

  uint32_t ipad = hid_session();
  if (holdIpad != ipad) holdUntil = 0;
  hid_begin_command(ipad);
  hid_poll(holdUntil != 0);
  bool up = session_up();
  if ((holdUntil && (int32_t)(millis() - holdUntil) >= 0) || (wasUp && !up)) release();  // time is up, or the computer left
  wasUp = up;

  if (up && millis() - statusAt >= 1000) {
    statusAt = millis();
    session_send('s', status());
  }
  link_poll();

  Command c;
  if (!link_next(c, 20)) return;
  String line = c.line;
  int sp = line.indexOf(' ');  // "<id> <command>"
  session_send('r', line.substring(0, sp < 0 ? line.length() : sp) + " " + run(sp < 0 ? "" : line.substring(sp + 1), c.ipad));
}
