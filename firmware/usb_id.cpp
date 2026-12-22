// Puts usb_id.h into the USB device descriptor.
//
// The core starts USB before setup(), so USB.PID() there comes too late; and build flags such as -DUSB_PID do not reach
// it: the variant's pins_arduino.h defines USB_PID itself. So the link replaces the core's one call that hands over the
// descriptor (-Wl,--wrap=tinyusb_init). Without that flag the build fails.
#include "usb_id.h"
#include "esp32-hal-tinyusb.h"

extern "C" esp_err_t __real_tinyusb_init(tinyusb_device_config_t *config);

extern "C" esp_err_t __wrap_tinyusb_init(tinyusb_device_config_t *config) {
  config->vid = USB_VENDOR;
  config->pid = USB_PRODUCT;
  config->product_name = USB_NAME;
  config->manufacturer_name = USB_MAKER;
  return __real_tinyusb_init(config);
}
