idf_component_register(SRCS "main.c" "home.c" "mcp.c" "p2p.c" "sink.c" "screen.c" "rtsp.c" "touch.c" "devices.c" "share.c" "air.c" "wps_key.c" INCLUDE_DIRS "."
                       EMBED_TXTFILES tools.json
                       PRIV_REQUIRES json video airplay bt esp_coex esp_http_server esp_wifi esp_netif esp_event nvs_flash lwip esp_timer esp_psram esp_driver_usb_serial_jtag wpa_supplicant mbedtls)

# wps_key.c looks inside the supplicant, so it must see the same structures.
idf_component_get_property(wpa wpa_supplicant COMPONENT_LIB)
target_compile_definitions(${COMPONENT_LIB} PRIVATE $<TARGET_PROPERTY:${wpa},COMPILE_DEFINITIONS>)
target_include_directories(${COMPONENT_LIB} PRIVATE $<TARGET_PROPERTY:${wpa},INCLUDE_DIRECTORIES>)

target_link_libraries(${COMPONENT_LIB} INTERFACE "-Wl,--wrap=coex_schm_status_bit_set" "-u __wrap_coex_schm_status_bit_set") # share.c
