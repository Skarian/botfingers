# botfingers

Based on [ESP32 iPhone Agent](https://github.com/onehumanbeing/esp32-iphone-agent) by Henry Yuan.

A fork that lets a coding agent on a Windows computer use an iPad:

- **Hands:** the ESP32-S3 board from ESP32 iPhone Agent, paired to the iPad as a Bluetooth mouse and
  keyboard. The computer talks to the board over Bluetooth too, as the original CLI does.
- **Eyes:** [UxPlay](https://github.com/FDH2/UxPlay) on the computer. The iPad mirrors its screen to
  it over Wi-Fi.

Everything else (calibration, aiming, taps, swipes, typing, the MCP server) is the original project's
code. See [ACKNOWLEDGMENTS.md](../ACKNOWLEDGMENTS.md), [LICENSE](../LICENSE) and [NOTICE](../NOTICE).
The original project's README is [README.md](../README.md).

Status: work in progress.
