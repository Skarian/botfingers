// Package mirror is the screen: it runs UxPlay, an AirPlay receiver the iPad mirrors to, and watches the pictures that
// UxPlay writes to a folder.
package mirror

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Name is what the iPad lists under Screen Mirroring.
const Name = "botfingers"

// Receiver is the UxPlay of one botfingers folder (uxplay/, put there by `botfingers setup`). UxPlay outlives the
// daemon, because a new UxPlay would end the iPad's mirroring: a daemon that finds it running uses it.
type Receiver struct {
	exe, frames, log string

	mu     sync.Mutex
	failed error // why UxPlay is not running, once it stopped for good
	asked  time.Time
	linked bool
}

func New(home string) *Receiver {
	return &Receiver{exe: Program(home), frames: filepath.Join(home, "uxplay-frames"), log: filepath.Join(home, "uxplay.log")}
}

// Program is where setup puts UxPlay.
func Program(home string) string { return filepath.Join(home, "uxplay", "bin", "uxplay.exe") }

// Failed is why UxPlay can't run, nil while it does.
func (r *Receiver) Failed() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

// Run keeps UxPlay running, until it fails for good.
func (r *Receiver) Run() {
	err := r.keepRunning()
	log.Printf("uxplay: %v", err)
	r.mu.Lock()
	r.failed = err
	r.mu.Unlock()
}

// keepRunning returns only with the reason why it can't.
func (r *Receiver) keepRunning() error {
	if _, err := os.Stat(r.exe); err != nil {
		return fmt.Errorf("%s is missing: run botfingers setup", r.exe)
	}
	if err := os.MkdirAll(r.frames, 0o755); err != nil {
		return err
	}
	if pid := running(r.exe); pid != 0 {
		log.Printf("uxplay: running already (pid %d)", pid)
	}
	for quick := 0; ; time.Sleep(3 * time.Second) {
		if running(r.exe) != 0 {
			continue
		}
		old, _ := filepath.Glob(filepath.Join(r.frames, "*.jpg*")) // a frame from an earlier run is not the screen now
		for _, f := range old {
			os.Remove(f)
		}
		start := time.Now()
		if err := r.start(); err != nil {
			return fmt.Errorf("start UxPlay: %w", err)
		}
		time.Sleep(3 * time.Second)
		if running(r.exe) != 0 || time.Since(start) > time.Minute {
			quick = 0
			continue
		}
		if quick++; quick >= 5 {
			return errors.New("UxPlay keeps stopping at start; see uxplay.log in the botfingers folder")
		}
		log.Print("uxplay: it stopped at once, starting it again")
	}
}

func (r *Receiver) start() error {
	logf, err := os.Create(r.log)
	if err != nil {
		return err
	}
	defer logf.Close()
	sink := "jpegenc quality=80 ! multifilesink location=" + filepath.ToSlash(filepath.Join(r.frames, "%06d.jpg")) + " max-files=60"
	cmd := exec.Command(r.exe, "-n", Name, "-nh", "-vs", sink)
	// UxPlay is in one folder with its GStreamer: bin (the program, its DLLs, the plugin scanner) and
	// lib/gstreamer-1.0 (the plugins). Point GStreamer there, not at any other install.
	cmd.Dir = filepath.Dir(r.exe)
	root := filepath.Dir(cmd.Dir)
	cmd.Env = append(os.Environ(),
		"GST_PLUGIN_SYSTEM_PATH_1_0="+filepath.Join(root, "lib", "gstreamer-1.0"),
		"GST_PLUGIN_PATH_1_0=",
		"GST_PLUGIN_SCANNER_1_0="+filepath.Join(root, "bin", "gst-plugin-scanner.exe"),
		"GST_REGISTRY_1_0="+filepath.Join(root, "registry.bin"))
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = Detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	log.Printf("uxplay: started as %q (pid %d); its output is in uxplay.log", Name, cmd.Process.Pid)
	go cmd.Wait()
	return nil
}

// Detached starts a program without a console, so that it outlives the one that started it.
func Detached() *syscall.SysProcAttr {
	const newProcessGroup, detachedProcess = 0x200, 0x8
	return &syscall.SysProcAttr{CreationFlags: newProcessGroup | detachedProcess, HideWindow: true}
}

// Client is the device that mirrors.
type Client struct {
	Name  string `json:"name"`  // as its owner called it: "Ann's iPad"
	Model string `json:"model"` // "iPad13,1"
	ID    string `json:"id"`    // its address for this network, which iPadOS may change now and then; "": it gave none
}

var clientLine = regexp.MustCompile(`connection request from (.*) \(([^()]*)\) with deviceID = (.*)`)

// Client is the last one that UxPlay let in (it says nothing of those that it turns away because another one is
// mirroring), whether or not it still mirrors.
func (r *Receiver) Client() Client {
	b, err := os.ReadFile(r.log)
	if err != nil {
		return Client{}
	}
	return lastClient(string(b))
}

func lastClient(log string) Client {
	all := clientLine.FindAllStringSubmatch(log, -1)
	if len(all) == 0 {
		return Client{}
	}
	m := all[len(all)-1]
	c := Client{Name: m[1], Model: m[2], ID: strings.TrimSpace(m[3])}
	if strings.HasPrefix(c.ID, "(") { // "(no DeviceID)"
		c.ID = ""
	}
	return c
}

// Stop ends UxPlay, and with it the iPad's mirroring. Stop the daemon first: it would start it again.
func (r *Receiver) Stop() {
	if pid := running(r.exe); pid != 0 {
		if p, err := os.FindProcess(int(pid)); err == nil {
			p.Kill()
		}
	}
}

// Connected: whether an iPad has a connection open to UxPlay (asked at most every 2 s).
func (r *Receiver) Connected() bool {
	pid := running(r.exe)
	if pid == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.asked) > 2*time.Second {
		r.asked, r.linked = time.Now(), connectedTo(int(pid))
	}
	return r.linked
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

// hasConnection reads netstat -ano: proto, local, remote, state, pid.
func hasConnection(netstat string, pid int) bool {
	for _, line := range strings.Split(netstat, "\n") {
		if f := strings.Fields(line); len(f) == 5 && f[3] == "ESTABLISHED" && f[4] == strconv.Itoa(pid) {
			return true
		}
	}
	return false
}
