#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define NAME "ESP32 TEST"
#define SSID "DIRECT-ESP32-TEST"
// The S23+ lost 0.05% of the packets on 6 and 82% on 11, where strong networks are (same place, -83 dBm). Windows
// however gives up its first try 28 of 42 times on 6, 4 of 10 on 1 and 0 of 30 on 11.
#define CHANNEL 6
extern uint8_t channel; // the one in use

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
