// The computer's side of the link (docs/board-protocol.md): pairing, session keys and sealed frames.
#pragma once
#include <Arduino.h>

void session_begin();  // loads the paired computers
bool session_up();     // a computer controls the board
uint16_t session_mtu();
bool session_send(char kind, const String &text);  // 'r' a reply, 's' the status; from the loop only

// For link.cpp; slot: of the computer's link
void session_frame(int slot, const uint8_t *p, size_t n);  // it wrote this
void session_reset(int slot);                              // it left
bool session_known(int slot);                              // it is paired here
