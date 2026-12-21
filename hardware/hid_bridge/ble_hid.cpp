#ifdef HID_TRANSPORT_BLE
#include "ble_hid.h"
#include "ble_link.h"
#include "hid_keys.h"
#include "board_support.h"
#include "ble_hid_target.h"
#include "usb_id.h"
#include <NimBLEDevice.h>
#include <NimBLEHIDDevice.h>
#include "nimble/nimble/host/include/host/ble_hs.h"
#include "USBHIDKeyboard.h"
#include "tusb.h"
#include "src/hid/touch_report.h"

static NimBLEHIDDevice *hidDevice;
static NimBLECharacteristic *inputs[3];
static BleHidTarget target;
static unsigned lastGeneration;
static bool failed, releasePending;
static uint8_t mouseButtons, keys[8];
static uint32_t batteryAt, lastReportAt;
static volatile uint32_t reportsSent, reportsFailed, reportsWaited, reportMaxMs;  // ble_hid_diag

// The Bluetooth mouse is relative, or absolute (ble_hid_use_absolute, before ble_hid_begin): the USB absolute
// mouse's report (buttons, X and Y 0-32767 across the screen, wheel) under the same report ID 1, with `move`
// emulated on it as on USB. iPad Air M3, 2026-11-26: it landed, clicked, dragged and long-pressed where aimed.
// iOS keeps the report map it read when it paired: a change reaches it with Service Changed (hid_mode.cpp) or a
// new pairing.
static bool absMouse;
static const int ABS_FULL = 32767, ABS_MOVE_SCALE = 50;  // as AbsMouse (abs_mouse.h)
static uint16_t absX, absY;
static size_t mouseReport() { return absMouse ? 6 : 5; }

void ble_hid_use_absolute(bool on) { absMouse = on; }
bool ble_hid_absolute() { return absMouse; }

// botfingers: the touch screen (ble_hid_use_touch) in place of the mouse, under report ID 1 (src/hid/touch_report.h).
// The mouse calls drive finger 0: moveTo/move set where it is, press puts it down, release lifts it, so `abs`,
// `press`, `release`, `press_for` and `click` work as with the absolute mouse. ble_touch_frame moves several.
static bool touchMode;
static touch_contact contacts[TOUCH_FINGERS];
static const int TOUCH_LIFT_MS = 12;  // between the report that lifts the contacts and the empty one
void ble_hid_use_touch(bool on) { touchMode = on; }
bool ble_hid_touch() { return touchMode; }

static void resetReports() {
  uint8_t zero[8] = {};
  if (touchMode) {
    uint8_t none[TOUCH_REPORT_LEN] = {};
    inputs[0]->setValue(none, sizeof none);
  } else {
    inputs[0]->setValue(zero, mouseReport());
  }
  inputs[1]->setValue(zero, 8);
  inputs[2]->setValue(zero, 2);
}

class HidSubscription : public NimBLECharacteristicCallbacks {
  void onSubscribe(NimBLECharacteristic *, NimBLEConnInfo &info, uint16_t sub) override {
    ble_hid_subscribe(info.getConnHandle(), sub & 1);
  }
};
static HidSubscription hidSubscription;

