package daemon

import "os"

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
	if f := c.Frame(); f != nil && f.Bounds().Dx() > f.Bounds().Dy() {
		return landscapeTurn(), true
	}
	return 0, true
}

// touchScreen: the board is botfingers' Bluetooth touch screen, which also takes multi-finger `touch` gestures.
func (c *Conn) touchScreen() bool {
	st, _ := c.Status()
	return st["ptr"] == "touch"
}

// landscapeTurn: which way a landscape iPad lies from its portrait. ESP32AGENT_IPAD_LANDSCAPE=left turns it the
// other way (the Home button or the camera on the other side).
func landscapeTurn() int {
	if os.Getenv("ESP32AGENT_IPAD_LANDSCAPE") == "left" {
		return 3
	}
	return 1
}
