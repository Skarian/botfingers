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
const char *home_key(void); // what an agent must know to use the board

void mcp_start(void); // the agent's side, on the home network

extern uint8_t channel; // the one in use

// Wi-Fi Direct, as a group that is already running: what the phone sees, and the answers it needs before it joins.
void p2p_start(const uint8_t mac[6], void (*pressed)(void));
void p2p_paired(void); // the button is no longer pressed
void p2p_listen(bool on); // for other phones: not during a video, which needs the radio

// The receiving end of the video: ip is the phone's. Only while it is not busy.
void sink_start(uint32_t ip);
void sink_left(void); // the phone is no longer on our network
void sink_listen(void); // also without a phone
bool sink_busy(void); // until the phone has left
void sink_end(void);
int sink_catch_up(void); // returns when the video is from now on; how many ms it is still behind

// AirPlay, over the home Wi-Fi.
void air_start(void);
bool air_busy(void);
void air_end(void);
void air_catch_up(void);

// The picture.
void screen_start(void);
void screen_clear(void); // there is none any more
unsigned screen_behind(void); // how many pictures wait for the decoder
bool screen_wants_key(void); // since the last call a picture was lost
const uint8_t *screen_jpeg(size_t *size); // one caller at a time
bool screen_size(size_t *width, size_t *height); // false: nothing yet
void screen_catch_up(void); // returns when all that has arrived by now is in the picture
void screen_send(void);      // as a JPEG to the serial port

// The Bluetooth touch screen and keyboard.
void touch_start(void);
void touch_pair(void);                 // for 3 minutes a new device may pair; the one that is here leaves, and its picture
int touch_held(void); // ms that a finger or key of the last action stayed down longer than it should, at most
const char *touch_do(const char *line); // such as "tap 100 200", see board/hands; what went wrong, or NULL.
void touch_watch(void); // to be called every 2 s or so
bool touch_device(uint8_t address[7]);  // the one that is here; false: none
bool touch_expect(const uint8_t address[7]); // this one from now on, no other; false: it never paired. It and the next write to the flash
void touch_forget(const uint8_t address[7]);

// The devices that the agent has registered (devices.c). What went wrong, or NULL.
void devices_start(void);
const char *devices_register(const char *json); // the one that is here: {"name", "info", "default_orientation", "wait_ms"}; what is left out stays
const char *devices_connect(const char *name);
const char *devices_remove(const char *name);
char *devices_list(void); // JSON, to be freed
bool devices_here(const char **orientation); // whether one that is registered is connected; which way round it is
const char *devices_orientation(const char *name); // until the mirroring ends, instead of the default
#define WAIT_MOST 15000 // ms
int devices_wait(const char *line); // from the end of this action to its picture, in ms
void devices_session_over(void);
bool devices_know(const uint8_t address[7]);
const char *devices_turn(int *turn); // of the one that is here: how many quarter turns the picture is from its touch screen