void ble_hid_begin(NimBLEServer *server) {
  auto *hid = new NimBLEHIDDevice(server);
  hidDevice = hid;
  static uint8_t relMap[] = {
    TUD_HID_REPORT_DESC_MOUSE(HID_REPORT_ID(1)),
    TUD_HID_REPORT_DESC_KEYBOARD(HID_REPORT_ID(2)),
    TUD_HID_REPORT_DESC_CONSUMER(HID_REPORT_ID(3))
  };
  static uint8_t absMap[] = {
    0x05, 0x01, 0x09, 0x02, 0xA1, 0x01,  // Generic Desktop, Mouse, Application
    0x85, 0x01,                          //   report ID 1, as the relative mouse's
    0x09, 0x01, 0xA1, 0x00,              //   Pointer, Physical
    0x05, 0x09, 0x19, 0x01, 0x29, 0x03,  //     Buttons 1-3
    0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x03, 0x81, 0x02,
    0x95, 0x05, 0x81, 0x03,              //     padding
    0x05, 0x01, 0x09, 0x30, 0x09, 0x31,  //     X, Y: absolute, 0-32767
    0x15, 0x00, 0x26, 0xFF, 0x7F, 0x35, 0x00, 0x46, 0xFF, 0x7F, 0x75, 0x10, 0x95, 0x02, 0x81, 0x02,
    0x09, 0x38, 0x15, 0x81, 0x25, 0x7F, 0x35, 0x00, 0x45, 0x00, 0x75, 0x08, 0x95, 0x01, 0x81, 0x06,  // Wheel
    0xC0, 0xC0,
    TUD_HID_REPORT_DESC_KEYBOARD(HID_REPORT_ID(2)),
    TUD_HID_REPORT_DESC_CONSUMER(HID_REPORT_ID(3))
  };
  // botfingers: a touch screen of TOUCH_FINGERS contacts (src/hid/touch_report.h), X and Y 0-32767 over a
  // portrait screen about 17.8 x 24.7 cm (iPad Air 4; iPadOS takes the shape from the screen, not from these).
#define TOUCH_FINGER                                                    \
    0x05, 0x0D, 0x09, 0x22, 0xA1, 0x02,  /* Digitizers, Finger, Logical */ \
    0x09, 0x42, 0x09, 0x32, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x02, 0x81, 0x02, /* Tip Switch, In Range */ \
    0x95, 0x06, 0x81, 0x03,              /* padding */                  \
    0x09, 0x51, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, /* Contact Identifier */ \
    0x05, 0x01, 0x26, 0xFF, 0x7F, 0x75, 0x10, 0x55, 0x0E, 0x65, 0x11, /* 16 bits, 0-32767, cm / 100 */ \
    0x09, 0x30, 0x46, 0xF4, 0x06, 0x81, 0x02, /* X over 17.8 cm */      \
    0x09, 0x31, 0x46, 0xA6, 0x09, 0x81, 0x02, /* Y over 24.7 cm */      \
    0x55, 0x00, 0x65, 0x00, 0x45, 0x00,  /* units off again */          \
    0xC0
  static uint8_t touchMap[] = {
    0x05, 0x0D, 0x09, 0x04, 0xA1, 0x01,  // Digitizers, Touch Screen, Application
    0x85, 0x01,                          //   report ID 1, as the mouse's
    TOUCH_FINGER, TOUCH_FINGER, TOUCH_FINGER, TOUCH_FINGER, TOUCH_FINGER,
    0x05, 0x0D, 0x09, 0x54, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02,  // Contact Count
    0x09, 0x55, 0x25, TOUCH_FINGERS, 0xB1, 0x02,                             // Contact Count Maximum (feature)
    0xC0,
    TUD_HID_REPORT_DESC_KEYBOARD(HID_REPORT_ID(2)),
    TUD_HID_REPORT_DESC_CONSUMER(HID_REPORT_ID(3))
  };
#undef TOUCH_FINGER
  static_assert(sizeof touchMap <= 512, "a BLE report map is at most 512 bytes");
  if (touchMode) hid->setReportMap(touchMap, sizeof touchMap);
  else if (absMouse) hid->setReportMap(absMap, sizeof absMap);
  else hid->setReportMap(relMap, sizeof relMap);
  hid->setManufacturer("ESP32 iPhone Agent");
  hid->setPnp(2, MANINA_USB_VID, MANINA_USB_PID, 0x0101);  // usb_id.h
  hid->setHidInfo(0, 3);
  for (int i = 0; i < 3; i++) inputs[i] = hid->getInputReport(i + 1);
  resetReports();
  inputs[0]->setCallbacks(&hidSubscription);
  hid->getOutputReport(2)->setValue(uint8_t(0));
  if (touchMode) hid->getFeatureReport(1)->setValue(uint8_t(TOUCH_FINGERS));
  // Let the board supply the battery level; a board without a battery reports zero.
  hid->setBatteryLevel(board_battery_percent());
  batteryAt = millis();
}

void ble_hid_disconnected(uint16_t handle) {
  target.disconnect(handle);
}

uint32_t ble_hid_session() { return target.session(); }

uint16_t ble_hid_service_handle() { return hidDevice ? hidDevice->getHidService()->getHandle() : 0; }

void ble_hid_claim(uint16_t handle, bool subscribed) {
  if (target.subscribe(handle, ble_hid_trusted(handle), subscribed)) resetReports();
}

