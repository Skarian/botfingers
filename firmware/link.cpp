#include "link.h"
#include <esp_mac.h>
#include <atomic>
#include <NimBLEDevice.h>
#include <Preferences.h>
#include "nimble/nimble/host/include/host/ble_hs.h"
extern "C" {
#include "nimble/nimble/host/src/ble_hs_priv.h"  // one link's ATT channel (hideHidFrom)
}
#include "hid.h"
#include "log.h"
#include "session.h"
#include "slots.h"
#include "version.h"

static_assert(MYNEWT_VAL(MSYS_1_BLOCK_COUNT) == 64 && MYNEWT_VAL(BLE_ATT_PREFERRED_MTU) == 517 &&
              MYNEWT_VAL(BLE_MAX_CONNECTIONS) == 5 && !MYNEWT_VAL(BLE_ROLE_OBSERVER) && !MYNEWT_VAL(BLE_EXT_ADV) &&
              MYNEWT_VAL(BLE_STORE_MAX_BONDS) == 8, "build with -include nimble_cfg.h, as `botfingers setup firmware` does");

#define UUID(s) "6e400001-a9e8-4b1b-9c39-6d6f8a3c" s
const uint32_t PAIRING_MS = 3 * 60 * 1000;  // after power-on, or when asked for a new device. Else nobody new gets in, so nobody nearby can take over
const uint32_t GRACE_MS = 15000;            // a link without a job (slots.h) is dropped then
const uint32_t TURN_MS = 1000, COMPUTERS_TURN_MS = 250;
// The number of this firmware's table of services. iPadOS keeps the table that it read when it paired: count up when the
// services or the report map change, and it is told once to read them again.
const uint8_t TABLE = 1;

static NimBLEServer *server;
static NimBLECharacteristic *in, *inNoReply, *out;
static QueueHandle_t commands;

struct Slot {
  volatile int conn;          // -1: free
  volatile uint32_t since;
  volatile int device;        // which of our addresses it came to: a device's (0-7), or COMPUTER
  volatile bool dropped;      // we asked for its end
  volatile bool listens;      // a computer: to `out`; an iPad: to the reports
  std::atomic<bool> trusted;  // an iPad: pairing or encryption is complete
};
static Slot slots[LINK_SLOTS];

// Each device (iPad, phone) pairs with an address of its own, and only the address of the one that is wanted is shown. So
// the others can't come in, and the board changes between them without pairing again.
const int DEVICES = 8, COMPUTER = -1, NOBODY = -2;
static NimBLEAddress owners[DEVICES];      // who paired with each address; null: nobody
static std::atomic<int> selected{0};       // the device that is wanted
static std::atomic<int> pairing{NOBODY};   // the free address shown meanwhile, for a new device
static std::atomic<uint32_t> pairingFrom{0};
static std::atomic<int> shown{NOBODY};     // the address that was advertised last

static int wantedDevice() { return pairing >= 0 ? pairing.load() : selected.load(); }

// pairable: a new device may pair with that address now. The first one of all may without being asked for.
static bool pairable(int d) { return owners[d].isNull() && (d == pairing || (d == 0 && link_pairing_open())); }

static void saveDevices() {
  uint8_t b[DEVICES][7] = {};
  for (int i = 0; i < DEVICES; i++) {
    b[i][0] = owners[i].getType();
    memcpy(b[i] + 1, owners[i].getVal(), 6);
  }
  Preferences p;
  p.begin("hid", false);
  p.putBytes("owners", b, sizeof b);
  p.putUChar("selected", selected);
  p.end();
}

static void loadDevices() {
  uint8_t b[DEVICES][7] = {};
  Preferences p;
  p.begin("hid", true);
  bool kept = p.getBytes("owners", b, sizeof b) == sizeof b;
  selected = p.getUChar("selected", 0) % DEVICES;
  p.end();
  for (int i = 0; kept && i < DEVICES; i++) owners[i] = NimBLEAddress(b[i] + 1, b[i][0]);
  if (!kept && NimBLEDevice::getNumBonds()) owners[0] = NimBLEDevice::getBondedAddress(0);  // from before there were several
}

