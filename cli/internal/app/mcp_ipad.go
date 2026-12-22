package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/daemon"
)

// botfingers' MCP tools (cmd/botfingers): an iPad with a touch screen, a session, and a picture with every action.
// The daemon side is daemon/session.go, clips.go and problem.go.

const ipadInstructions = "Drives a real iPad. Call start_session first: it checks the connections, finds which way round the iPad is and returns the screen. " +
	"Then loop: look at the last picture, act, look at the picture that comes back. It is taken once the screen is at rest, so go straight on from it: no waiting, no screenshot in between. When you can foresee two steps or more, do them in one run_script. " +
	"Coordinates are always pixels of the last full picture, x from its left and y from its top. " +
	"Every action has a number (#12); get_recording shows how it played out. " +
	"An error says what happened, then NEXT: what you or the user must do, then DETAILS for a bug report. Follow NEXT; don't just repeat the call."

var (
	fingersProp = map[string]any{"type": "integer", "description": "2 (default), 4 or 5"}

	ipadTools = []tool{
		{"start_session", "Call this first, and again whenever an error or hint says so. Checks the board, the iPad's Bluetooth, mirroring and touch, and says exactly what the user must fix if one fails. It finds the orientation itself by going to the Home Screen and swiping Search open and closed. To stay in the app that is open, pass the orientation if you are sure of it (touch is then not tested). Returns the screen.", schema(nil,
			map[string]any{"orientation": orientationProp("default auto: test it", "auto")})},
		{"set_orientation", "Say which way round the iPad is, without leaving the app. Needed only when an error says the screen turned, or touches land on the opposite side. The picture shows portrait or landscape; plain or reversed only shows in where touches land: if one is wrong, use the other. Not sure: call start_session.", schema([]string{"orientation"},
			map[string]any{"orientation": orientationProp("")})},
		{"screenshot", "The screen now, if it changed since your last picture. Every action returns a picture already, taken once the screen was at rest; use this only when something was still loading in it.", schema(nil, map[string]any{})},
		{"zoom", "Part of your last full picture in full detail, to read small text (not the screen now: take a screenshot for that). Its pixels are not coordinates: keep using those of the full picture.", schema([]string{"x1", "y1", "x2", "y2"},
			map[string]any{"x1": numProp, "y1": numProp, "x2": numProp, "y2": numProp})},
		{"tap", "Tap at x, y.", schema([]string{"x", "y"}, map[string]any{"x": numProp, "y": numProp,
			"count": map[string]any{"type": "integer", "description": "2 is a double tap (default 1)"}})},
		{"longpress", "Press and hold at x, y.", schema([]string{"x", "y"}, map[string]any{"x": numProp, "y": numProp,
			"duration_ms": map[string]any{"type": "integer", "description": "default 1000"}})},
		{"swipe", "Swipe from x1, y1 to x2, y2 to scroll: the content moves with the finger and stops where it stops. Start away from the screen edges. iPadOS swallows about the first 16 px of any stroke. flick lets go while moving, so the content flies on, a different distance each time: for big jumps and system gestures.", schema([]string{"x1", "y1", "x2", "y2"},
			map[string]any{"x1": numProp, "y1": numProp, "x2": numProp, "y2": numProp,
				"flick":   map[string]any{"type": "boolean", "description": "let go while still moving (default false)"},
				"fingers": map[string]any{"type": "integer", "description": "default 1; 2 pans or tilts a map, 4 or 5 switch apps; not 3"}})},
		{"scroll_capture", "Read a long screen: swipes about half a screen at a time and returns every picture, until the end or max_swipes. Better than single swipes for reading.", schema(nil,
			map[string]any{"direction": map[string]any{"type": "string", "enum": []string{"down", "up"}, "description": "down: toward the end (default)"},
				"max_swipes": map[string]any{"type": "integer", "description": "default 5, at most 20"}})},
		{"drag", "One finger down at the first point, along the path without a break, then up: sliders, scrubbing, drawing (many apps scroll instead unless their setting Draw with Finger is on). iPadOS may swallow about the first 16 px of movement, so check where a slider landed and correct it. With hold_ms about 800 it picks a thing up first (icons, list rows, text, files).", schema([]string{"path"},
			map[string]any{"path": map[string]any{"type": "array", "items": numProp, "description": "x1, y1, x2, y2, ...: two points or more, or only the next points while a finger is held down"},
				"hold_ms":     map[string]any{"type": "integer", "description": "hold still this long before moving (default 0)"},
				"duration_ms": map[string]any{"type": "integer", "description": "how long the move takes (default by its length)"},
				"keep_down":   map[string]any{"type": "boolean", "description": "leave the finger down at the end, to see where the thing would land. Then drag again or lift. It lets go by itself after 55 s; any other action lifts it first"}})},
		{"lift", "Let go of what a drag with keep_down holds.", schema(nil, map[string]any{})},
		{"pinch", "Pinch round x, y: scale above 1 zooms in, below 1 out.", schema([]string{"x", "y", "scale"},
			map[string]any{"x": numProp, "y": numProp, "scale": numProp, "fingers": fingersProp,
				"duration_ms": map[string]any{"type": "integer", "description": "default 400"}})},
		{"rotate", "Turn two fingers round x, y, clockwise by degrees (negative: the other way).", schema([]string{"x", "y", "degrees"},
			map[string]any{"x": numProp, "y": numProp, "degrees": numProp, "fingers": fingersProp,
				"duration_ms": map[string]any{"type": "integer", "description": "default 600"}})},
		{"type_text", "Type into the focused field (tap it first). ASCII only. Check the text on the picture: a web page can lose letters while it loads suggestions.",
			schema([]string{"text"}, map[string]any{"text": map[string]any{"type": "string"}})},
		{"press_key", "Press a key or combination: enter, esc, tab, backspace, space, up, down, left, right, cmd+a, shift+tab ...",
			schema([]string{"key"}, map[string]any{"key": map[string]any{"type": "string"}})},
		{"press_home", "Go to the Home Screen. If the app was opened from the App Library it goes back there; press again for the Home Screen.", schema(nil, map[string]any{})},
		{"run_script", "Do several steps in one call: much faster than one tool call for each. Use it whenever you can foresee the next steps from the last picture: tap a field, type, press Enter; fill in a form; work a list. " +
			"The script is plain JavaScript with these functions, which wait by themselves until the screen is at rest (no await): " +
			"tap(x, y, {count}), longpress(x, y, {duration_ms}), swipe(x1, y1, x2, y2, {flick, fingers}), drag([x1, y1, x2, y2, ...], {hold_ms, duration_ms}), type(text), key(name), home(), changed() (did the last step change the screen), picture() (adds a picture from the middle of the script), wait(ms) (seldom needed: only for something slow, such as a page loading). " +
			"The options in braces are as in the tools of those names; each also takes wait_ms: go on after just that long, without looking whether the step did anything. " +
			"Coordinates are pixels of your last full picture, so only tap what you know the place of. A script can't see: end it where you need to look. It stops by itself when a tap or longpress changes nothing. " +
			"Returns a picture of the screen at the end by itself. Not for waiting or looking alone. Example, filling in a form: tap(300, 210); type('Ann'); tap(300, 260); type('Leeds'); tap(120, 340); tap(520, 600);",
			schema(nil, map[string]any{"script": map[string]any{"type": "string", "description": "the JavaScript"},
				"file": map[string]any{"type": "string", "description": "instead of script: the full path of a saved script (.js), such as a project's playbook"},
				"args": map[string]any{"type": "object", "description": "what the script sees as args"}})},
		{"get_recording", "How an action played out: the screen is recorded from 0.5 s before each to 1 s after its picture.", schema(nil,
			map[string]any{"action": map[string]any{"type": "integer", "description": "the action's number (default the last)"},
				"as":    map[string]any{"type": "string", "enum": []string{"sheet", "frame", "video"}, "description": "sheet: six frames in one picture (default); frame: the screen at at_ms, larger; video: makes an MP4 and returns its path"},
				"at_ms": map[string]any{"type": "integer", "description": "with frame: ms after the action began"},
				"files": map[string]any{"type": "boolean", "description": "also list the kept frames' files (default false)"}})},
		{"device_info", "The state of the board, the iPad's Bluetooth (hid), mirroring and orientation, for finding a fault.", schema(nil, map[string]any{})},
	}
)

