# botfingers

Based on [ESP32 iPhone Agent](https://github.com/onehumanbeing/esp32-iphone-agent) by Henry Yuan.

A fork that lets a coding agent on a Windows computer use an iPad:

- **Hands:** the ESP32-S3 board from ESP32 iPhone Agent, paired to the iPad over Bluetooth as a
  five-finger touch screen and a keyboard (Settings > Accessibility > Zoom must be on). Taps land where
  they are aimed with no calibration, and pinch, rotate and multi-finger swipes work. The computer talks
  to the board over Bluetooth too, as the original CLI does.
- **Eyes:** [UxPlay](https://github.com/FDH2/UxPlay) on the computer. The iPad mirrors its screen to
  it over Wi-Fi.

Everything else (the board firmware, the daemon, the CLI, typing, the MCP server) is the original
project's code; the touch screen is added to it. See [ACKNOWLEDGMENTS.md](../ACKNOWLEDGMENTS.md), [LICENSE](../LICENSE) and [NOTICE](../NOTICE).
The original project's README is [README.md](../README.md).

Status: work in progress.
