package daemon

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// botfingers: the daemon runs UxPlay itself when ESP32AGENT_UXPLAY_EXE names it (cmd/botfingers sets it), writing
// frames to ESP32AGENT_UXPLAY_DIR. The iPad shows it under Screen Mirroring as ESP32AGENT_UXPLAY_NAME (default
// botfingers). UxPlay outlives the daemon: a new UxPlay would end the iPad's mirroring, and the daemon exits when
// idle. A daemon that finds it running uses it, and starts it again when it ends.

var (
	uxplayOnce sync.Once
	uxplayMu   sync.Mutex
	uxplayFail error // why UxPlay is not running, once it stopped for good
)

// StartUxPlay keeps UxPlay running for this daemon (cmd/botfingers calls it when it starts the daemon).
func StartUxPlay() {
	exe := os.Getenv("ESP32AGENT_UXPLAY_EXE")
	if exe == "" {
		return // started by hand
	}
	uxplayOnce.Do(func() { go runUxPlay(exe, os.Getenv("ESP32AGENT_UXPLAY_DIR")) })
}

func runUxPlay(exe, dir string) {
	fail := func(err error) {
		log.Printf("uxplay: %v", err)
		uxplayMu.Lock()
		uxplayFail = err
		uxplayMu.Unlock()
	}
	if _, err := os.Stat(exe); err != nil {
		fail(fmt.Errorf("%s is missing: run botfingers setup", exe))
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(err)
		return
	}
	name := os.Getenv("ESP32AGENT_UXPLAY_NAME")
	if name == "" {
		name = "botfingers"
	}
	sink := "jpegenc quality=80 ! multifilesink location=" + filepath.ToSlash(filepath.Join(dir, "%06d.jpg")) + " max-files=60"
	if pid := uxplayRunning(exe); pid != 0 {
		log.Printf("uxplay: running already (pid %d)", pid)
	}
	for quick := 0; ; time.Sleep(3 * time.Second) {
		if uxplayRunning(exe) != 0 {
			continue
		}
		old, _ := filepath.Glob(filepath.Join(dir, "*.jpg*")) // a frame from an earlier run is not the screen now
		for _, f := range old {
			os.Remove(f)
		}
		cmd := exec.Command(exe, "-n", name, "-nh", "-vs", sink)
		cmd.Dir = filepath.Dir(exe)
		// botfingers setup puts UxPlay with its GStreamer in one folder: bin (the program, its DLLs, the plugin
		// scanner) and lib/gstreamer-1.0 (the plugins). Point GStreamer there, not at any other install.
		root := filepath.Dir(filepath.Dir(exe))
		cmd.Env = append(os.Environ(),
			"GST_PLUGIN_SYSTEM_PATH_1_0="+filepath.Join(root, "lib", "gstreamer-1.0"),
			"GST_PLUGIN_PATH_1_0=",
			"GST_PLUGIN_SCANNER_1_0="+filepath.Join(root, "bin", "gst-plugin-scanner.exe"),
			"GST_REGISTRY_1_0="+filepath.Join(root, "registry.bin"))
		logf, err := os.OpenFile(filepath.Join(filepath.Dir(dir), "uxplay.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			fail(err)
			return
		}
		cmd.Stdout, cmd.Stderr = logf, logf
		detach(cmd)
		start := time.Now()
		err = cmd.Start()
		logf.Close()
		if err != nil {
			fail(fmt.Errorf("start UxPlay: %w", err))
			return
		}
		log.Printf("uxplay: started as %q (pid %d); its output is in uxplay.log", name, cmd.Process.Pid)
		go cmd.Wait()
		time.Sleep(3 * time.Second)
		if uxplayRunning(exe) != 0 || time.Since(start) > time.Minute {
			quick = 0
			continue
		}
		if quick++; quick >= 5 {
			fail(errors.New("UxPlay keeps stopping at start; see uxplay.log in the botfingers folder"))
			return
		}
		log.Print("uxplay: it stopped at once, starting it again")
	}
}

// StopUxPlay ends UxPlay, and with it the iPad's mirroring. Stop the daemon first: it would start it again.
func StopUxPlay() {
	if pid := uxplayRunning(os.Getenv("ESP32AGENT_UXPLAY_EXE")); pid != 0 {
		if p, err := os.FindProcess(int(pid)); err == nil {
			p.Kill()
		}
	}
}

var uxplayLink struct {
	sync.Mutex
	at time.Time
	up bool
}

// uxplayConnected: whether an iPad has a connection open to UxPlay (netstat, asked at most every 2 s).
func uxplayConnected() bool {
	pid := uxplayRunning(os.Getenv("ESP32AGENT_UXPLAY_EXE"))
	if pid == 0 {
		return false
	}
	uxplayLink.Lock()
	defer uxplayLink.Unlock()
	if time.Since(uxplayLink.at) > 2*time.Second {
		uxplayLink.at, uxplayLink.up = time.Now(), connectedTo(int(pid))
	}
	return uxplayLink.up
}

// connectedTo: whether a process has a connection open. Not netstat's "-p TCP": that leaves out IPv6, which the iPad
// may use.
func connectedTo(pid int) bool {
	out, err := exec.Command("netstat", "-ano").Output()
	if err != nil {
		log.Printf("uxplay: netstat: %v", err)
	}
	return hasConnection(string(out), pid)
}

// hasConnection reads Windows' netstat -ano: proto, local, remote, state, pid.
func hasConnection(netstat string, pid int) bool {
	for _, line := range strings.Split(netstat, "\n") {
		if f := strings.Fields(line); len(f) == 5 && f[3] == "ESTABLISHED" && f[4] == strconv.Itoa(pid) {
			return true
		}
	}
	return false
}

// uxplayErr is the error for no screen: UxPlay could not run, or no iPad is mirroring to it.
func uxplayErr() error {
	uxplayMu.Lock()
	defer uxplayMu.Unlock()
	if uxplayFail != nil {
		return errors.Join(errUxPlay, uxplayFail)
	}
	return errUxPlay
}
