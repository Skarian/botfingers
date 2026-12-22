#pragma once
#include <stdbool.h>

// WPS gives out the network's key (64 hex digits) instead of its passphrase. A phone that can do Wi-Fi Direct at 6 GHz
// takes a passphrase as a sign that WPA3 may be used, and then can refuse a network that has only WPA2.
// ESP-IDF has no call for this: it goes into its supplicant. Before each esp_wifi_ap_wps_enable.
bool wps_give_key(void);