func orientationProp(note string, more ...string) map[string]any {
	p := map[string]any{"type": "string", "enum": append(more, "portrait", "landscape", "portrait_reversed", "landscape_reversed")}
	if note != "" {
		p["description"] = note
	}
	return p
}

// notNumber finds an argument that the schema wants as a number and that is none, and turns "440" into 440.
func notNumber(props, args map[string]any) (string, any) {
	number := func(v any) (float64, bool) {
		if t, ok := v.(string); ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
			return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
		}
		n, ok := v.(float64)
		return n, ok
	}
	for k, v := range args {
		p, _ := props[k].(map[string]any)
		switch p["type"] {
		case "number", "integer":
			n, ok := number(v)
			if !ok {
				return k, v
			}
			args[k] = n
		case "array":
			list, ok := v.([]any)
			if !ok {
				return k, v
			}
			for i := range list {
				n, ok := number(list[i])
				if !ok {
					return k, list[i]
				}
				list[i] = n
			}
		}
	}
	return "", nil
}

// scriptOf gives the script itself, or the one saved in a file.
func scriptOf(code, file string) (string, error) {
	const what = "bad_request: run_script needs script (the JavaScript) or file (the full path of a .js file), not both. Nothing was sent.\nNEXT: Call it again with one of them."
	switch {
	case (code == "") == (file == ""):
		return "", errors.New(what)
	case file == "":
		return code, nil
	case !filepath.IsAbs(file) || !strings.EqualFold(filepath.Ext(file), ".js"):
		return "", errors.New(what)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("bad_request: that file can't be read. Nothing was sent.\nNEXT: Check the path.\nDETAILS: %w", err)
	}
	return string(b), nil
}

