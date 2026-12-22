// botfingers drives an iPad from this computer: the ESP32 Agent board is its Bluetooth mouse and keyboard, and UxPlay
// on this computer is its screen. It is the esp32agent CLI (ESP32 iPhone Agent by Henry Yuan) with botfingers'
// defaults, plus `botfingers setup`.
package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/app"
	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/daemon"
)

const help = `botfingers: an agent on this computer uses an iPad. The ESP32 Agent board is its Bluetooth mouse and
keyboard (this computer talks to it over Bluetooth too); UxPlay on this computer is its screen. Everything is in one folder (BOTFINGERS_HOME, default
%LOCALAPPDATA%\botfingers).

  botfingers setup            build UxPlay into the folder, allow it through the firewall, copy botfingers there
  botfingers setup firmware   flash the board (named botfingers) and set it up for an iPad
  botfingers mcp              the MCP server for an agent, over stdio
  botfingers serve --listen 127.0.0.1:7844 --no-token
                              the same over HTTP (/mcp), to run as a service: the iPad's mirroring then lasts when
                              an agent ends, and while botfingers itself is replaced

The rest are the esp32agent commands:

`

func main() {
	home := os.Getenv("BOTFINGERS_HOME")
	if home == "" {
		base, err := os.UserCacheDir() // %LOCALAPPDATA%
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		home = filepath.Join(base, "botfingers")
	}
	for k, v := range map[string]string{
		"ESP32AGENT_HOME":       home,
		"ESP32AGENT_SCREEN":     "uxplay",
		"ESP32AGENT_IPAD":       "1",
		"ESP32AGENT_UXPLAY_EXE": filepath.Join(home, "uxplay", "bin", "uxplay.exe"),
		"ESP32AGENT_UXPLAY_DIR": filepath.Join(home, "uxplay-frames"),
	} {
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
	app.ServerName = "botfingers"
	args := os.Args[1:]
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "", "help", "-h", "--help":
		fmt.Fprint(os.Stderr, help)
	case "setup":
		os.Exit(setup(home, args[1:]))
	case "daemon":
		if len(args) == 1 || args[1] != "stop" {
			daemon.StartUxPlay() // the screen comes up before the board connects
		}
	case "serve":
		if len(args) > 1 && args[1] == "token" {
			break
		}
		if os.Getenv(workerEnv) != "" {
			os.Unsetenv(workerEnv)
			app.ServeEnd = stdinClosed()
			break
		}
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		code := superviseServe(exe, args, stop)
		if code == 0 {
			daemon.StopUxPlay() // it outlived daemons, so nothing else would end it
		}
		os.Exit(code)
	case "upgrade":
		fmt.Fprintln(os.Stderr, "botfingers is built from source: pull the botfingers repository, build it and run botfingers setup "+
			"(upgrade would install esp32agent over it)")
		os.Exit(1)
	}
	os.Exit(app.Main(args))
}