static bool tableChanged;

static int slotOf(int conn) {
  for (int i = 0; i < LINK_SLOTS; i++)
    if (slots[i].conn == conn) return i;
  return -1;
}

// slotFor takes a slot on first sight: a paired iPad's restored subscriptions and encryption can be reported before
// onConnect.
static int slotFor(int conn) {
  int i = slotOf(conn);
  if (i < 0 && (i = slotOf(-1)) >= 0) {
    slots[i].listens = false;
    slots[i].trusted = false;
    slots[i].dropped = false;
    slots[i].since = millis();
    ble_gap_conn_desc d;
    bool own = ble_gap_conn_find(conn, &d) == 0 && d.our_ota_addr.type == BLE_ADDR_PUBLIC;
    slots[i].device = own ? 0 : shown.load();
    slots[i].conn = conn;
  }
  return i;
}

static bool encrypted(int conn) {
  ble_gap_conn_desc d;
  return conn >= 0 && ble_gap_conn_find(conn, &d) == 0 && d.sec_state.encrypted;
}

bool link_trusts(int conn) {
  ble_gap_conn_desc d;
  int i = conn < 0 ? -1 : slotOf(conn);
  return i >= 0 && slots[i].trusted && slots[i].device == wantedDevice() && ble_gap_conn_find(conn, &d) == 0 && d.sec_state.bonded &&
         d.sec_state.encrypted;
}

void link_ipad_listens(uint16_t conn, bool on) {
  int i = on ? slotFor(conn) : slotOf(conn);
  if (i < 0) return;
  slots[i].listens = on;
  if (on) hid_subscribed(conn);
  else hid_left(conn);
}

static void showFace();

static void saveTable() {
  Preferences p;
  p.begin("hid", false);
  p.putUChar("table", TABLE);
  p.end();
}

class OnServer : public NimBLEServerCallbacks {
  void onConnect(NimBLEServer *s, NimBLEConnInfo &ci) override {
    int conn = ci.getConnHandle();
    if (slotFor(conn) < 0) { s->disconnect(conn); return; }
    // 15 ms, no latency, 4 s supervision; on 1M: on a weak link 2M times out again and again.
    s->setDataLen(conn, 251);
    s->updateConnParams(conn, 12, 12, 0, 400);
    showFace();
  }
  void onDisconnect(NimBLEServer *, NimBLEConnInfo &ci, int reason) override {
    int conn = ci.getConnHandle(), i = slotOf(conn);
    if (i >= 0) {
      log_line("link: conn %d left, reason 0x%x", conn, reason);
      slots[i].trusted = false;
      hid_left(conn);
      slots[i].conn = -1;
      session_reset(i);
      for (auto &s : slots)  // another iPad that listens is next
        if (s.conn >= 0 && s.listens) hid_subscribed(s.conn);
    }
    showFace();
  }
  void onAuthenticationComplete(NimBLEConnInfo &ci) override {
    if (!ci.isEncrypted()) return;
    int conn = ci.getConnHandle();
    NimBLEAddress a = ci.getIdAddress();
    int s = slotFor(conn), dev = s < 0 ? NOBODY : slots[s].device;
    if (dev < 0) return;
    if (owners[dev] != a) {
      int old = -1;
      for (int i = 0; i < DEVICES; i++)
        if (owners[i] == a) old = i;
      if (!pairable(dev)) {
        log_line("link: conn %d wanted to pair, but nobody asked for a new device", conn);
        if (old < 0) NimBLEDevice::deleteBond(a);
        server->disconnect(conn);
        return;
      }
      if (old >= 0) owners[old] = NimBLEAddress{};  // it paired again
      owners[dev] = a;
      selected = dev;
      pairing = NOBODY;
      saveDevices();
      log_line("link: device %d paired", dev);
    }
    if (tableChanged) {
      log_line("link: conn %d is told that the services changed", conn);
      server->sendServiceChangedIndication();
      tableChanged = false;  // once: told on every connection, iOS drops what it knows again and again
      saveTable();
    }
    // It may have subscribed before its encryption was back.
    slots[s].trusted = true;
    if (slots[s].listens) hid_subscribed(conn);
  }
};

