#include "app.h"
#include "wps_key.h"
#include "driver/usb_serial_jtag.h"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_mac.h"
#include "esp_netif.h"
#include "esp_random.h"
#include "esp_system.h"
#include "esp_wifi.h"
#include "esp_wps.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "nvs_flash.h"
#include <string.h>

// Starts everything, and lets phones into our own network. It logs each step of Smart View, from the search to the video.

static const char *TAG = "main";
static SemaphoreHandle_t press, paired;
static uint8_t phone[6]; // the one that mirrors, or zeros
static volatile bool failed;

static void pressed(void) { xSemaphoreGive(press); }

// Only for a new home Wi-Fi: our own network must then move to its channel.
static void again(void) {
    ESP_LOGI(TAG, "starting again");
    vTaskDelay(pdMS_TO_TICKS(300));
    esp_restart();
}

static void event(void *arg, esp_event_base_t base, int32_t id, void *data) {
    if (base == IP_EVENT && id == IP_EVENT_AP_STAIPASSIGNED) {
        ip_event_ap_staipassigned_t *e = data;
        if (air_busy() || sink_busy()) {
            uint16_t aid;
            ESP_LOGW(TAG, "a phone wants to connect, but another device is here");
            if (!esp_wifi_ap_get_sta_aid(e->mac, &aid) && aid) esp_wifi_deauth_sta(aid);
            return;
        }
        ESP_LOGI(TAG, "STEP 5: the phone has address " IPSTR, IP2STR(&e->ip));
        memcpy(phone, e->mac, 6);
        p2p_listen(false);
        sink_start(e->ip.addr);
        return;
    }
    if (base != WIFI_EVENT) return;
    switch (id) {
    case WIFI_EVENT_AP_STACONNECTED: {
        wifi_event_ap_staconnected_t *e = data;
        ESP_LOGI(TAG, "STEP 4: " MACSTR " is on the network", MAC2STR(e->mac));
        break;
    }
    case WIFI_EVENT_AP_STADISCONNECTED: {
        wifi_event_ap_stadisconnected_t *e = data;
        ESP_LOGI(TAG, MACSTR " left, reason %d", MAC2STR(e->mac), e->reason);
        if (!memcmp(phone, e->mac, 6)) { // a phone also leaves once between the pairing and the joining
            memset(phone, 0, 6);
            sink_left();
        }
        break;
    }
    case WIFI_EVENT_AP_WPS_RG_SUCCESS: ESP_LOGI(TAG, "STEP 3: push button pairing done"); xSemaphoreGive(paired); break;
    case WIFI_EVENT_AP_WPS_RG_FAILED: ESP_LOGE(TAG, "push button pairing failed, reason %d", ((wifi_event_ap_wps_rg_fail_reason_t *)data)->reason); failed = true; break;
    case WIFI_EVENT_AP_WPS_RG_TIMEOUT: ESP_LOGE(TAG, "push button pairing timed out"); failed = true; break;
    case WIFI_EVENT_AP_WPS_RG_PBC_OVERLAP: ESP_LOGE(TAG, "two devices pair at once"); failed = true; break;
    }
}

uint8_t channel;

// "j": send the picture. "r": take a recording. "p": let another phone pair. "d" + a line: an action (touch_do).
// "w" + name + byte 31 + password + newline: the home Wi-Fi.
static void keys(void *arg) {
    usb_serial_jtag_driver_config_t c = {.rx_buffer_size = 256, .tx_buffer_size = 4096};
    ESP_ERROR_CHECK(usb_serial_jtag_driver_install(&c));
    for (char k;;) {
        if (usb_serial_jtag_read_bytes(&k, 1, pdMS_TO_TICKS(2000)) != 1) {
            touch_watch();
            continue;
        }
        if (k == 'j') screen_send();
        if (k == 'r') sink_listen();
        if (k == 'p') touch_pair();
        if (k != 'w' && k != 'd') continue;
        char what = k, line[200] = "";
        for (int n = 0; n < sizeof line - 1 && usb_serial_jtag_read_bytes(&k, 1, pdMS_TO_TICKS(1000)) == 1 && k != '\n'; n++) line[n] = k;
        if (what == 'd') { ESP_LOGI(TAG, "%s: %s", line, touch_do(line) ?: "done"); continue; }
        char *password = strchr(line, 31);
        if (!password) continue;
        *password++ = 0;
        home_save(line, password);
        ESP_LOGI(TAG, "home Wi-Fi saved");
        again();
    }
}

