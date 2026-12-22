package mcp

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// result: pictures first, then one text that says what they are.
func (s *Server) result(name string, raw json.RawMessage, files bool) map[string]any {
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
		if len(d.Images) == 0 || name == "run_playbook" { // a scroll capture's last picture is the screen now
			show(d.Picture)
		}
		if name == "run_playbook" {
			line := fmt.Sprintf("playbook: %d steps in %.1f s", d.Steps, float64(d.Ms)/1000)
			if len(d.Actions) == 2 {
				line += fmt.Sprintf(" (#%d to #%d)", d.Actions[0], d.Actions[1])
			}
			add("%s", line)
			if d.Stopped != "" {
				add("THE PLAYBOOK STOPPED at line %d; the steps after it were not done. %s", d.Line, d.Stopped)
			}
			if d.Value != "" {
				add("returned: %s", d.Value)
			}
			if len(d.Images) > 0 {
				add("First the pictures the playbook took, in order; the last picture is the screen now.")
			}
		}
		if len(d.Action) > 0 {
			line := fmt.Sprintf("#%s %s", d.Action, name)
			if d.Message != "" && (name == "connect" || name == "add_device" || name == "scroll_capture" || d.Held) {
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
			s.pic.Store(&[]int{d.Width, d.Height})
			add("screen %dx%d, %s", d.Width, d.Height, d.Orientation)
		}
		if d.PictureError != "" {
			add("The action was sent, but there is no picture after it.\n%s", d.PictureError)
		}
	}
	return map[string]any{"content": append(content, map[string]any{"type": "text", "text": strings.Join(say, "\n")}), "isError": false}
}

func textResult(s string, isErr bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": s}}, "isError": isErr}
}
