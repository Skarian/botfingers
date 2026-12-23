idf_component_register(INCLUDE_DIRS "include")
set(lib "${CMAKE_CURRENT_LIST_DIR}/target/xtensa-esp32s3-none-elf/release/libairplay.a")
add_custom_target(rust_airplay COMMAND cargo +esp rustc --release --crate-type staticlib --target xtensa-esp32s3-none-elf -Zbuild-std=core
                  WORKING_DIRECTORY "${CMAKE_CURRENT_LIST_DIR}" BYPRODUCTS "${lib}")
add_prebuilt_library(airplay_rust "${lib}")
add_dependencies(airplay_rust rust_airplay)
target_link_libraries(${COMPONENT_LIB} INTERFACE airplay_rust)