bool ble_hid_allows(int handle) {
  return handle >= 0 && target.allows(handle, ble_hid_trusted(handle));
}

bool ble_hid_ready() {
  return ble_hid_trusted(BleHidTarget::peer(target.session()));
}

bool ble_hid_command_begin(uint32_t session) {
  if (session != target.session()) return false;
  failed = false;
  if (lastGeneration != session) {
    mouseButtons = 0;
    memset(keys, 0, sizeof keys);
    memset(contacts, 0, sizeof contacts);
    releasePending = false;
    lastGeneration = session;
  }
  return true;
}

bool ble_hid_command_ok() {
  // A press may already have reached the phone. Retry its release in the main loop.
  if (failed) releasePending = true;
  return !failed;
}

static void send(int input, const void *data, size_t size) {
  if (failed) return;
  // A notification can also fail during timer expiry or disconnect cleanup, outside a command.
  int handle = BleHidTarget::peer(lastGeneration);
  uint32_t start = millis();
  for (;;) {
    if (handle < 0 || target.session() != lastGeneration || !ble_hid_ready()) {
      failed = releasePending = true;
      reportsFailed++;
      return;
    }
    // As in the video path, retry only when the host runs out of buffers.
    os_mbuf *packet = ble_hs_mbuf_from_flat(data, size);
    int rc = packet ? ble_gatts_notify_custom(handle, inputs[input]->getHandle(), packet) : BLE_HS_ENOMEM;
    if (rc == 0) {
      lastReportAt = millis();
      uint32_t took = lastReportAt - start;
      reportsSent++;
      if (took) reportsWaited++;
      if (took > reportMaxMs) reportMaxMs = took;
      return;
    }
    if (rc != BLE_HS_ENOMEM || millis() - start >= 100) {
      failed = releasePending = true;
      reportsFailed++;
#if DEBUG_SERIAL
      Serial.printf("BLE HID report failed: rc=%d\n", rc);
#endif
      return;
    }
    vTaskDelay(1);
  }
}

void ble_hid_diag(uint32_t *sent, uint32_t *failedReports, uint32_t *waited, uint32_t *maxMs) {
  *sent = reportsSent;
  *failedReports = reportsFailed;
  *waited = reportsWaited;
  *maxMs = reportMaxMs;
  reportMaxMs = 0;
}

void ble_hid_poll(bool timedHold) {
  uint32_t now = millis();
  if (hidDevice && now - batteryAt >= 30000) {
    hidDevice->setBatteryLevel(board_battery_percent(), true);
    batteryAt = now;
  }
  // An explicit press_for has its own deadline. Unbounded idle presses still expire after five seconds.
  if (ble_hid_ready() && (releasePending || (!timedHold && ble_hid_touching() && now - lastReportAt >= 5000))) {
    if (!ble_hid_command_begin(lastGeneration)) return;
    uint8_t zero[8] = {};
    uint8_t up[] = {0, (uint8_t)absX, (uint8_t)(absX >> 8), (uint8_t)absY, (uint8_t)(absY >> 8), 0};  // stays put
    if (touchMode) ble_touch_lift();
    else if (absMouse) send(0, up, sizeof up);
    else send(0, zero, 5);
    send(1, zero, 8);
    send(2, zero, 2);
    if (!failed) {
#if DEBUG_SERIAL
      if (releasePending) Serial.println("BLE HID inputs released after command failure");
#endif
      mouseButtons = 0;
      memset(keys, 0, sizeof keys);
      releasePending = false;
    } else {
      releasePending = true;
    }
  }
}

