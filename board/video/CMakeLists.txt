idf_component_register(SRCS "crew.c" INCLUDE_DIRS "include" LDFRAGMENTS "linker.lf")
set(lib "${CMAKE_CURRENT_LIST_DIR}/target/xtensa-esp32s3-none-elf/release/libvideo.a")
add_custom_target(rust_video COMMAND cargo +esp build --release WORKING_DIRECTORY "${CMAKE_CURRENT_LIST_DIR}"
                  BYPRODUCTS "${lib}")
# As a prebuilt library, linker.lf can place it.
add_prebuilt_library(video_rust "${lib}")
add_dependencies(video_rust rust_video)
target_link_libraries(${COMPONENT_LIB} PUBLIC video_rust)
target_link_libraries(video_rust INTERFACE ${COMPONENT_LIB}) # each uses the other
