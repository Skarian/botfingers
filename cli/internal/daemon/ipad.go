package daemon

import "os"

// botfingers: an iPad (ESP32AGENT_IPAD) with the board on its absolute mouse (`ptrmode abs`, "abs":1 in its status)
// takes the absolute path the CLI has for Android's pen: `abs X Y` in 0-32767 across the screen as it looks, then
// click, press or release there. No homing, calibration or aiming. The iOS app does the same on an iPad
// (ios/IPhoneAgent/Agent/Pointer.swift, `absolute`), without rotating the point.
func (c *Conn) ipadAbsolute() bool {
	if os.Getenv("ESP32AGENT_IPAD") == "" {
		return false
	}
	st, _ := c.Status()
	return num(st["abs"]) == 1
}
