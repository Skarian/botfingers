idf_component_register(SRCS "main.c" INCLUDE_DIRS "." LDFRAGMENTS "linker.lf"
                       PRIV_REQUIRES esp_timer esp_psram esp_rom)
if(NOT CMAKE_BUILD_EARLY_EXPANSION)
    configure_file("$ENV{CLIP}" "${CMAKE_CURRENT_BINARY_DIR}/clip.h264" COPYONLY)
    target_add_binary_data(${COMPONENT_LIB} "${CMAKE_CURRENT_BINARY_DIR}/clip.h264" BINARY)
    set(rust "${CMAKE_CURRENT_LIST_DIR}/../rust")
    set(lib "${rust}/target/xtensa-esp32s3-none-elf/release/libdecode.a")
    add_custom_target(rust_decode COMMAND cargo +esp build --release WORKING_DIRECTORY "${rust}" BYPRODUCTS "${lib}")
    # As a prebuilt library, linker.lf can place it: from flash the decoder would run at half speed.
    add_prebuilt_library(decode "${lib}")
    add_dependencies(decode rust_decode)
    target_link_libraries(${COMPONENT_LIB} PRIVATE decode)
endif()
