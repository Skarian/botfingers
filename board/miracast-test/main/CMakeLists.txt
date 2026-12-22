idf_component_register(SRCS "main.c" "p2p.c" "sink.c" "rtsp.c" INCLUDE_DIRS "."
                       PRIV_REQUIRES esp_wifi esp_netif esp_event nvs_flash lwip esp_timer esp_psram esp_driver_usb_serial_jtag wpa_supplicant mbedtls)
