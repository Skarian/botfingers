#pragma once
#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

#define NAME "ESP32 TEST"
#define SSID "DIRECT-ESP32-TEST"
#define CHANNEL 6 // only if nothing better is known

// The home Wi-Fi.
uint8_t home_join(void); // returns the channel for our own network: the router's, or the quietest one without a home Wi-Fi
void home_save(const char *ssid, const char *password);
bool home_online(void);
int home_signal(void);
void home_serve(void); // the picture for the home network

extern uint8_t channel; // the one in use

// Wi-Fi Direct, as a group that is already running: what the phone sees, and the answers it needs before it joins.
void p2p_start(const uint8_t mac[6], void (*pressed)(void));
void p2p_paired(void); // the button is no longer pressed
void p2p_joined(void); // stop listening for other phones: the video needs the radio

// The receiving end of the video: ip is the phone's.
void sink_start(uint32_t ip);
void sink_listen(void); // also without a phone

// The picture.
void screen_start(void);
bool screen_wants_key(void); // since the last call a picture was lost
const uint8_t *screen_jpeg(size_t *size); // one caller at a time
bool screen_area(int *left, int *width, int *height, int *whole_width); // what screen_jpeg shows; false: nothing yet
void screen_watch(bool on); // on before an action; off if it is not to be waited for
bool screen_settle(int64_t began, int64_t ended); // after it: waits for its answer; false: the screen moves on and on
void screen_send(void);      // as a JPEG to the serial port

// The Bluetooth touch screen and keyboard.
void touch_start(void);
void touch_pair(void);                 // for 3 minutes another phone may pair
const char *touch_do(const char *line); // such as "tap 100 200", see board/hands; what went wrong, or NULL
