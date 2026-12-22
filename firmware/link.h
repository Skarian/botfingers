// The radio: the connections to the iPad and the computer (docs/board-protocol.md). Buffer sizes: nimble_cfg.h.
#pragma once
#include <Arduino.h>

const int LINK_SLOTS = 2;

struct Command {
  uint32_t ipad;  // hid_session() when it came in
  char line[512];
};

void link_begin();
void link_poll();                             // drops links without a job, and shows the board to whoever is missing
bool link_next(Command &c, uint32_t wait_ms); // the next command from the computer

// The devices (0-7), of which one is wanted at a time.
bool link_select(int device);  // change to it; false: nobody has paired there
int link_pair();               // let a new one pair, for 3 minutes; which it will be, -1: all are taken
bool link_forget(int device);
int link_device();             // the wanted one, or the one that may pair
int link_pairing_left();       // seconds, 0: not pairing

// For hid.cpp
bool link_trusts(int conn);                      // a paired iPad on an encrypted link
void link_ipad_listens(uint16_t conn, bool on);  // to the touch screen's reports

// For session.cpp; slot: of the computer's link
void link_push(const char *line, size_t n);
bool link_send(int slot, const uint8_t *frame, size_t n, uint32_t timeout_ms);
uint16_t link_mtu(int slot);
void link_drop(int slot);
bool link_pairing_open();  // for computers
