#include "session.h"
#include <Preferences.h>
#include <esp_mac.h>
#include <esp_random.h>
#include "crypto.h"
#include "link.h"
#include "log.h"

const int MAX_COMPUTERS = 4;
const uint32_t SEND_MS = 1000;
const size_t TEXT_MAX = 520;  // in one frame

struct Computer {
  uint8_t id[ID_LEN], key[KEY_LEN];
};
struct Session {
  volatile bool welcomed, up;  // up: its first sealed frame verified
  int computer;
  uint8_t c2b[16], b2c[16];
  uint32_t rx, tx;
};

static Preferences prefs;
static Computer computers[MAX_COMPUTERS];
static int count, oldest;
static Session sessions[LINK_SLOTS];
static uint8_t boardId[6];

extern "C" void crypto_random(uint8_t *p, size_t n) { esp_fill_random(p, n); }

void session_begin() {
  esp_read_mac(boardId, ESP_MAC_BT);
  prefs.begin("cli", true);
  count = prefs.getUChar("n", 0);
  oldest = prefs.getUChar("next", 0);
  if (prefs.getBytes("c", computers, sizeof computers) != sizeof computers || count > MAX_COMPUTERS || oldest >= MAX_COMPUTERS)
    count = oldest = 0;
  prefs.end();
}

static void save() {
  prefs.begin("cli", false);
  prefs.putBytes("c", computers, sizeof computers);
  prefs.putUChar("n", count);
  prefs.putUChar("next", oldest);
  prefs.end();
}

static int find(const uint8_t *id) {
  for (int i = 0; i < count; i++)
    if (!memcmp(computers[i].id, id, ID_LEN)) return i;
  return -1;
}

static int current() {
  for (int i = 0; i < LINK_SLOTS; i++)
    if (sessions[i].up) return i;
  return -1;
}

static void plain(int slot, uint8_t type, const void *p, size_t n) {
  uint8_t out[100];
  n = min(n, sizeof out - 1);
  out[0] = type;
  memcpy(out + 1, p, n);
  link_send(slot, out, n + 1, SEND_MS);
}
static void error(int slot, const char *why) { plain(slot, FRAME_ERROR, why, strlen(why)); }

static void pair(int slot, const uint8_t *p, size_t n) {
  if (n != 32 + ID_LEN) return error(slot, "bad pair request");
  if (!link_pairing_open()) return error(slot, "pairing window closed: unplug and replug the board, then pair within 3 minutes");
  uint8_t priv[32], pub[32], key[KEY_LEN];
  esp_fill_random(priv, sizeof priv);
  bool ok = crypto_pair(priv, p, pub, key);
  memset(priv, 0, sizeof priv);
  if (!ok) return error(slot, "bad key");
  const uint8_t *id = p + 32;
  int i = find(id);
  if (i < 0) {
    i = count < MAX_COMPUTERS ? count++ : oldest;
    oldest = (i + 1) % MAX_COMPUTERS;
  }
  memcpy(computers[i].id, id, ID_LEN);
  memcpy(computers[i].key, key, KEY_LEN);
  save();
  uint8_t out[32 + 6 + MAC_LEN];
  memcpy(out, pub, 32);
  memcpy(out + 32, boardId, 6);
  crypto_mac(key, "paired", id, ID_LEN, NULL, 0, out + 38);
  log_line("session: paired with a computer");
  plain(slot, FRAME_PAIRED, out, sizeof out);
}

static void hello(int slot, const uint8_t *p, size_t n) {
  if (n != ID_LEN + NONCE_LEN) return error(slot, "bad hello");
  int c = find(p);
  if (c < 0) return error(slot, "not paired");
  Session &s = sessions[slot];
  const uint8_t *theirs = p + ID_LEN;
  uint8_t ours[NONCE_LEN], out[NONCE_LEN + 6 + MAC_LEN];
  esp_fill_random(ours, sizeof ours);
  s.up = false;
  if (!crypto_session(computers[c].key, theirs, ours, s.c2b, s.b2c)) return error(slot, "session failed");
  s.computer = c;
  s.rx = s.tx = 0;
  s.welcomed = true;
  memcpy(out, ours, NONCE_LEN);
  memcpy(out + NONCE_LEN, boardId, 6);
  crypto_mac(computers[c].key, "hello", theirs, NONCE_LEN, ours, NONCE_LEN, out + NONCE_LEN + 6);
  plain(slot, FRAME_WELCOME, out, sizeof out);
}

static void data(int slot, const uint8_t *p, size_t n) {
  static uint8_t text[TEXT_MAX];
  Session &s = sessions[slot];
  uint32_t ctr;
  if (!s.welcomed || n > sizeof text + SEAL_OVERHEAD) return;
  int len = crypto_open(s.c2b, 'C', p, n, &ctr, text);
  if (len < 0) return;                                // forged, or for another session
  if (ctr != s.rx + 1) return link_drop(slot);        // a replay, or a frame got lost: start over
  s.rx = ctr;
  if (!s.up) {
    // One computer at a time; the same one may come back before its old link is gone.
    int old = current();
    if (old >= 0 && sessions[old].computer != s.computer) return link_drop(slot);
    if (old >= 0) sessions[old].up = false;
    s.up = true;
    log_line("session: up");
  }
  if (len > 1 && text[0] == 'c') link_push((const char *)text + 1, len - 1);
}

void session_frame(int slot, const uint8_t *p, size_t n) {
  if (slot < 0 || !n) return;
  switch (p[0]) {
    case FRAME_PAIR: return pair(slot, p + 1, n - 1);
    case FRAME_HELLO: return hello(slot, p + 1, n - 1);
    case FRAME_DATA: return data(slot, p, n);
  }
}

void session_reset(int slot) {
  sessions[slot].up = false;
  sessions[slot].welcomed = false;
}
bool session_known(int slot) { return sessions[slot].welcomed; }
bool session_up() { return current() >= 0; }

uint16_t session_mtu() {
  int slot = current();
  return slot < 0 ? 0 : link_mtu(slot);
}

bool session_send(char kind, const String &text) {
  static uint8_t body[1 + TEXT_MAX], frame[sizeof body + SEAL_OVERHEAD];
  int slot = current();
  if (slot < 0) return false;
  Session &s = sessions[slot];
  int room = min<int>(link_mtu(slot) - 3 - SEAL_OVERHEAD - 1, TEXT_MAX);  // 3: the notification's own header
  if (room <= 0 || (kind == 's' && (int)text.length() > room)) return false;  // half a status is no use
  size_t n = min<size_t>(text.length(), room);
  body[0] = kind;
  memcpy(body + 1, text.c_str(), n);
  size_t len = crypto_seal(s.b2c, FRAME_DATA, 'B', s.tx + 1, body, n + 1, frame);
  if (!len || !link_send(slot, frame, len, SEND_MS)) {
    link_drop(slot);  // the computer would miss a frame
    return false;
  }
  s.tx++;
  return true;
}
