package main

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/app"
)

// Everything setup fetches and builds goes in the botfingers folder: tools/ (MSYS2 for the UxPlay build, arduino-cli
// for the firmware; both can be deleted after setup) and uxplay/ (UxPlay with its GStreamer, what the daemon runs).
// Nothing is installed system-wide except one firewall rule, so the iPad can reach UxPlay.

const (
	msysURL    = "https://repo.msys2.org/distrib/msys2-x86_64-latest.sfx.exe"
	uxplayRepo = "https://github.com/FDH2/UxPlay"
	uxplayRev  = "026f9ba0a59d41002958e32f594c50d4be12c687" // UxPlay 1.74 (master, not tagged yet)
	arduinoURL = "https://downloads.arduino.cc/arduino-cli/arduino-cli_1.4.1_Windows_64bit.zip"
	esp32Index = "https://espressif.github.io/arduino-esp32/package_esp32_index.json"
	esp32Core  = "esp32:esp32@3.3.12"
	nimble     = "NimBLE-Arduino@2.5.1"
	firewall   = "botfingers UxPlay"
	boardName  = "botfingers"
	// As hardware/flash.sh builds the default image (both USB and BLE HID; the board is switched to BLE after).
	fqbn = "esp32:esp32:esp32s3:USBMode=default,CDCOnBoot=cdc,FlashSize=8M,PSRAM=opi,PartitionScheme=default_8MB"
)

var msysPackages = []string{"git", "mingw-w64-ucrt-x86_64-gcc", "mingw-w64-ucrt-x86_64-cmake", "mingw-w64-ucrt-x86_64-ninja",
	"mingw-w64-ucrt-x86_64-pkgconf", "mingw-w64-ucrt-x86_64-libplist", "mingw-w64-ucrt-x86_64-openssl",
	"mingw-w64-ucrt-x86_64-gstreamer", "mingw-w64-ucrt-x86_64-gst-plugins-base", "mingw-w64-ucrt-x86_64-gst-plugins-good",
	"mingw-w64-ucrt-x86_64-gst-plugins-bad", "mingw-w64-ucrt-x86_64-gst-libav"}

func setup(home string, args []string) int {
	if runtime.GOOS != "windows" {
		fmt.Fprintln(os.Stderr, "botfingers setup is for Windows")
		return 1
	}
	var err error
	switch {
	case len(args) == 0:
		err = setupAll(home)
	case args[0] == "firmware":
		err = setupFirmware(home)
	default:
		err = errors.New("usage: botfingers setup [firmware]")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "setup:", err)
		return 1
	}
	return 0
}

func setupAll(home string) error {
	exe, err := installSelf(home)
	if err != nil {
		return err
	}
	if err := setupUxPlay(home); err != nil {
		return err
	}
	if err := setupFirewall(filepath.Join(home, "uxplay", "bin", "uxplay.exe")); err != nil {
		return err
	}
	step("done. The MCP server is: %s mcp", exe)
	fmt.Println(`
Next, if the board is new or not flashed by botfingers yet: botfingers setup firmware

Once:
  1. Power the board (any USB charger) and run botfingers pair within 3 minutes (its pairing window).
  2. iPad: Settings > Bluetooth, pair the board when it shows.
  3. iPad: Settings > Accessibility > Zoom on (iPadOS takes the board's touches only then). So nothing looks zoomed:
     Zoom Region = Full Screen Zoom, Show Controller off, and if it zoomed in, double-tap with three fingers.
  4. Landscape with the camera on the left (Home button on the right)? Set ESP32AGENT_IPAD_LANDSCAPE=left.
Then each time:
  5. Run any botfingers command (it starts UxPlay), then on the iPad open Control Center, tap Screen Mirroring, tap botfingers.`)
	return nil
}

// installSelf copies this program to the botfingers folder, where the MCP server runs it from.
func installSelf(home string) (string, error) {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	src, err := os.Executable()
	if err != nil {
		return "", err
	}
	dst := filepath.Join(home, "botfingers.exe")
	if strings.EqualFold(filepath.Clean(src), dst) {
		return dst, nil
	}
	app.Main([]string{"daemon", "stop"}) // a running daemon holds the old copy
	step("copying botfingers to %s", dst)
	if err := os.Rename(dst, dst+".old"); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	os.Remove(dst + ".old")
	return dst, copyFile(src, dst)
}

