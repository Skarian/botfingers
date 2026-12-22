package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// botfingers: an iPad (ESP32AGENT_IPAD) with the board on an absolute input takes the absolute path the CLI has for
// Android's pen: `abs X Y` in 0-32767, then click, press or release there. No homing, calibration or aiming.
//   - the absolute mouse (`ptrmode abs`, "abs":1): X and Y across the screen as it looks, like the iOS app's
//     `absolute` (ios/IPhoneAgent/Agent/Pointer.swift);
//   - the touch screen (`ptrmode touch`, "ptr":"touch"): iPadOS keeps a touch screen's axes on the portrait
//     display, so a landscape screen is turned back first, as Android's pen is (pointer/abs.go, natural).
func (c *Conn) ipadAbsolute() (int, bool) {
	if os.Getenv("ESP32AGENT_IPAD") == "" {
		return 0, false
	}
	st, _ := c.Status()
	if num(st["abs"]) != 1 {
		return 0, false
	}
	if !c.touchScreen() {
		return 0, true
	}
	return turnFor(landscape(c.Frame())), true
}

// touchScreen: the board is botfingers' Bluetooth touch screen, which also takes multi-finger `touch` gestures.
func (c *Conn) touchScreen() bool {
	st, age := c.Status()
	for i := 0; i < 15 && age < 0; i++ { // just connected: the board's status comes in a moment
		time.Sleep(200 * time.Millisecond)
		st, age = c.Status()
	}
	return st["ptr"] == "touch"
}

// landscapeTurn: which way a landscape iPad lies from its portrait: ESP32AGENT_IPAD_LANDSCAPE=left or right, else
// what `orient` found (the camera or the Home button on the other side), else 1.
func landscapeTurn() int {
	switch os.Getenv("ESP32AGENT_IPAD_LANDSCAPE") {
	case "left":
		return 3
	case "right":
		return 1
	}
	if t := landscapeFound.Load(); t != 0 {
		return int(t)
	}
	return 1
}

// landscapeFound: the turn `orient` found (0: none), kept in the data folder's ipad-landscape across restarts.
var landscapeFound atomic.Int32

// portraitFound: 0, or 2 for an upright iPad that is upside down; kept in ipad-portrait.
var portraitFound atomic.Int32

func loadLandscape(dir string) {
	if b, err := os.ReadFile(filepath.Join(dir, "ipad-landscape")); err == nil {
		if t, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && (t == 1 || t == 3) {
			landscapeFound.Store(int32(t))
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "ipad-portrait")); err == nil && strings.TrimSpace(string(b)) == "2" {
		portraitFound.Store(2)
	}
}

// saveTurn keeps any of the four (session.go, orientations).
func saveTurn(dir string, t int) error {
	if t%2 == 1 {
		return saveLandscape(dir, t)
	}
	portraitFound.Store(int32(t))
	return os.WriteFile(filepath.Join(dir, "ipad-portrait"), []byte(strconv.Itoa(t)+"\n"), 0o644)
}

func saveLandscape(dir string, t int) error {
	landscapeFound.Store(int32(t))
	return os.WriteFile(filepath.Join(dir, "ipad-landscape"), []byte(strconv.Itoa(t)+"\n"), 0o644)
}