// botfingers: the touch screen's reports (ble_hid_use_touch)
static void touchReport() {
  uint8_t r[TOUCH_REPORT_LEN];
  touch_encode(r, contacts);
  send(0, r, sizeof r);
}
bool ble_hid_touching() {
  if (!touchMode) return mouseButtons != 0;
  for (auto &c : contacts) if (c.tip) return true;
  return false;
}
// Each finger's position; on: it touches (down, or moved while down), off: lifted. A finger going up is reported
// lifted where it was, then the contact count drops once every finger is up.
void ble_touch_frame(const bool *on, const uint16_t *x, const uint16_t *y) {
  bool up = false, any = false;
  for (int i = 0; i < TOUCH_FINGERS; i++) {
    touch_contact &c = contacts[i];
    if (on[i]) {
      c = {1, 1, x[i], y[i]};
      any = true;
    } else if (c.tip) {
      c.tip = 0;
      up = true;
    }
  }
  if (!up && !any) return;
  touchReport();
  if (!up) return;
  for (auto &c : contacts) if (!c.tip) c.on = 0;
  if (any) return;
  delay(TOUCH_LIFT_MS);
  touchReport();
}
void ble_touch_lift() {
  bool on[TOUCH_FINGERS] = {};
  uint16_t z[TOUCH_FINGERS] = {};
  ble_touch_frame(on, z, z);
  if (failed) return;
  memset(contacts, 0, sizeof contacts);
  touchReport();  // nothing touching, whatever was lost before
}
static void fingerZero() {
  bool on[TOUCH_FINGERS] = {mouseButtons != 0};
  uint16_t x[TOUCH_FINGERS] = {absX}, y[TOUCH_FINGERS] = {absY};
  ble_touch_frame(on, x, y);
}

static void absReport(int8_t wheel) {
  if (touchMode) {
    if (mouseButtons || contacts[0].tip) fingerZero();  // a finger up stays put until it goes down
    return;
  }
  uint8_t r[] = {mouseButtons, (uint8_t)absX, (uint8_t)(absX >> 8), (uint8_t)absY, (uint8_t)(absY >> 8), (uint8_t)wheel};
  send(0, r, sizeof r);
}
void BleHidMouse::move(int8_t x, int8_t y, int8_t wheel, int8_t pan) {
  if (!absMouse && !touchMode) {
    int8_t report[] = {static_cast<int8_t>(mouseButtons), x, y, wheel, pan};
    return send(0, report, sizeof report);
  }
  if (x || y) {
    absX = constrain((long)absX + x * ABS_MOVE_SCALE, 0, ABS_FULL);
    absY = constrain((long)absY + y * ABS_MOVE_SCALE, 0, ABS_FULL);
  }
  absReport(wheel);
}
void BleHidMouse::moveTo(long x, long y) {
  absX = constrain(x, 0, ABS_FULL);
  absY = constrain(y, 0, ABS_FULL);
  absReport(0);
}
// As AbsMouse::glideTo: bounded steps and reports (the 8 s watchdog), each report one notification
void BleHidMouse::glideTo(long x, long y, int step, int ms) {
  step = max(step, 64);
  x = constrain(x, 0, ABS_FULL);
  y = constrain(y, 0, ABS_FULL);
  long x0 = absX, y0 = absY;
  long n = min(max(labs(x - x0), labs(y - y0)) / step + 1, 250L);
  for (long i = 1; i <= n; i++) {
    moveTo(x0 + (x - x0) * i / n, y0 + (y - y0) * i / n);
    delay(ms);
  }
}
bool BleHidMouse::held() const { return ble_hid_touching(); }
void BleHidMouse::press(uint8_t buttons) { mouseButtons |= buttons; move(0, 0); }
void BleHidMouse::release(uint8_t buttons) {
  mouseButtons &= ~buttons;
  if (touchMode && !mouseButtons) {  // every finger up, also the ones a gesture left down (`reset`, the arbiter)
    if (ble_hid_touching()) ble_touch_lift();
    return;
  }
  move(0, 0);
}

void BleHidKeyboard::press(uint8_t key) {
  if (!hid_key_press(keys, key, KeyboardLayout_en_US)) { failed = true; return; }
  send(1, keys, sizeof keys);
}
void BleHidKeyboard::releaseAll() { memset(keys, 0, sizeof keys); send(1, keys, sizeof keys); }
size_t BleHidKeyboard::write(uint8_t value) {
  if (value >= 128) { failed = true; return 0; }
  press(value);
  if (failed) return 0;  // the key-down never reached the phone: not typed
  delay(8);
  releaseAll();  // if only this fails, the character is in; ble_hid_poll releases the key
  delay(8);
  return 1;
}

void BleHidConsumer::press(uint16_t usage) {
  uint8_t report[] = {static_cast<uint8_t>(usage), static_cast<uint8_t>(usage >> 8)};
  send(2, report, sizeof report);
}
void BleHidConsumer::release() { press(0); }
#endif
