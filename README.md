# botfingers

An agent on your Windows PC uses your iPad or your Android phone, with nothing installed on them.

- **Hands:** a small ESP32-S3 board is a Bluetooth touch screen and keyboard for the device. The PC tells it over Bluetooth
  what to do: tap, swipe, drag, pinch, type.
- **Eyes:** the device mirrors its screen to the PC: an iPad over AirPlay, received by
  [UxPlay](https://github.com/FDH2/UxPlay), an Android device over Miracast, received by Windows.
- **Brain:** any agent that speaks MCP, such as Claude Code. It gets tools like `tap`, `swipe` and `type_text`, and each
  one answers with a picture of the screen.

It is tested on an iPad Air 4 with iPadOS 27 and a Galaxy S23+. An iPhone should work the same way, but nobody has tried it
yet. An Android device must be able to mirror over Miracast, which Google's Pixels can't.

## What you need

- Windows 11 with Bluetooth, [Go](https://go.dev/dl/) and [Git](https://git-scm.com/)
- an ESP32-S3 board with 8 MB of flash and octal PSRAM, and a USB data cable
- an iPad on the same Wi-Fi network as the PC, or an Android device with Miracast; for that the PC needs Wi-Fi turned on

## Set it up

On the PC, in a terminal:

```
git clone https://github.com/Skarian/botfingers
cd botfingers
go build ./cmd/botfingers
.\botfingers setup             # builds UxPlay; Windows asks for an administrator once, for the firewall
.\botfingers setup firmware    # flashes the board on USB and pairs this PC with it
```

On the iPad:

1. **Settings > Bluetooth:** tap `botfingers` and a four-digit code under Other Devices, then Pair. The board takes new
   devices for 3 minutes after it gets power.
2. **Settings > Accessibility > Zoom:** turn it on. iPadOS takes the board's touches only then. So that nothing looks
   zoomed, set Zoom Region to Full Screen Zoom, turn Show Controller off, and double-tap with three fingers if the
   picture is magnified.

For an Android device, run this once on the PC:

```
.\botfingers setup android     # builds the receiver and starts it when you log in; asks for an administrator once
```

Then tell your agent "add my android phone". It lets the board pair with it and says what to tap: `botfingers` under
Bluetooth, then `botfingers` under Smart View (or Cast) in the Quick Settings. It needs neither USB debugging nor Zoom. The
first time, the phone asks for a PIN, which the agent tells you. Its screen is received only while you are logged in to
Windows.

If the picture comes seconds late or in blocks, the phone's radio is probably jumping between your Wi-Fi network and the
mirroring. With a MediaTek Wi-Fi card in the PC, `setup android` prevents that by mirroring at 2.4 GHz.

After that the board only needs power, from any USB charger near both.

## Use it

Add the MCP server to your agent, with the path that `botfingers setup` printed. For Claude Code:

```
claude mcp add botfingers -- C:\Users\YOU\AppData\Local\botfingers\botfingers.exe mcp
```

Then, on the iPad, open Control Center, tap Screen Mirroring and choose botfingers. The first time, tell your agent "add
my ipad". From then on "connect to my ipad" is enough, or just ask it to do something there.

A device needs two things: the board's Bluetooth connected to it, and its screen mirroring to the PC. The agent sees both
for each of your devices, notices when the wrong one is mirroring, and tells you what to do. The board touches one device
at a time, and changes over in some seconds when you ask for another one. To add another one, tell your agent: it lets the
board pair with it.

With `botfingers serve` it runs as a service over HTTP instead, and mirroring lasts when an agent ends.
`botfingers help` lists the other commands.

The agent can do whatever you can do on the iPad, and it sees everything on the screen. Recordings of what it did stay in
`%LOCALAPPDATA%\botfingers` on the PC.

## Playbooks

A playbook is a short script that does a job you do often in one call, without the agent looking at each step. There are
two to start from in [playbooks/ipados](playbooks/ipados): `open-app.js` and `open-page.js`. Agents run them with
`run_playbook`, and [this guide](internal/mcp/playbooks.md) says how to build one.

## Find your way around

```
cmd/botfingers/     the program: its commands, setup, flashing the board
internal/
  mcp/              the tools an agent sees
  daemon/           the process that holds the connection: sessions, actions, pictures, recordings, playbooks
  touch/            gestures and keys, as commands to the board
  board/            the Bluetooth link to the board
  mirror/           the screen: UxPlay for an iPad, a small Miracast receiver (miracast.cs) for Android
  config/           paired boards and settings
firmware/           the board's program (Arduino)
playbooks/          saved jobs
bench/              measures how well models do with the tools
docs/               the protocol between the PC and the board
```

A tap goes from `mcp` to `daemon` to `touch` to `board`, over Bluetooth to `firmware`, and from there to the iPad. The
picture comes back through `mirror`.

To test:

```
go test ./...
make -C firmware/tests    # on Linux, with libmbedtls-dev
```

## Credits

Based on [ESP32 iPhone Agent](https://github.com/onehumanbeing/esp32-iphone-agent) by Henry Yuan. If you show botfingers
in a public demo, video or post, please credit that project too.

The screen comes from [UxPlay](https://github.com/FDH2/UxPlay) (GPL-3.0), which runs as a separate program. That iPadOS
takes a Bluetooth touch screen while Zoom is on was shown by
[ios-ble-hid-multitouch](https://github.com/chenshaorong0118/ios-ble-hid-multitouch) and
[IceScreenTouch](https://github.com/shinplaster/IceScreenTouch); none of their code is in here.

[MIT License](LICENSE)
