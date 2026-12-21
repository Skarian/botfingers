# Acknowledgments

botfingers is a fork of [ESP32 iPhone Agent](https://github.com/onehumanbeing/esp32-iphone-agent)
(Manina AI) by Henry Yuan, licensed under the MIT License. Almost all of the code here is theirs: the
board firmware, the daemon, the pointer calibration and aiming, the MCP server and the CLI. botfingers
adds a UxPlay screen source and a setup command, so an agent on a computer can use an iPad with the
board as its hands and the computer as its eyes.

The original copyright notice and license are kept in [LICENSE](LICENSE) and [NOTICE](NOTICE), as the
MIT License requires.

The screen comes from [UxPlay](https://github.com/FDH2/UxPlay), an AirPlay mirroring receiver
(GPL-3.0). botfingers runs it as a separate program and does not include its code.

If you show botfingers in a public demo, video or post, please credit ESP32 iPhone Agent too:

    Based on ESP32 iPhone Agent by Henry Yuan
    https://github.com/onehumanbeing/esp32-iphone-agent
