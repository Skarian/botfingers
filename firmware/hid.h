// The Bluetooth touch screen, keyboard and media keys that the iPad sees.
#pragma once
#include <Arduino.h>
class NimBLEServer;

void hid_begin(NimBLEServer *server);  // adds the service
uint16_t hid_service();                // its handle, for hiding it from computers (link.cpp)

// The iPad that gets the reports: the first paired one that listens to them, until it leaves.
void hid_subscribed(uint16_t conn);
void hid_left(uint16_t conn);
bool hid_is_target(int conn);
bool hid_ready();        // there is one
String hid_peer();       // its Bluetooth address, which stays the same; "": none
uint32_t hid_session();  // changes when it leaves

// Before a command that came in during that session; false when the iPad has changed since.
bool hid_begin_command(uint32_t session);
bool hid_ok();                       // every report since then went out
void hid_poll(bool timed);           // lifts what a failed command left down, and a finger that nobody moved for 5 s, unless timed

void hid_fingers(int n, const uint16_t *x, const uint16_t *y);  // these are down now, there
void hid_finger(uint16_t x, uint16_t y);                        // only the first
void hid_lift();                                                // every finger
bool hid_finger_down();

bool hid_key_down(uint8_t key);  // as well as those that are down; false: no such key
void hid_keys_up();
void hid_media(uint16_t usage);  // a consumer key down, 0: up