class OnComputer : public NimBLECharacteristicCallbacks {
  void onWrite(NimBLECharacteristic *c, NimBLEConnInfo &ci) override {
    const NimBLEAttValue &frame = c->getValue();
    session_frame(slotFor(ci.getConnHandle()), frame.data(), frame.length());
  }
  void onSubscribe(NimBLECharacteristic *, NimBLEConnInfo &ci, uint16_t how) override {
    int i = how & 1 ? slotFor(ci.getConnHandle()) : slotOf(ci.getConnHandle());
    if (i >= 0) slots[i].listens = how & 1;
  }
};

// A computer must not see the touch screen and keyboard: macOS asks its user to pair with any HID service it finds. The
// table of services is one for both, so each request on a computer's link runs with the HID service hidden. The host
// handles one request at a time, so the iPad's link never sees it hidden.
static ble_l2cap_rx_fn *attRx;  // NimBLE's own, the same for every link

static int computerAttRx(ble_l2cap_chan *chan) {
  uint16_t svc = hid_service();
  if (svc) ble_gatts_svc_set_visibility(svc, 0);
  int rc = attRx(chan);
  if (svc) ble_gatts_svc_set_visibility(svc, 1);
  return rc;
}

static void hideHidFrom(uint16_t conn) {
  ble_hs_lock();
  ble_hs_conn *c = ble_hs_conn_find(conn);
  ble_l2cap_chan *chan = c ? ble_hs_conn_chan_find_by_scid(c, BLE_L2CAP_CID_ATT) : nullptr;
  if (chan && chan->rx_fn != computerAttRx) {
    attRx = chan->rx_fn;
    chan->rx_fn = computerAttRx;
  }
  ble_hs_unlock();
}

static int onGap(ble_gap_event *e, void *) {  // the connect event comes ahead of the link's first request
  if (e->type == BLE_GAP_EVENT_CONNECT && e->connect.status == 0) {
    int i = slotFor(e->connect.conn_handle);
    if (i < 0 || slots[i].device == COMPUTER) hideHidFrom(e->connect.conn_handle);
  }
  return 0;
}

static Peer peer(int i) {
  int conn = slots[i].conn;
  if (conn < 0) return {};
  int d = slots[i].device;
  bool asks = d >= 0 && !encrypted(conn) && pairable(d);  // the device asks its user
  return {true, d == COMPUTER, session_known(i) || hid_is_target(conn), asks || millis() - slots[i].since <= GRACE_MS};
}

static NimBLEAdvertisementData ipadAdv, computerAdv;
static SemaphoreHandle_t faceLock;
static uint8_t ourMac[6];

// The device 0 comes to the board's own address, the others and the computers to random static ones that are made from it,
// the same on every start: a new one each time left computers with a list of them.
static bool useAddress(int who) {
  if (who == 0) return NimBLEDevice::setOwnAddrType(BLE_OWN_ADDR_PUBLIC);
  uint8_t a[6];
  for (int i = 0; i < 6; i++) a[i] = ourMac[5 - i] ^ 0xA5;  // NimBLE's are little-endian
  if (who > 0) a[0] ^= who;
  a[5] |= 0xC0;  // random static: the top two bits set
  return NimBLEDevice::setOwnAddr(a) && NimBLEDevice::setOwnAddrType(BLE_OWN_ADDR_RANDOM);
}

static int countLinks() {
  int n = 0;
  ble_hs_lock();
  while (ble_hs_conn_find_by_idx(n)) n++;
  ble_hs_unlock();
  return n;
}

