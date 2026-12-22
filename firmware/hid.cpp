#include "hid.h"
#include <NimBLEDevice.h>
#include <NimBLEHIDDevice.h>
#include "nimble/nimble/host/include/host/ble_hs.h"
#include "USBHIDKeyboard.h"  // KeyboardLayout_en_US
#include "tusb.h"            // the keyboard's and media keys' descriptors
#include "keys.h"
#include "link.h"
#include "target.h"
#include "touch.h"
#include "usb_id.h"

const uint32_t IDLE_LIFT_MS = 5000;
const int LIFT_GAP_MS = 12;     // between the report that lifts the fingers and the empty one
const uint32_t SEND_MS = 100;   // how long a report waits for room in the Bluetooth host

enum { TOUCH, KEYS, MEDIA, INPUTS };

static NimBLEHIDDevice *device;
static NimBLECharacteristic *inputs[INPUTS];
static IpadTarget target;
static uint32_t session;               // of the command that runs
static bool failed, releasePending;
static touch_contact contacts[TOUCH_FINGERS];
static uint8_t keys[8];
static uint32_t lastReport;

// A touch screen of TOUCH_FINGERS fingers (touch.h), X and Y 0-32767 over a portrait screen of about 17.8 x 24.7 cm
// (iPad Air 4; iPadOS takes the shape from the screen, not from these).
#define FINGER                                                          \
    0x05, 0x0D, 0x09, 0x22, 0xA1, 0x02,  /* Digitizers, Finger, Logical */ \
    0x09, 0x42, 0x09, 0x32, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x02, 0x81, 0x02, /* Tip Switch, In Range */ \
    0x95, 0x06, 0x81, 0x03,              /* padding */                  \
    0x09, 0x51, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, /* Contact Identifier */ \
    0x05, 0x01, 0x26, 0xFF, 0x7F, 0x75, 0x10, 0x55, 0x0E, 0x65, 0x11, /* 16 bits, 0-32767, cm / 100 */ \
    0x09, 0x30, 0x46, 0xF4, 0x06, 0x81, 0x02, /* X over 17.8 cm */      \
    0x09, 0x31, 0x46, 0xA6, 0x09, 0x81, 0x02, /* Y over 24.7 cm */      \
    0x55, 0x00, 0x65, 0x00, 0x45, 0x00,  /* units off again */          \
    0xC0
static uint8_t reportMap[] = {
    0x05, 0x0D, 0x09, 0x04, 0xA1, 0x01,  // Digitizers, Touch Screen, Application
    0x85, TOUCH + 1,                     //   report ID
    FINGER, FINGER, FINGER, FINGER, FINGER,
    0x05, 0x0D, 0x09, 0x54, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02,  // Contact Count
    0x09, 0x55, 0x25, TOUCH_FINGERS, 0xB1, 0x02,                             // Contact Count Maximum (feature)
    0xC0,
    TUD_HID_REPORT_DESC_KEYBOARD(HID_REPORT_ID(KEYS + 1)),
    TUD_HID_REPORT_DESC_CONSUMER(HID_REPORT_ID(MEDIA + 1))
};
#undef FINGER
static_assert(sizeof reportMap <= 512, "a Bluetooth report map is at most 512 bytes");

static void clearReports() {
  uint8_t none[TOUCH_REPORT_LEN] = {};
  inputs[TOUCH]->setValue(none, sizeof none);
  inputs[KEYS]->setValue(none, sizeof keys);
  inputs[MEDIA]->setValue(none, 2);
}

class OnSubscribe : public NimBLECharacteristicCallbacks {
  void onSubscribe(NimBLECharacteristic *, NimBLEConnInfo &info, uint16_t how) override {
    link_ipad_listens(info.getConnHandle(), how & 1);
  }
};

void hid_begin(NimBLEServer *server) {
  device = new NimBLEHIDDevice(server);
  device->setReportMap(reportMap, sizeof reportMap);
  device->setManufacturer(USB_MAKER);
  device->setPnp(2, USB_VENDOR, USB_PRODUCT, 0x0101);
  device->setHidInfo(0, 3);
  for (int i = 0; i < INPUTS; i++) inputs[i] = device->getInputReport(i + 1);
  clearReports();
  inputs[TOUCH]->setCallbacks(new OnSubscribe());
  device->getOutputReport(KEYS + 1)->setValue(uint8_t(0));
  device->getFeatureReport(TOUCH + 1)->setValue(uint8_t(TOUCH_FINGERS));
  device->setBatteryLevel(100);  // it has no battery, and 0 would show as an empty one
}

