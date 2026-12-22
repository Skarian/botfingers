#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define NAME "ESP32 TEST"
#define SSID "DIRECT-ESP32-TEST"
// Windows gives up its first try 13 of 22 times on channel 6 and 4 of 10 on channel 1, but 0 of 30 on 11.
#define CHANNEL 11

// Wi-Fi Direct, as a group that is already running: what the phone sees, and the answers it needs before it joins.
void p2p_start(const uint8_t mac[6], void (*pressed)(void));
void p2p_paired(void); // the button is no longer pressed
void p2p_joined(void); // stop listening for other phones: the video needs the radio

// The receiving end of the video: ip is the phone's.
void sink_start(uint32_t ip);

// The picture.
void screen_start(void);
bool screen_wants_key(void); // since the last call a picture was lost
void screen_send(void);      // as a JPEG to the serial port
