package mcp

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Skarian/botfingers/internal/daemon"
)

// call runs one tool.
func (s *Server) call(name string, args map[string]any) map[string]any {
	f := func(k string) float64 { v, _ := args[k].(float64); return v }
	str := func(k string) string { v, _ := args[k].(string); return v }
	req := daemon.Request{Device: str("device")}
	if req.Device == "" {
		req.Device = os.Getenv("BOTFINGERS_DEVICE")
	}
	pts := func(keys ...string) {
		for _, k := range keys {
			req.Pts = append(req.Pts, f(k))
		}
	}
	var need []string
	var props map[string]any
	for _, t := range tools {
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
	case "connect":
		req.Cmd, req.Text = "start", str("orientation")
	case "list_devices":
		req.Cmd = "devices"
	case "add_device":
		req.Cmd, req.Text, req.Args = "add", str("name"), map[string]any{"android": args["android"] == true}
	case "pair_device":
		req.Cmd = "pairdevice"
	case "remove_device":
		req.Cmd, req.Text = "remove", str("name")
	case "set_orientation":
		req.Cmd, req.Text = "orientation", str("orientation")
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
		req.Cmd, req.Text, req.Count = "scrollcapture", str("direction"), int(f("max_swipes"))
	case "type_text":
		req.Cmd, req.Text = "text", str("text")
	case "press_key":
		req.Cmd, req.Text = "keys", str("key")
	case "press_home":
		req.Cmd = "home"
	case "get_recording":
		req.Cmd, req.Count, req.Text, req.Ms = "recording", int(f("action")), str("as"), int(f("at_ms"))
	case "run_playbook":
		if str("file") == "" {
			return textResult(playbookGuide, false)
		}
		code, err := readPlaybook(str("file"))
		if err != nil {
			return textResult(err.Error(), true)
		}
		req.Cmd, req.Text = "script", code
		req.Args, _ = args["args"].(map[string]any)
	default:
		return textResult("unknown tool "+name, true)
	}
	if of := s.pic.Load(); of != nil {
		req.Of = *of
	}
	line, err := s.Client.Call(req)
	if err != nil {
		return textResult("daemon_failed: botfingers' background process on this computer can't be reached.\n"+
			"NEXT: Run `botfingers daemon stop` and try again once. If it comes back, stop and give the user this message.\nDETAILS: "+err.Error()+
			" | log "+daemon.LogPath(s.Client.Dir), true)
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
	if name == "list_devices" || name == "remove_device" || name == "pair_device" {
		return textResult(string(r.Raw), false)
	}
	return s.result(name, r.Raw, args["files"] == true)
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

//go:embed playbooks.md
var playbookGuide string

func readPlaybook(file string) (string, error) {
	if !filepath.IsAbs(file) || !strings.EqualFold(filepath.Ext(file), ".js") {
		return "", errors.New("bad_request: file must be the full path of a playbook (.js). Nothing was sent.\nNEXT: Call it again with the full path.")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("bad_request: that playbook can't be read. Nothing was sent.\nNEXT: Check the path.\nDETAILS: %w", err)
	}
	return string(b), nil
}