uint16_t hid_service() { return device ? device->getHidService()->getHandle() : 0; }

void hid_subscribed(uint16_t conn) {
  if (link_trusts(conn) && target.claim(conn)) clearReports();
}
void hid_left(uint16_t conn) { target.leave(conn); }
bool hid_is_target(int conn) { return conn >= 0 && IpadTarget::conn(target.session()) == conn && link_trusts(conn); }
bool hid_ready() { return hid_is_target(IpadTarget::conn(target.session())); }
uint32_t hid_session() { return target.session(); }

String hid_peer() {
  ble_gap_conn_desc d;
  int conn = IpadTarget::conn(target.session());
  if (!hid_is_target(conn) || ble_gap_conn_find(conn, &d)) return "";
  const uint8_t *a = d.peer_id_addr.val;  // little-endian
  char s[13];
  snprintf(s, sizeof s, "%02x%02x%02x%02x%02x%02x", a[5], a[4], a[3], a[2], a[1], a[0]);
  return s;
}

bool hid_begin_command(uint32_t s) {
  if (s != target.session()) return false;
  failed = false;
  if (session != s) {  // another iPad, or the same again: nothing is down on it
    memset(keys, 0, sizeof keys);
    memset(contacts, 0, sizeof contacts);
    releasePending = false;
    session = s;
  }
  return true;
}

bool hid_ok() { return !failed; }

// One report, straight through the NimBLE host: it says when it has no room, so that we can wait and lose none.
static void send(int input, const void *data, size_t size) {
  if (failed) return;
  int conn = IpadTarget::conn(session);
  for (uint32_t start = millis();; vTaskDelay(1)) {
    if (conn < 0 || target.session() != session || !hid_ready()) break;
    os_mbuf *packet = ble_hs_mbuf_from_flat(data, size);
    int rc = packet ? ble_gatts_notify_custom(conn, inputs[input]->getHandle(), packet) : BLE_HS_ENOMEM;
    if (rc == 0) {
      lastReport = millis();
      return;
    }
    if (rc != BLE_HS_ENOMEM || millis() - start >= SEND_MS) break;
  }
  failed = releasePending = true;  // something may be down on the iPad: hid_poll lifts it
}

void hid_poll(bool timed) {
  bool idle = !timed && hid_finger_down() && millis() - lastReport >= IDLE_LIFT_MS;
  if (!hid_ready() || !(releasePending || idle) || !hid_begin_command(session)) return;
  hid_lift();
  hid_keys_up();
  hid_media(0);
  releasePending = failed;
}

static void sendContacts() {
  uint8_t r[TOUCH_REPORT_LEN];
  touch_encode(r, contacts);
  send(TOUCH, r, sizeof r);
}

void hid_fingers(int n, const uint16_t *x, const uint16_t *y) {
  for (int i = 0; i < n; i++) contacts[i] = {1, 1, x[i], y[i]};
  sendContacts();
}
void hid_finger(uint16_t x, uint16_t y) { hid_fingers(1, &x, &y); }

bool hid_finger_down() {
  for (auto &c : contacts)
    if (c.tip) return true;
  return false;
}

// Each finger is first reported lifted where it was, then none is there.
void hid_lift() {
  if (hid_finger_down()) {
    for (auto &c : contacts) c.tip = 0;
    sendContacts();
    delay(LIFT_GAP_MS);
  }
  if (failed) return;
  memset(contacts, 0, sizeof contacts);
  sendContacts();
}

bool hid_key_down(uint8_t key) {
  if (!hid_key_press(keys, key, KeyboardLayout_en_US)) return false;
  send(KEYS, keys, sizeof keys);
  return true;
}
void hid_keys_up() {
  memset(keys, 0, sizeof keys);
  send(KEYS, keys, sizeof keys);
}
void hid_media(uint16_t usage) {
  uint8_t r[] = {(uint8_t)usage, (uint8_t)(usage >> 8)};
  send(MEDIA, r, sizeof r);
}
