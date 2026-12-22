package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/daemon"
)

const (
	arduinoURL = "https://downloads.arduino.cc/arduino-cli/arduino-cli_1.4.1_Windows_64bit.zip"
	esp32Index = "https://espressif.github.io/arduino-esp32/package_esp32_index.json"
	esp32Core  = "esp32:esp32@3.3.12"
	nimble     = "NimBLE-Arduino@2.5.1"
	fqbn       = "esp32:esp32:esp32s3:USBMode=default,CDCOnBoot=cdc,FlashSize=8M,PSRAM=opi,PartitionScheme=default_8MB"
	boardName  = "botfingers"
)

func setupFirmware(home string, client *daemon.Client) error {
	sketch, err := findSketch()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "tools", "arduino")
	cli := filepath.Join(dir, "arduino-cli.exe")
	if _, err := os.Stat(cli); err != nil {
		step("downloading arduino-cli")
		z := filepath.Join(dir, "arduino-cli.zip")
		if err := download(arduinoURL, z); err != nil {
			return err
		}
		if err := unzipOne(z, "arduino-cli.exe", cli); err != nil {
			return err
		}
		os.Remove(z)
	}
	cmdOf := func(args ...string) *exec.Cmd {
		cmd := exec.Command(cli, args...)
		cmd.Env = append(os.Environ(),
			"ARDUINO_DIRECTORIES_DATA="+filepath.Join(dir, "data"),
			"ARDUINO_DIRECTORIES_DOWNLOADS="+filepath.Join(dir, "downloads"),
			"ARDUINO_DIRECTORIES_USER="+filepath.Join(dir, "user"),
			"ARDUINO_BOARD_MANAGER_ADDITIONAL_URLS="+esp32Index)
		return cmd
	}
	arduino := func(args ...string) error { return runCmd(cmdOf(args...)) }
	query := func(args ...string) ([]byte, error) { return cmdOf(args...).Output() }
	step("installing the ESP32 core and NimBLE into %s", dir)
	for _, a := range [][]string{{"core", "update-index"}, {"core", "install", esp32Core}, {"lib", "install", nimble}} {
		if err := arduino(a...); err != nil {
			return err
		}
	}
	step("building the firmware, named %s", boardName)
	cfg := filepath.ToSlash(filepath.Join(sketch, "nimble_cfg.h"))
	if strings.Contains(cfg, " ") {
		return fmt.Errorf("the firmware build cannot take a path with spaces: %s", cfg)
	}
	defs := "-DHID_DUAL=1 -DHID_TRANSPORT_BLE=1 -DBOARD_NAME=" + boardName + " -include " + cfg
	build := filepath.Join(dir, "build")
	if err := arduino("compile", "-b", fqbn, "--build-property", "compiler.cpp.extra_flags="+defs,
		"--build-property", "compiler.c.extra_flags="+defs, "--build-property", "compiler.c.elf.extra_flags=-Wl,--wrap=tinyusb_init",
		"--output-dir", build, sketch); err != nil {
		return err
	}
	client.StopRunning() // it holds the board's port
	port, err := bootloader(query)
	if err != nil {
		return err
	}
	step("flashing on %s", port)
	if err := arduino("upload", "-b", fqbn, "-p", port, "--input-dir", build, sketch); err != nil {
		return err
	}
	step("waiting for the board to start, then pairing with it over Bluetooth (its pairing window is open now)")
	time.Sleep(8 * time.Second)
	if err := request(client, daemon.Request{Cmd: "pair"}); err != nil {
		return fmt.Errorf("could not pair over Bluetooth; unplug the board, plug it in again, run botfingers pair within 3 minutes, "+
			"then botfingers device send hidmode ble and botfingers device send ptrmode touch: %w", err)
	}
	step("setting the board up as a Bluetooth touch screen (it restarts)")
	for _, cmd := range []string{`net {"mode":"off"}`, "hidmode ble", "ptrmode touch"} {
		if err := request(client, daemon.Request{Cmd: "send", Text: cmd}); err != nil {
			return fmt.Errorf("could not set the board up; run botfingers device send %s: %w", cmd, err)
		}
		if cmd == "hidmode ble" {
			time.Sleep(8 * time.Second)
		}
	}
	step(`done. On the iPad: Settings > Bluetooth, forget the old board if it is listed, then pair "%s" when it shows`, boardName)
	return nil
}

// boardPorts lists the COM ports of the board's USB ids (hardware/hid_bridge/usb_id.h) or its ROM bootloader's.
func boardPorts(arduino func(...string) ([]byte, error), pid string) []string {
	out, err := arduino("board", "list", "--format", "json")
	if err != nil {
		return nil
	}
	var list struct {
		Ports []struct {
			Port struct {
				Address    string            `json:"address"`
				Properties map[string]string `json:"properties"`
			} `json:"port"`
		} `json:"detected_ports"`
	}
	json.Unmarshal(out, &list)
	var ps []string
	for _, p := range list.Ports {
		if strings.EqualFold(p.Port.Properties["vid"], "0x303A") && strings.EqualFold(p.Port.Properties["pid"], pid) {
			ps = append(ps, p.Port.Address)
		}
	}
	return ps
}

// bootloader restarts the board into its ROM bootloader and returns that port: opening its port at 1200 baud does
// that (Windows' mode command opens it at that rate). A blank board is in the bootloader already.
func bootloader(arduino func(...string) ([]byte, error)) (string, error) {
	const app, rom = "0x841F", "0x1001"
	if ps := boardPorts(arduino, rom); len(ps) > 0 {
		return ps[0], nil
	}
	ps := boardPorts(arduino, app)
	if len(ps) == 0 {
		return "", errors.New("no board on USB: plug it into this computer with a data cable")
	}
	exec.Command("mode", ps[0]+":", "BAUD=1200").Run() // the port drops as the board restarts, so mode may fail
	var boot []string
	if !waitFor(func() bool { boot = boardPorts(arduino, rom); return len(boot) > 0 }, 30*time.Second) {
		return "", errors.New("the board did not restart into its bootloader: hold its BOOT button, press RESET, let go " +
			"of BOOT, then run botfingers setup firmware again")
	}
	time.Sleep(time.Second)
	return boot[0], nil
}

// findSketch is hardware/hid_bridge in the botfingers checkout this is run from.
func findSketch() (string, error) {
	dir, _ := os.Getwd()
	for {
		s := filepath.Join(dir, "hardware", "hid_bridge")
		if _, err := os.Stat(filepath.Join(s, "hid_bridge.ino")); err == nil {
			return s, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", errors.New("run botfingers setup firmware inside the botfingers repository (it builds hardware/hid_bridge)")
		}
		dir = up
	}
}

func waitFor(ok func() bool, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func unzipOne(zipPath, name, dst string) error {
	z, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if filepath.Base(f.Name) != name {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return err
		}
		defer r.Close()
		w, err := os.Create(dst)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, r); err != nil {
			w.Close()
			return err
		}
		return w.Close()
	}
	return fmt.Errorf("%s has no %s", zipPath, name)
}