// showFace brings advertising to the face wanted now; a connection ends it, so this also starts it again. One face at a
// time: two need extended advertising, and with it NimBLE hands out connection numbers that its host has no room for.
static void showFace() {
  xSemaphoreTake(faceLock, portMAX_DELAY);
  Peer p[LINK_SLOTS];
  int known = 0, all = countLinks();
  bool midway = false;
  for (int i = 0; i < LINK_SLOTS; i++) {
    p[i] = peer(i);
    known += p[i].up;
    midway |= p[i].up && slots[i].device > 0 && !encrypted(slots[i].conn);
  }
  Face want = wanted_face(p, LINK_SLOTS, millis() % TURN_MS < COMPUTERS_TURN_MS);
  int who = want == FACE_NONE ? NOBODY : want == FACE_COMPUTER ? COMPUTER : wantedDevice();
  // NimBLE has one random address for all: it must not change while a device pairs with it, nor before we know which one
  // a new link came to.
  if (midway || known != all) who = NOBODY;
  static int now = NOBODY;
  NimBLEAdvertising *adv = NimBLEDevice::getAdvertising();
  bool active = adv->isAdvertising();
  if (known == all && (!active || who != now)) {
    if (active) adv->stop();
    now = NOBODY;
    if (who != NOBODY && useAddress(who) && adv->setAdvertisementData(who == COMPUTER ? computerAdv : ipadAdv)) {
      shown = who;
      if (adv->start()) now = who;
    }
  }
  xSemaphoreGive(faceLock);
}

static void setUpFaces(const std::string &name) {
  for (auto *d : {&ipadAdv, &computerAdv}) d->setFlags(BLE_HS_ADV_F_DISC_GEN | BLE_HS_ADV_F_BREDR_UNSUP);
  ipadAdv.setCompleteServices(NimBLEUUID(UUID("0000")));  // no such service: it tells a computer whose board this is
  ipadAdv.addServiceUUID(NimBLEUUID(uint16_t(0x1812)));   // HID
  ipadAdv.addServiceUUID(NimBLEUUID(uint16_t(0x180f)));   // battery
  ipadAdv.setAppearance(0x03c2);                          // mouse
  computerAdv.setCompleteServices(NimBLEUUID(UUID("0010")));
  NimBLEAdvertisementData scan;
  scan.setName(name);
  NimBLEDevice::getAdvertising()->setScanResponseData(scan);
}

void link_begin() {
  for (auto &s : slots) s.conn = -1;
  commands = xQueueCreate(6, sizeof(Command));
  faceLock = xSemaphoreCreateMutex();
  Preferences p;
  p.begin("hid", false);
  tableChanged = p.getUChar("table", 0) != TABLE;
  p.end();

  char name[32];
  esp_read_mac(ourMac, ESP_MAC_BT);
  snprintf(name, sizeof name, BOARD_NAME " %02X%02X", ourMac[4], ourMac[5]);
  NimBLEDevice::init(name);
  NimBLEDevice::setMTU(517);
  NimBLEDevice::setPower(9);  // dBm
  NimBLEDevice::setDefaultPhy(BLE_GAP_LE_PHY_1M_MASK, BLE_GAP_LE_PHY_1M_MASK);
  NimBLEDevice::setSecurityAuth(true, false, true);  // bonding, Just Works, LE Secure Connections
  NimBLEDevice::setSecurityIOCap(BLE_HS_IO_NO_INPUT_OUTPUT);
  NimBLEDevice::setSecurityInitKey(BLE_SM_PAIR_KEY_DIST_ENC | BLE_SM_PAIR_KEY_DIST_ID);
  NimBLEDevice::setSecurityRespKey(BLE_SM_PAIR_KEY_DIST_ENC | BLE_SM_PAIR_KEY_DIST_ID);
  NimBLEDevice::setCustomGapHandler(onGap);
  loadDevices();

  server = NimBLEDevice::createServer();
  server->setCallbacks(new OnServer());
  NimBLEService *svc = server->createService(UUID("0010"));
  const size_t most = sizeof(Command::line) + 64;
  in = svc->createCharacteristic(UUID("0011"), NIMBLE_PROPERTY::WRITE, most);
  inNoReply = svc->createCharacteristic(UUID("0013"), NIMBLE_PROPERTY::WRITE_NR, most);
  out = svc->createCharacteristic(UUID("0012"), NIMBLE_PROPERTY::NOTIFY);
  auto *computer = new OnComputer();
  for (auto *c : {in, inNoReply, out}) c->setCallbacks(computer);
  hid_begin(server);
  server->start();
  setUpFaces(name);
  showFace();
  log_line("link: %s, device %d of %d paired", name, selected.load(), NimBLEDevice::getNumBonds());
}

