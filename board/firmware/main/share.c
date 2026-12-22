#include <stdint.h>
#include "private/esp_coexist_internal.h"

// Bluetooth and Wi-Fi share one radio. As soon as Bluetooth is connected, ESP-IDF's schedule for that gives it half of the
// time, in long slices, and Wi-Fi sleeps through them: three of four video packets were lost. Our touch screen needs a
// millisecond now and then. So the schedule does not hear of Bluetooth, and the two only settle single packets by priority.
// The linker puts this in place of ESP-IDF's function (CMakeLists.txt).

void __real_coex_schm_status_bit_set(uint32_t type, uint32_t status);

void __wrap_coex_schm_status_bit_set(uint32_t type, uint32_t status) {
    if (type != COEX_SCHM_ST_TYPE_BLE) __real_coex_schm_status_bit_set(type, status);
}