func setupUxPlay(home string) error {
	tools := filepath.Join(home, "tools")
	out := filepath.Join(home, "uxplay")
	if _, err := os.Stat(filepath.Join(out, "bin", "uxplay.exe")); err == nil {
		step("UxPlay is in %s (delete that folder to build it again)", out)
		return nil
	}
	bash := filepath.Join(tools, "msys64", "usr", "bin", "bash.exe")
	if _, err := os.Stat(bash); err != nil {
		sfx := filepath.Join(tools, "msys2.sfx.exe")
		step("downloading MSYS2 (only to build UxPlay)")
		if err := download(msysURL, sfx); err != nil {
			return err
		}
		step("unpacking MSYS2 into %s", tools)
		if err := run(exec.Command(sfx, "-y", "-o"+tools)); err != nil {
			return err
		}
		os.Remove(sfx)
	}
	if _, err := os.Stat(filepath.Join(tools, "msys64", "etc", "pacman.d", "gnupg", "trustdb.gpg")); err != nil {
		step("starting MSYS2 for the first time")
		if err := msys(bash, "pacman-key --init && pacman-key --populate msys2"); err != nil {
			return err
		}
		for i := 0; i < 2; i++ { // the first update can update pacman itself and stop
			if err := msys(bash, "pacman -Syuu --noconfirm"); err != nil {
				return err
			}
		}
	}
	step("installing UxPlay's build tools and GStreamer into MSYS2")
	if err := msys(bash, "pacman -S --needed --noconfirm "+strings.Join(msysPackages, " ")); err != nil {
		return err
	}
	step("building UxPlay %s", uxplayRev[:7])
	src := "/home/UxPlay"
	if err := msys(bash, fmt.Sprintf(`set -e
[ -d %[1]s/.git ] || git clone %[2]s %[1]s
cd %[1]s && git fetch -q origin && git checkout -q %[3]s
cmake -S . -B build -G Ninja && ninja -C build`, src, uxplayRepo, uxplayRev)); err != nil {
		return err
	}
	// Copy UxPlay, every GStreamer plugin and the DLLs they all load into uxplay/, laid out like the MSYS2 prefix
	// (bin, lib/gstreamer-1.0), so the daemon runs it without MSYS2.
	step("copying UxPlay with GStreamer to %s", out)
	if err := msys(bash, fmt.Sprintf(`set -e
out=$(cygpath -u '%[1]s')
rm -rf "$out.new" && mkdir -p "$out.new/bin" "$out.new/lib"
cp %[2]s/build/uxplay.exe /ucrt64/libexec/gstreamer-1.0/gst-plugin-scanner.exe "$out.new/bin/"
cp -r /ucrt64/lib/gstreamer-1.0 "$out.new/lib/"
ldd "$out.new"/bin/*.exe "$out.new"/lib/gstreamer-1.0/*.dll | awk '$3 ~ /^\/ucrt64\// {print $3}' | sort -u |
  xargs cp -t "$out.new/bin/"
rm -rf "$out" && mv "$out.new" "$out"`, out, src)); err != nil {
		return err
	}
	return nil
}

// setupFirewall lets the iPad reach UxPlay from the local network (Windows asks for an administrator once).
func setupFirewall(uxplay string) error {
	if exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name="+firewall).Run() == nil {
		step("firewall rule %q is there", firewall)
		return nil
	}
	step("adding firewall rule %q (Windows asks for permission)", firewall)
	add := fmt.Sprintf(`advfirewall firewall add rule name="%s" dir=in action=allow program="%s" remoteip=localsubnet enable=yes`,
		firewall, uxplay)
	ps := fmt.Sprintf("Start-Process netsh -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '%s'", add)
	if err := run(exec.Command("powershell", "-NoProfile", "-Command", ps)); err != nil {
		return fmt.Errorf("firewall rule not added (%v): the iPad cannot reach UxPlay without it", err)
	}
	if exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name="+firewall).Run() != nil {
		return errors.New("firewall rule not added (permission refused?): run botfingers setup again and allow it")
	}
	return nil
}

func setupFirmware(home string) error {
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
	arduino := func(args ...string) error { return run(cmdOf(args...)) }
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
	app.Main([]string{"daemon", "stop"}) // it holds the board's port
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
	if app.Main([]string{"pair"}) != 0 {
		return errors.New("could not pair over Bluetooth: unplug the board, plug it in again and run botfingers pair " +
			"within 3 minutes, then botfingers device send hidmode ble")
	}
	step("switching the board to Bluetooth input with its own AirPlay off (UxPlay is the screen)")
	if app.Main([]string{"device", "send", `net {"mode":"off"}`}) != 0 || app.Main([]string{"device", "send", "hidmode", "ble"}) != 0 {
		return errors.New(`could not set the board up; try again: botfingers device send net {"mode":"off"}, then botfingers device send hidmode ble`)
	}
	step("turning on the touch screen (the board restarts again)")
	time.Sleep(8 * time.Second)
	if app.Main([]string{"device", "send", "ptrmode", "touch"}) != 0 {
		return errors.New("could not turn on the touch screen; try again: botfingers device send ptrmode touch")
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

func msys(bash, script string) error {
	cmd := exec.Command(bash, "-lc", script)
	cmd.Env = append(os.Environ(), "MSYSTEM=UCRT64", "CHERE_INVOKING=1", "MSYS2_PATH_TYPE=minimal")
	return run(cmd)
}

func run(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

func step(format string, a ...any) { fmt.Printf("botfingers: "+format+"\n", a...) }

func waitFor(ok func() bool, d time.Duration) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if ok() {
			return true
		}
	}
	return false
}

func download(url, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	f, err := os.Create(dst + ".part")
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("download %s: %w", url, err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(dst+".part", dst)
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

func copyFile(src, dst string) error {
	r, err := os.Open(src)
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
