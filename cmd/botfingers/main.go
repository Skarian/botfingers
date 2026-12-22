// botfingers lets an agent on this computer use an iPad: a small board is its finger and keyboard, over Bluetooth, and
// UxPlay on this computer is its screen.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/daemon"
	"github.com/Skarian/botfingers/internal/mcp"
	"github.com/Skarian/botfingers/internal/mirror"
)

const help = `botfingers: an agent on this computer uses an iPad or an Android device.

Set up:
  botfingers setup              build UxPlay, which receives the iPad's screen, and let it through the firewall
  botfingers setup android      build the receiver of an Android device's screen, and start it with Windows
  botfingers setup firmware     flash the board and set it up (inside the botfingers repository)
  botfingers pair | unpair      pair this computer with the board, within 3 minutes of plugging the board in

For agents (MCP):
  botfingers mcp                over stdio
  botfingers serve [--listen ADDRESS] [--no-token]
                                over HTTP, on 127.0.0.1:7844 unless told otherwise, to run as a service: mirroring
                                lasts when an agent ends, and while botfingers itself is replaced
  botfingers serve token        the token that requests must carry

To find a fault:
  botfingers devices            your devices, and whether each is connected and mirroring
  botfingers boards             the boards in range
  botfingers board info         the state of the board and what it is connected to
  botfingers board send TEXT    one raw command to the board (docs/board-protocol.md)
  botfingers logs [--board]     the end of botfingers' log, or the board's own
  botfingers daemon stop        stop the process that holds the connection; it starts again by itself
  botfingers version

--device NAME, or BOTFINGERS_DEVICE, says which device, or which board by its id, if there are several. Everything is kept in one folder:
%LOCALAPPDATA%\botfingers, or BOTFINGERS_HOME.
`

func main() {
	log.SetFlags(log.LstdFlags)
	args := os.Args[1:]
	if len(args) == 0 {
		args = []string{"help"}
	}
	if err := run(args); err != nil {
		json.NewEncoder(os.Stdout).Encode(daemon.Response{Status: "error", Error: err.Error()})
		os.Exit(1)
	}
}

func run(args []string) error {
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(os.Stderr, help)
		return nil
	case "version", "--version":
		return show(map[string]string{"version": version()})
	}
	home, err := config.Home()
	if err != nil {
		return err
	}
	client := &daemon.Client{Dir: home, Version: version()}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	device := fs.String("device", os.Getenv("BOTFINGERS_DEVICE"), "a device's name, or a board's id or its last 4 digits")
	listen := fs.String("listen", "127.0.0.1:7844", "serve: the address")
	noToken := fs.Bool("no-token", false, "serve: take requests without the token, from this computer only")
	ofBoard := fs.Bool("board", false, "logs: the board's own")
	words, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	ask := func(req daemon.Request) error {
		req.Device = *device
		return request(client, req)
	}
	switch cmd := strings.Join(append([]string{args[0]}, words...), " "); {
	case cmd == "setup":
		return setup(home, client)
	case cmd == "setup android":
		return setupAndroid(home)
	case cmd == "setup firmware":
		return setupFirmware(home, client)
	case cmd == "devices", cmd == "boards", cmd == "pair", cmd == "unpair":
		return ask(daemon.Request{Cmd: cmd})
	case cmd == "board info":
		return ask(daemon.Request{Cmd: "info"})
	case strings.HasPrefix(cmd, "board send "):
		return ask(daemon.Request{Cmd: "send", Text: strings.TrimPrefix(cmd, "board send ")})
	case cmd == "logs" && *ofBoard:
		return ask(daemon.Request{Cmd: "boardlog"})
	case cmd == "logs":
		path := daemon.LogPath(home)
		return show(map[string]string{"path": path, "log": tail(path, 50)})
	case cmd == "daemon":
		return runDaemon(home)
	case cmd == "daemon stop":
		message := "no daemon was running"
		if client.StopRunning() {
			message = "daemon stopping"
		}
		return show(map[string]string{"message": message})
	case cmd == "mcp":
		(&mcp.Server{Client: client}).Stdio(os.Stdin, os.Stdout)
		return nil
	case cmd == "serve token":
		token, err := mcp.Token(home)
		if err != nil {
			return err
		}
		return show(map[string]string{"token": token})
	case cmd == "serve" && os.Getenv(childEnv) == "":
		return serveParent(home, args)
	case cmd == "serve":
		os.Unsetenv(childEnv)
		token := ""
		if !*noToken {
			if token, err = mcp.Token(home); err != nil {
				return err
			}
		}
		return (&mcp.Server{Client: client}).Serve(untilStdinCloses(), *listen, token)
	default:
		return fmt.Errorf("unknown command %q: see botfingers help", cmd)
	}
}

// parse reads the flags wherever they stand, and returns the other words.
func parse(fs *flag.FlagSet, args []string) (words []string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return words, nil
		}
		words, args = append(words, fs.Arg(0)), fs.Args()[1:]
	}
}

func show(data any) error {
	return json.NewEncoder(os.Stdout).Encode(daemon.Response{Status: "ok", Data: data})
}

// request asks the daemon, and prints what it answers.
func request(client *daemon.Client, req daemon.Request) error {
	line, err := client.Call(req)
	if err != nil {
		return err
	}
	var r daemon.Response
	if err := json.Unmarshal(line, &r); err != nil {
		return fmt.Errorf("an answer from the daemon that can't be read: %w", err)
	}
	if r.Status != "ok" {
		return errors.New(r.Error)
	}
	return show(r.Data)
}

func runDaemon(home string) error {
	cfg, err := config.Load(home)
	if err != nil {
		return err
	}
	l, err := daemon.Listen(home)
	if err != nil {
		return err
	}
	defer os.Remove(daemon.SocketPath(home))
	log.Printf("botfingers %s: the daemon starts", version())
	return (&daemon.Server{Transport: &board.BLE{}, Mirror: mirror.New(home), Cast: mirror.NewMiracast(home), Config: cfg, Dir: home, Version: version(), Idle: 10 * time.Minute}).Serve(l)
}

// serveParent runs the server as a child (reload.go), and ends UxPlay with it when the service is stopped.
func serveParent(home string, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	if code := supervise(exe, args, stop); code != 0 {
		os.Exit(code) // the child has said why
	}
	mirror.New(home).Stop() // it outlives daemons, so nothing else would end it
	return nil
}

// untilStdinCloses: the parent closes it to ask the server to finish; it also closes when the parent is gone.
func untilStdinCloses() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	go func() {
		<-stdinClosed()
		stop()
	}()
	return ctx
}

// version is the commit this was built from.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return "unknown"
}

func tail(path string, n int) string {
	data, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(data), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "")
}
