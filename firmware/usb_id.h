#pragma once
// The board's USB identity, which its Bluetooth HID service repeats. The product id was granted by Espressif to the
// board of the project this one comes from (espressif/usb-pids#493). It differs from 0x1001, the ESP32-S3's bootloader,
// so a computer can tell a running board from one that waits for firmware.
#define USB_VENDOR 0x303A
#define USB_PRODUCT 0x841F
#define USB_MAKER "botfingers"
#define USB_NAME "botfingers"