void app_main(void) {
    ESP_ERROR_CHECK(nvs_flash_init());
    ESP_ERROR_CHECK(esp_netif_init());
    ESP_ERROR_CHECK(esp_event_loop_create_default());
    esp_netif_create_default_wifi_ap();
    screen_start();
    touch_start();
    press = xSemaphoreCreateBinary();
    paired = xSemaphoreCreateBinary();
    xTaskCreatePinnedToCore(keys, "keys", 6144, NULL, 3, NULL, 1);

    wifi_init_config_t init = WIFI_INIT_CONFIG_DEFAULT();
    init.nvs_enable = false;
    ESP_ERROR_CHECK(esp_wifi_init(&init));
    ESP_ERROR_CHECK(esp_event_handler_register(WIFI_EVENT, ESP_EVENT_ANY_ID, event, NULL));
    ESP_ERROR_CHECK(esp_event_handler_register(IP_EVENT, IP_EVENT_AP_STAIPASSIGNED, event, NULL));

    channel = home_join();
    bool online = home_online();

    wifi_config_t ap = {.ap = {.ssid = SSID, .ssid_len = strlen(SSID), .channel = channel, .authmode = WIFI_AUTH_WPA2_PSK,
                               .pairwise_cipher = WIFI_CIPHER_TYPE_CCMP, .max_connection = 2, .beacon_interval = 100}};
    snprintf((char *)ap.ap.password, sizeof ap.ap.password, "%08lx%08lx", esp_random(), esp_random());
    ESP_ERROR_CHECK(esp_wifi_set_mode(online ? WIFI_MODE_APSTA : WIFI_MODE_AP));
    ESP_ERROR_CHECK(esp_wifi_set_config(WIFI_IF_AP, &ap));
    // As other Wi-Fi Direct groups are: no protected management frames, 20 MHz.
    ESP_ERROR_CHECK(esp_wifi_disable_pmf_config(WIFI_IF_AP));
    ESP_ERROR_CHECK(esp_wifi_set_bandwidth(WIFI_IF_AP, WIFI_BW_HT20));
    if (online) {
        mcp_start();
        air_start();
    }

    esp_wps_config_t wps = WPS_CONFIG_INIT_DEFAULT(WPS_TYPE_PBC);
    strcpy(wps.factory_info.manufacturer, "botfingers");
    strcpy(wps.factory_info.device_name, NAME);
    configASSERT(wps_give_key());
    ESP_ERROR_CHECK(esp_wifi_ap_wps_enable(&wps));

    uint8_t mac[6];
    ESP_ERROR_CHECK(esp_wifi_get_mac(WIFI_IF_AP, mac));
    p2p_start(mac, pressed);
    ESP_LOGI(TAG, "STEP 1: \"" NAME "\" is on the air, " MACSTR ", channel %d", MAC2STR(mac), channel);

    for (;;) {
        if (xSemaphoreTake(press, pdMS_TO_TICKS(20)))
            ESP_LOGI(TAG, "STEP 2: a phone asks to join; button pressed: %s", esp_err_to_name(esp_wifi_ap_wps_start(NULL)));
        if (failed) {
            failed = false;
            esp_wifi_ap_wps_disable();
            xSemaphoreGive(paired);
        }
        if (xSemaphoreTake(paired, 0)) { // ESP-IDF turns WPS off after a success, and its element goes from the beacon
            vTaskDelay(pdMS_TO_TICKS(150));
            p2p_paired();
            wps_give_key();
            ESP_LOGI(TAG, "ready to pair again: %s", esp_err_to_name(esp_wifi_ap_wps_enable(&wps)));
        }
    }
}
