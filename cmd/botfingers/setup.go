package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Skarian/botfingers/internal/daemon"
	"github.com/Skarian/botfingers/internal/mirror"
)

// Everything setup fetches and builds goes in the botfingers folder: tools/ (MSYS2 for the UxPlay build, arduino-cli
// for the firmware; both can be deleted after setup) and uxplay/ (UxPlay with its GStreamer, what the daemon runs).
// Nothing is installed system-wide except one firewall rule, so the iPad can reach UxPlay.

const (
	msysURL    = "https://repo.msys2.org/distrib/msys2-x86_64-latest.sfx.exe"
	uxplayRepo = "https://github.com/FDH2/UxPlay"
	uxplayRev  = "026f9ba0a59d41002958e32f594c50d4be12c687" // UxPlay 1.74 (master, not tagged yet)
	firewall   = "botfingers UxPlay"
)

var msysPackages = []string{"git", "mingw-w64-ucrt-x86_64-gcc", "mingw-w64-ucrt-x86_64-cmake", "mingw-w64-ucrt-x86_64-ninja",
	"mingw-w64-ucrt-x86_64-pkgconf", "mingw-w64-ucrt-x86_64-libplist", "mingw-w64-ucrt-x86_64-openssl",
	"mingw-w64-ucrt-x86_64-gstreamer", "mingw-w64-ucrt-x86_64-gst-plugins-base", "mingw-w64-ucrt-x86_64-gst-plugins-good",
	"mingw-w64-ucrt-x86_64-gst-plugins-bad", "mingw-w64-ucrt-x86_64-gst-libav"}

func setup(home string, client *daemon.Client) error {
	exe, err := installSelf(home, client)
	if err != nil {
		return err
	}
	if err := setupUxPlay(home); err != nil {
		return err
	}
	if err := setupFirewall(mirror.Program(home)); err != nil {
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
Then each time:
  4. Run any botfingers command (it starts UxPlay), then on the iPad open Control Center, tap Screen Mirroring, tap botfingers.`)
	return nil
}

// installSelf copies this program to the botfingers folder, where the MCP server runs it from.
func installSelf(home string, client *daemon.Client) (string, error) {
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
	client.StopRunning() // a running daemon holds the old copy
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
	if _, err := os.Stat(mirror.Program(home)); err == nil {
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
		if err := runCmd(exec.Command(sfx, "-y", "-o"+tools)); err != nil {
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
	if err := runCmd(exec.Command("powershell", "-NoProfile", "-Command", ps)); err != nil {
		return fmt.Errorf("firewall rule not added (%v): the iPad cannot reach UxPlay without it", err)
	}
	if exec.Command("netsh", "advfirewall", "firewall", "show", "rule", "name="+firewall).Run() != nil {
		return errors.New("firewall rule not added (permission refused?): run botfingers setup again and allow it")
	}
	return nil
}

func msys(bash, script string) error {
	cmd := exec.Command(bash, "-lc", script)
	cmd.Env = append(os.Environ(), "MSYSTEM=UCRT64", "CHERE_INVOKING=1", "MSYS2_PATH_TYPE=minimal")
	return runCmd(cmd)
}

func runCmd(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

func step(format string, a ...any) { fmt.Printf("botfingers: "+format+"\n", a...) }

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
