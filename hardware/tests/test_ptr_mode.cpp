// The pointer a USB+BLE board boots with (hid_bridge/src/hid/ptr_mode.h).
#include <assert.h>
#include <stdio.h>
#include "../hid_bridge/src/hid/ptr_mode.h"

int main() {
  // A new board (no hid namespace, or nothing saved): USB mode, relative
  assert(!ptr_mode_abs_at_boot(false, false, false));
  // USB: what was chosen
  assert(ptr_mode_abs_at_boot(true, true, false));
  assert(!ptr_mode_abs_at_boot(true, false, false));
  // BLE: relative, chosen or not (an iPhone takes no presses from the absolute BLE mouse)
  assert(!ptr_mode_abs_at_boot(true, true, true));
  assert(!ptr_mode_abs_at_boot(false, true, true));

  // Service Changed only when the phone read another map before
  assert(!ptr_mode_map_changed(-1, 1) && !ptr_mode_map_changed(-1, 0));
  assert(!ptr_mode_map_changed(1, 1) && !ptr_mode_map_changed(0, 0));
  assert(ptr_mode_map_changed(0, 1) && ptr_mode_map_changed(1, 0));
  // botfingers: the touch screen is a map of its own, whatever the mouse would be
  assert(ptr_mode_map(false, false) == 0 && ptr_mode_map(true, false) == 1);
  assert(ptr_mode_map(false, true) == 2 && ptr_mode_map(true, true) == 2);
  assert(ptr_mode_map_changed(0, 2) && ptr_mode_map_changed(2, 0) && !ptr_mode_map_changed(2, 2));
  puts("pointer mode at boot: USB relative unless absolute is chosen, BLE always relative, map changes announced");
  return 0;
}