void link_poll() {
  if (pairing >= 0 && millis() - pairingFrom > PAIRING_MS) pairing = NOBODY;
  for (int i = 0; i < LINK_SLOTS; i++) {
    int conn = slots[i].conn, d = slots[i].device;
    if (conn < 0 || slots[i].dropped || !(slot_idle(peer(i)) || (d >= 0 && d != wantedDevice()))) continue;
    log_line("link: conn %d %s, dropped", conn, d >= 0 && d != wantedDevice() ? "is not the wanted device" : "does nothing here");
    slots[i].dropped = true;
    hid_left(conn);
    server->disconnect(conn);
  }
  showFace();
}

bool link_select(int d) {
  if (d < 0 || d >= DEVICES || owners[d].isNull()) return false;
  pairing = NOBODY;
  if (selected != d) {
    selected = d;
    saveDevices();
  }
  link_poll();
  return true;
}

int link_pair() {
  for (int d = 0; d < DEVICES; d++) {
    if (!owners[d].isNull()) continue;
    pairingFrom = millis();
    pairing = d;
    link_poll();
    return d;
  }
  return -1;
}

bool link_forget(int d) {
  if (d < 0 || d >= DEVICES || owners[d].isNull()) return false;
  NimBLEAddress a = owners[d];
  owners[d] = NimBLEAddress{};
  saveDevices();
  NimBLEDevice::deleteBond(a);  // ends its link too
  return true;
}

int link_device() { return wantedDevice(); }
int link_pairing_left() { return pairing >= 0 ? (int)(PAIRING_MS - min(PAIRING_MS, millis() - pairingFrom)) / 1000 : 0; }

bool link_next(Command &c, uint32_t wait_ms) { return xQueueReceive(commands, &c, pdMS_TO_TICKS(wait_ms)) == pdTRUE; }

void link_push(const char *line, size_t n) {
  static Command c;  // the host's task only
  c.ipad = hid_session();
  n = min(n, sizeof c.line - 1);
  memcpy(c.line, line, n);
  c.line[n] = 0;
  xQueueSend(commands, &c, 0);  // full: the computer gets no answer
}

// As hid.cpp's send: through the host, which says when it has no room.
bool link_send(int slot, const uint8_t *frame, size_t n, uint32_t timeout_ms) {
  if (n + 3 > link_mtu(slot)) return false;
  for (uint32_t start = millis(); millis() - start <= timeout_ms; vTaskDelay(1)) {
    int conn = slots[slot].conn;
    if (conn < 0 || !slots[slot].listens) return false;
    os_mbuf *packet = ble_hs_mbuf_from_flat(frame, n);
    int rc = packet ? ble_gatts_notify_custom(conn, out->getHandle(), packet) : BLE_HS_ENOMEM;
    if (rc != BLE_HS_ENOMEM) return rc == 0;
  }
  return false;
}

uint16_t link_mtu(int slot) {
  int conn = slots[slot].conn;
  uint16_t m = conn >= 0 ? server->getPeerMTU(conn) : 0;
  return m ? m : 23;
}

void link_drop(int slot) {
  int conn = slots[slot].conn;
  if (conn >= 0) server->disconnect(conn);
}

bool link_pairing_open() { return millis() < PAIRING_MS; }