func (a *App) callIPad(name string, args map[string]any) map[string]any {
	f := func(k string) float64 { v, _ := args[k].(float64); return v }
	s := func(k string) string { v, _ := args[k].(string); return v }
	req := daemon.Request{Device: s("device"), Shot: true}
	if req.Device == "" {
		req.Device = os.Getenv("ESP32AGENT_DEVICE")
	}
	pts := func(keys ...string) {
		for _, k := range keys {
			req.Pts = append(req.Pts, f(k))
		}
	}
	var need []string
	var props map[string]any
	for _, t := range ipadTools {
		if t.Name == name {
			need, _ = t.InputSchema["required"].([]string)
			props, _ = t.InputSchema["properties"].(map[string]any)
		}
	}
	for _, k := range need { // a missing x would be a tap at the edge
		if _, given := args[k]; !given {
			return textResult(fmt.Sprintf("bad_request: %s needs %s. Nothing was sent.\nNEXT: Call it again with %s.", name, k, strings.Join(need, ", ")), true)
		}
	}
	if k, v := notNumber(props, args); k != "" { // a word would count as 0: a tap in the corner
		return textResult(fmt.Sprintf("bad_request: %s must be a number, not %v. Nothing was sent.\nNEXT: Call %s again with a number, in pixels of the last full picture if it is a place.", k, v, name), true)
	}
	req.Ms, req.Count, req.Fingers = int(f("duration_ms")), int(f("count")), int(f("fingers"))
	switch name {
	case "start_session":
		req.Cmd, req.Text = "start", s("orientation")
	case "set_orientation":
		req.Cmd, req.Text = "orientation", s("orientation")
	case "screenshot", "lift":
		req.Cmd = name
	case "tap", "longpress":
		req.Cmd = name
		pts("x", "y")
	case "zoom":
		req.Cmd = name
		pts("x1", "y1", "x2", "y2")
	case "swipe":
		req.Cmd, req.Flick = name, args["flick"] == true
		pts("x1", "y1", "x2", "y2")
	case "pinch", "rotate":
		req.Cmd, req.Scale, req.Deg = name, f("scale"), f("degrees")
		pts("x", "y")
	case "drag":
		path, _ := args["path"].([]any)
		for _, v := range path {
			n, _ := v.(float64)
			req.Pts = append(req.Pts, n)
		}
		req.Cmd, req.Hold, req.Keep = name, int(f("hold_ms")), args["keep_down"] == true
	case "scroll_capture":
		req.Cmd, req.Text, req.Count, req.MaxSize = "scrollcapture", s("direction"), int(f("max_swipes")), 1024
	case "type_text":
		req.Cmd, req.Text = "text", s("text")
	case "press_key":
		req.Cmd, req.Text = "keys", s("key")
	case "press_home":
		req.Cmd, req.Text = "button", "HOME"
	case "get_recording":
		req.Cmd, req.Count, req.Text, req.Ms = "recording", int(f("action")), s("as"), int(f("at_ms"))
	case "run_script":
		code, err := scriptOf(s("script"), s("file"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		req.Cmd, req.Text = "script", code
		req.Args, _ = args["args"].(map[string]any)
	case "device_info":
		req.Cmd = "info"
	default:
		return textResult("unknown tool "+name, true)
	}
	if of := a.pic.Load(); of != nil {
		req.Of = *of
	}
	line, err := a.Client.Call(req)
	if err != nil {
		return textResult("daemon_failed: botfingers' background process on this computer can't be reached.\n"+
			"NEXT: Run `botfingers daemon stop` and try again once. If it comes back, stop and give the user this message.\nDETAILS: "+err.Error()+
			" | log "+a.Dir+"/daemon.log", true)
	}
	var r struct {
		daemon.Response
		Raw json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return textResult("daemon_failed: an answer that can't be read.\nNEXT: Take a screenshot before trying again.\nDETAILS: "+err.Error(), true)
	}
	if r.Status != "ok" {
		return textResult(r.Error, true)
	}
	if name == "device_info" {
		return textResult(string(r.Raw), false)
	}
	return a.ipadResult(name, r.Raw, args["files"] == true)
}

// ipadResult: pictures first, then one text that says what they are.
func (a *App) ipadResult(name string, raw json.RawMessage, files bool) map[string]any {
	var d struct {
		Message, Picture, Strip, Hint, Note, Orientation, Video string
		PictureError                                            string `json:"picture_error"`
		Action                                                  json.RawMessage
		Changed                                                 *bool
		Held, Moving                                            bool
		Images                                                  []string
		Width, Height                                           int
		Steps, Line                                             int
		Ms                                                      int64
		Actions                                                 []int
		Stopped, Value                                          string
		Same                                                    bool
		Frames                                                  json.RawMessage // a scroll capture's are only paths
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return textResult("daemon_failed: an answer that can't be read.\nNEXT: Take a screenshot before trying again.\nDETAILS: "+err.Error(), true)
	}
	var content []map[string]any
	show := func(data string) {
		if data != "" {
			content = append(content, map[string]any{"type": "image", "data": data, "mimeType": "image/jpeg"})
		}
	}
	var say []string
	add := func(format string, v ...any) { say = append(say, fmt.Sprintf(format, v...)) }
	switch name {
	case "zoom":
		show(d.Picture)
		add("Part of your last full picture; keep using that picture's coordinates.")
	case "get_recording":
		show(d.Picture)
		add("action %s", d.Action)
		if d.Video != "" {
			add("video: %s", d.Video)
		}
		var fs []struct {
			Path string
			At   int64 `json:"at_ms"`
		}
		json.Unmarshal(d.Frames, &fs)
		var list []string
		step := (len(fs) + 39) / 40 // no more than 40 named
		for i := 0; i < len(fs); i += step {
			list = append(list, fmt.Sprintf("%d %s", fs[i].At, filepath.Base(fs[i].Path)))
		}
		if len(fs) > 0 {
			add("%d frames from %+d to %+d ms after the action began; picture_ms is when the picture in its reply was taken", len(fs), fs[0].At, fs[len(fs)-1].At)
			if files {
				add("in %s, ms and file: %s", filepath.Dir(fs[0].Path), strings.Join(list, ", "))
			}
		}
	default:
		for _, im := range d.Images {
			show(im)
		}
		show(d.Strip)
		if len(d.Images) == 0 || name == "run_script" { // a scroll capture's last picture is the screen now
			show(d.Picture)
		}
		if name == "run_script" {
			line := fmt.Sprintf("script: %d steps in %.1f s", d.Steps, float64(d.Ms)/1000)
			if len(d.Actions) == 2 {
				line += fmt.Sprintf(" (#%d to #%d)", d.Actions[0], d.Actions[1])
			}
			add("%s", line)
			if d.Stopped != "" {
				add("THE SCRIPT STOPPED at line %d; the steps after it were not done. %s", d.Line, d.Stopped)
			}
			if d.Value != "" {
				add("returned: %s", d.Value)
			}
			if len(d.Images) > 0 {
				add("First the pictures the script took, in order; the last picture is the screen now.")
			}
		}
		if len(d.Action) > 0 {
			line := fmt.Sprintf("#%s %s", d.Action, name)
			if d.Message != "" && (name == "start_session" || name == "scroll_capture" || d.Held) {
				line += ": " + d.Message
			}
			if d.Changed != nil && !*d.Changed {
				line += "; no visible change"
			}
			add("%s", line)
		}
		if d.Same {
			add("Nothing has changed since your last picture, so it is not sent again: go on from that one. (If you no longer have it, ask once more.)")
		}
		if d.Moving {
			add("STILL CHANGING when this picture was taken (loading, or a video or animation). Unless that is expected, take a screenshot before you act on it.")
		}
		if d.Note != "" {
			add("%s", d.Note)
		}
		if d.Hint != "" {
			add("%s", d.Hint)
		}
		if d.Strip != "" {
			add("First picture: three moments of the gesture (no coordinates). Last picture: the screen now.")
		}
		if d.Picture != "" {
			a.pic.Store(&[]int{d.Width, d.Height})
			add("screen %dx%d, %s", d.Width, d.Height, d.Orientation)
		}
		if d.PictureError != "" {
			add("The action was sent, but there is no picture after it.\n%s", d.PictureError)
		}
	}
	return map[string]any{"content": append(content, map[string]any{"type": "text", "text": strings.Join(say, "\n")}), "isError": false}
}
