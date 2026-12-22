package daemon

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/mirror"
)

// Problem: an error is the agent's documentation. Each says what happened, what to do next (or what to ask the user
// for, step by step), and the facts a bug report needs.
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

func noHID(c *Conn) *Problem {
	if c.isAndroid() {
		return &Problem{Code: "android_bluetooth_off",
			What: fmt.Sprintf("This computer reaches the board, but the Android device is not connected to the board's Bluetooth (%q), so no touch or key can arrive.", c.Name),
			Next: fmt.Sprintf("Tell the user: on it open Settings > Connections > Bluetooth (or Connected devices), turn Bluetooth on and tap %q. When they say it is connected, call connect.", c.Name)}
	}
	return &Problem{Code: "ipad_bluetooth_off",
		What: fmt.Sprintf("This computer reaches the board, but the iPad is not connected to the board's Bluetooth (%q), so no touch or key can arrive.", c.Name),
		Next: fmt.Sprintf("Tell the user: on the iPad open Settings > Bluetooth, turn Bluetooth on and tap %q under My Devices. "+
			"If it is not there or won't connect: tap (i) next to it > Forget This Device, then tap %q under Other Devices and tap Pair. "+
			"When they say it is connected, call connect.", c.Name, c.Name)}
}

// castSteps is how an Android device mirrors.
const castSteps = "swipe down from the top with two fingers to open the Quick Settings, tap Smart View (on a Samsung; others call it Cast or Screen cast), choose \"" + mirror.Name + "\" and tap Start now."

func (c *Conn) noScreen() *Problem {
	if !c.isAndroid() {
		return noScreen(c.airplay)
	}
	if c.cast == nil || c.cast.Failed() != nil {
		p := &Problem{Code: "receiver_broken", What: "The program on this computer that receives an Android screen can't do so now.",
			Next: "The fault is on this computer, not on the device. It works only while the user is logged in to Windows, and needs Wi-Fi turned on there (a network cable alone won't do). " +
				"If that is so, run `botfingers setup android`, then call connect. If the same comes back, stop and give the user this whole message."}
		if c.cast != nil {
			p.Detail = c.cast.Failed().Error()
		}
		return p
	}
	if pin := c.cast.PIN(); pin != "" {
		return &Problem{Code: "pin_needed", What: "The device asks for a PIN before it mirrors, as it is new to this computer.",
			Next: fmt.Sprintf("Tell the user: type the PIN %s on the device. Then call connect.", pin)}
	}
	return &Problem{Code: "android_not_mirroring", What: "No picture is coming from the Android device.",
		Next: "Tell the user: unlock it, " + castSteps + " It may ask for a PIN the first time: call connect while it does, to get it. Then call connect."}
}

func androidTouchIgnored(detail string) *Problem {
	return &Problem{Code: "touch_ignored", What: "The device is connected, but a swipe up on its Home Screen, which should open the list of apps, changed nothing.",
		Next: "Take a screenshot. If it is locked or shows a question, ask the user to deal with that. If the Home Screen has no list of apps to swipe up to, " +
			"call connect with an orientation (any): touch is then not tested. Otherwise ask the user to turn its Bluetooth off and on.",
		Detail: detail}
}

func noScreen(m *mirror.Receiver) *Problem {
	if m != nil && m.Failed() != nil {
		return &Problem{Code: "receiver_broken", What: "UxPlay, the program on this computer that receives the iPad's screen, is not running.",
			Next:   "The fault is on this computer, not on the iPad. If DETAILS says UxPlay is missing, run `botfingers setup`. Otherwise stop and give the user this whole message.",
			Detail: m.Failed().Error()}
	}
	return &Problem{Code: "ipad_not_mirroring", What: "No picture is coming from the iPad.",
		Next: fmt.Sprintf("Tell the user: unlock the iPad, swipe down from its top right corner to open Control Center, tap Screen Mirroring (two overlapping rectangles) and choose %q. "+
			"If it is not listed, put the iPad and this computer on the same Wi-Fi network. If it says it is mirroring already, stop it and choose it again. "+
			"Then call connect.", mirror.Name)}
}

func touchIgnored(detail string) *Problem {
	return &Problem{Code: "touch_ignored",
		What: "The iPad is connected, but swipes on the Home Screen did nothing, either way round.",
		Next: "Take a screenshot. If the iPad is locked or shows an alert, ask the user to deal with that first. " +
			"If an icon is dimmed or floats above the dock, the Home Screen itself is stuck: tell the user which icons, and that locking the iPad did not clear this before but a restart may. " +
			"Otherwise Zoom is most likely off, and iPadOS then ignores the board's touches although keys and Home work. " +
			"Tell the user: on the iPad open Settings > Accessibility > Zoom and turn on the switch at the top " +
			"(the picture need not stay magnified: a double tap with three fingers undoes that). Then call connect.",
		Detail: detail}
}

// problem makes any error one the agent can act on.
func problem(err error) *Problem {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	is := func(targets ...error) bool {
		for _, t := range targets {
			if errors.Is(err, t) {
				return true
			}
		}
		return false
	}
	msg := err.Error()
	switch {
	case is(board.ErrBluetooth):
		return &Problem{"computer_bluetooth_off", "This computer's Bluetooth is off or unavailable, so it can't reach the board.",
			"Tell the user to turn Bluetooth on in this computer's settings, then call connect.", msg}
	case is(errNotFound):
		return &Problem{"board_not_found", "The board can't be found over Bluetooth.",
			"Tell the user: check that the board has power (USB cable in, its light on) and is within a few metres of this computer; if it is, unplug it and plug it in again. Then call connect.", msg}
	case is(errTaken):
		return &Problem{"board_taken", "The board is connected to another computer or session already.",
			"Close the other botfingers, wait 20 seconds and call connect.", msg}
	case is(errNotPaired, board.ErrNoKey):
		return &Problem{"board_not_paired", "This computer is not paired with the board.",
			"Tell the user to unplug the board and plug it in again, run `botfingers pair` on this computer within 3 minutes, then call connect.", msg}
	case is(errSeveral):
		return &Problem{"several_boards", "More than one board is in range.", "Tell the user to unplug all but the one to use, or to set BOTFINGERS_DEVICE to its id.", msg}
	case is(errNoAnswer, board.ErrConnect, board.ErrSession):
		return &Problem{"board_link_lost", "The Bluetooth link between this computer and the board dropped or didn't answer.",
			"The action may or may not have happened: take a screenshot before you do it again. If this comes back, tell the user to unplug the board and plug it in again, near this computer.", msg}
	}
	return &Problem{"action_failed", msg,
		"If the call was wrong, correct it. Otherwise take a screenshot to see where things stand. If the same error comes back, stop and give the user this whole message for a bug report.", ""}
}

// explain is problem with what a bug report needs, in one line.
func (s *Server) explain(err error, c *Conn, cmd string) error {
	p := *problem(err)
	if p.Detail != "" {
		p.Detail += " | "
	}
	parts := []string{"time " + time.Now().Format("2006-01-02 15:04:05"), "command " + cmd, "botfingers " + s.Version}
	if c == nil {
		parts = append(parts, "board not connected")
	} else {
		st, age := c.Status()
		up, _ := st["up"].(float64)
		parts = append(parts, fmt.Sprintf("board %s firmware %v, up %.0f s, status %.1f s old, its device's Bluetooth %v",
			c.ID, st["fw"], up/1000, age.Seconds(), st["hid"]))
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
	p.Detail += strings.Join(append(parts, "log "+filepath.Join(s.Dir, "daemon.log")), " | ")
	return &p
}
