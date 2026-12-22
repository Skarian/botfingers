package mirror

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Android is the Model of every Android device: Miracast doesn't say more.
const Android = "Android"

// MiracastSource is the program that receives the screen of an Android device (miracast.cs says why it is one of its
// own). `botfingers setup android` compiles it and has Windows start it when the user logs in.
//
//go:embed miracast.cs
var MiracastSource string

// Miracast is what that program writes to its folder.
type Miracast struct{ dir string }

func NewMiracast(home string) *Miracast { return &Miracast{dir: MiracastDir(home)} }

func MiracastDir(home string) string { return filepath.Join(home, "miracast") }

// state is the line the program writes every second (miracast.cs, State); nil if it isn't running.
func (m *Miracast) state() []string {
	name := filepath.Join(m.dir, "state")
	for range 5 {
		st, err := os.Stat(name)
		if err != nil || time.Since(st.ModTime()) > 15*time.Second { // it tries again every 10 s when it is "broken"
			return nil
		}
		if b, err := readShared(name); err == nil && strings.HasSuffix(string(b), "\n") {
			return strings.Split(strings.TrimSpace(string(b)), "\t")
		}
		time.Sleep(5 * time.Millisecond) // it is being written
	}
	return nil
}

// Client is the device that mirrors now.
func (m *Miracast) Client() Client {
	if s := m.state(); len(s) == 3 && s[0] == "on" {
		return Client{Name: s[1], Model: Android, ID: s[2]}
	}
	return Client{}
}

func (m *Miracast) Connected() bool { return m.Client() != Client{} }

// PIN is what a device that is new to this computer must be given now, or "".
func (m *Miracast) PIN() string {
	if s := m.state(); len(s) == 3 && s[0] == "pin" {
		return s[1]
	}
	return ""
}

// Failed is why no device can mirror, nil if one can.
func (m *Miracast) Failed() error {
	switch s := m.state(); {
	case s == nil:
		return errors.New("miracast.exe is not running")
	case s[0] == "broken":
		return errors.New(strings.Join(s[1:], " "))
	}
	return nil
}

// Watch hands on every new frame, for ever.
func (m *Miracast) Watch(show func(Frame)) {
	watch(filepath.Join(m.dir, "frames"), func(f Frame) { f.Android = true; show(f) })
}
