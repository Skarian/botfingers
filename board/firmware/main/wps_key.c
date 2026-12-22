#include "utils/includes.h"
#include "utils/common.h"
#include "ap/ap_config.h"
#include "ap/hostapd.h"
#include "wps_key.h"

struct hostapd_data *hostapd_get_hapd_data(void);

bool wps_give_key(void) {
    struct hostapd_data *h = hostapd_get_hapd_data();
    if (!h || !h->conf || !h->conf->ssid.wpa_psk || !h->conf->ssid.wpa_passphrase) return false;
    char *to = h->conf->ssid.wpa_passphrase; // 65 bytes, see hostap_init
    for (int i = 0; i < 32; i++) sprintf(to + 2 * i, "%02x", h->conf->ssid.wpa_psk->psk[i]);
    return true;
}
