package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/ble"
	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/pointer"
)

// Problem (botfingers): an error is the agent's documentation. Each says what happened, what to do next (or what to
// ask the user for, step by step), and the facts a bug report needs.
type Problem struct {
	Code   string // stable, to search for
	What   string
	Next   string
	Detail string
}

func (p *Problem) Error() string {
	s := fmt.Sprintf("%s: %s\nNEXT: %s", p.Code, p.What, p.Next)
	if p.Detail != "" {
		s += "\nDETAILS: " + p.Detail
	}
	return s
}

func mirrorName() string {
	if n := os.Getenv("ESP32AGENT_UXPLAY_NAME"); n != "" {
		return n
	}
	return "botfingers"
}

func noHID(c *Conn) *Problem {
	n := strings.TrimPrefix(c.Name, "CLI ") // as the iPad's Bluetooth list shows it
	return &Problem{Code: "ipad_bluetooth_off",
		What: fmt.Sprintf("This computer reaches the board, but the iPad is not connected to the board's Bluetooth (%q), so no touch or key can arrive.", n),
		Next: fmt.Sprintf("Tell the user: on the iPad open Settings > Bluetooth, turn Bluetooth on and tap %q under My Devices. "+
			"If it is not there or won't connect: tap (i) next to it > Forget This Device, unplug the board and plug it in again, then within 3 minutes tap %q under Other Devices and tap Pair. "+
			"When they say it is connected, call start_session.", n, n)}
}

func noMirror(detail error) *Problem {
	uxplayMu.Lock()
	broken := uxplayFail
	uxplayMu.Unlock()
	if broken != nil {
		return &Problem{Code: "receiver_broken", What: "UxPlay, the program on this computer that receives the iPad's screen, is not running.",
			Next:   "The fault is on this computer, not on the iPad. If DETAILS says UxPlay is missing, run `botfingers setup`. Otherwise stop and give the user this whole message.",
			Detail: broken.Error()}
	}
	return &Problem{Code: "ipad_not_mirroring", What: "No picture is coming from the iPad.",
		Next: fmt.Sprintf("Tell the user: unlock the iPad, swipe down from its top right corner to open Control Center, tap Screen Mirroring (two overlapping rectangles) and choose %q. "+
			"If it is not listed, put the iPad and this computer on the same Wi-Fi network. If it says it is mirroring already, stop it and choose it again. "+
			"Then call start_session.", mirrorName()),
		Detail: detail.Error()}
}

func touchIgnored(detail string) *Problem {
	return &Problem{Code: "touch_ignored",
		What: "The iPad is connected, but swipes on the Home Screen did nothing, either way round.",
		Next: "Take a screenshot. If the iPad is locked or shows an alert, ask the user to deal with that first. " +
			"If an icon is dimmed or floats above the dock, the Home Screen itself is stuck: tell the user which icons, and that locking the iPad did not clear this before but a restart may. " +
			"Otherwise Zoom is most likely off, and iPadOS then ignores the board's touches although keys and Home work. " +
			"Tell the user: on the iPad open Settings > Accessibility > Zoom and turn on the switch at the top " +
			"(the picture need not stay magnified: a double tap with three fingers undoes that). Then call start_session.",
		Detail: detail}
}

func notTouch(detail string) *Problem {
	return &Problem{Code: "board_not_touch", What: "The board is not set up as a touch screen.",
		Next: "Run `botfingers device send ptrmode touch` on this computer (the board restarts). Then tell the user: on the iPad open Settings > Bluetooth, " +
			"tap (i) next to the board > Forget This Device, and within 3 minutes pair it again.",
		Detail: detail}
}

// problem makes any error one the agent can act on.
func problem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	msg := err.Error()
	has := func(ss ...string) bool {
		for _, s := range ss {
			if strings.Contains(msg, s) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, errUxPlay):
		return noMirror(err)
	case errors.Is(err, pointer.ErrNoTouch):
		return notTouch(msg)
	case has("bluetooth unavailable"):
		return &Problem{"computer_bluetooth_off", "This computer's Bluetooth is off or unavailable, so it can't reach the board.",
			"Tell the user to turn Bluetooth on in this computer's settings, then call start_session.", msg}
	case errors.Is(err, errSlotsTaken):
		return &Problem{"board_taken", "The board is connected to another computer or session already.",
			"Close the other botfingers or esp32agent, wait 20 seconds and call start_session.", msg}
	case errors.Is(err, ErrAppBusy):
		return &Problem{"board_busy", "The iOS app is using the board.",
			"Tell the user to close the app, then call start_session.", msg}
	case has("not paired"):
		return &Problem{"board_not_paired", "This computer is not paired with the board.",
			"Tell the user to unplug the board and plug it in again, run `botfingers pair` on this computer within 3 minutes, then call start_session.", msg}
	case has("several boards"):
		return &Problem{"several_boards", "More than one board is in range.", "Pass device with the id of the one to use.", msg}
	case has("board not found", "not found (is it", "not found (found"):
		return &Problem{"board_not_found", "The board can't be found over Bluetooth.",
			"Tell the user: check that the board has power (USB cable in, its screen lit) and is within a few metres of this computer; if it is, unplug it and plug it in again. Then call start_session.", msg}
	case errors.Is(err, ble.ErrNoLink), has("did not answer", "connect to ", "link lost", "disconnected", "connection lost"):
		return &Problem{"board_link_lost", "The Bluetooth link between this computer and the board dropped or didn't answer.",
			"The action may or may not have happened: take a screenshot before you do it again. If this comes back, tell the user to unplug the board and plug it in again, near this computer.", msg}
	}
	return &Problem{"action_failed", msg,
		"If the call was wrong, correct it. Otherwise take a screenshot to see where things stand. If the same error comes back, stop and give the user this whole message for a bug report.", ""}
}

// state is what a bug report needs, in one line.
func (s *Server) state(c *Conn, cmd string) string {
	parts := []string{"time " + time.Now().Format("2006-01-02 15:04:05"), "command " + cmd, "botfingers " + s.Version}
	if c == nil {
		parts = append(parts, "board not connected")
	} else {
		st, age := c.Status()
		parts = append(parts, fmt.Sprintf("board %s firmware %v, up %.0f s, status %.1f s old, iPad Bluetooth %v, input %v",
			c.ID, st["fw"], num(st["up"])/1000, age.Seconds(), st["hid"], st["ptr"]))
		c.mu.Lock()
		f, at := c.frame, c.updated
		c.mu.Unlock()
		if f == nil {
			parts = append(parts, "no picture yet")
		} else {
			parts = append(parts, fmt.Sprintf("picture %dx%d, %.1f s old, %s",
				f.Bounds().Dx(), f.Bounds().Dy(), time.Since(at).Seconds(), c.orientation()))
		}
	}
	return strings.Join(append(parts, "log "+filepath.Join(s.Dir, "daemon.log")), " | ")
}

func (s *Server) explainFor(err error, c *Conn, cmd string) error {
	p := *problem(err)
	if p.Detail != "" {
		p.Detail += " | "
	}
	p.Detail += s.state(c, cmd)
	return &p
}
