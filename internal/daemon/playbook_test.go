package daemon

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
	"time"
)

// runScript on a screen where a tap left of x=500 fills in a block 350 ms later, and right of it does nothing.
func runScript(t *testing.T, code string, args map[string]any) (map[string]any, []Request) {
	t.Helper()
	c := newConn("246f28aa6ad5", "botfingers 6AD5", t.TempDir(), nil, nil)
	c.frame = screen(1024, 712)
	var sent []Request
	blocks := []image.Rectangle{}
	r := &scriptRun{c: c, of: []int{1024, 712},
		ready: func(context.Context, *Request, bool) error { return nil },
		act: func(_ context.Context, req Request) error {
			sent = append(sent, req)
			c.end()
			if req.Cmd == "tap" && req.Pts[0] < 500 {
				n := len(blocks) * 100
				blocks = append(blocks, image.Rect(n, 0, n+90, 300))
				next := screen(1024, 712, blocks...)
				time.AfterFunc(350*time.Millisecond, func() {
					c.mu.Lock()
					c.frame, c.changed = next, time.Now()
					c.mu.Unlock()
				})
			}
			if req.Text == "broken" {
				return errors.New("board lost")
			}
			return nil
		},
		shoot: func(_ context.Context, out map[string]any) error {
			out["picture"] = "jpeg"
			return nil
		}}
	out, err := r.run(context.Background(), Request{Text: code, Args: args}, error.Error)
	if err != nil {
		return map[string]any{"stopped": err.Error()}, sent
	}
	return out, sent
}

func cmds(rs []Request) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.Cmd)
	}
	return strings.Join(s, " ")
}

func TestScript(t *testing.T) {
	for _, x := range []struct{ name, code, sent, stopped string }{
		{"steps in order", "tap(10, 10); type('a'); key('enter'); home()", "tap text keys home", ""},
		{"a dead tap stops it", "tap(10, 10)\ntap(900, 10)\ntap(20, 10)", "tap tap", "nothing_happened: Line 2"},
		{"also as the last step", "tap(900, 10)", "tap", "nothing_happened"},
		{"unless it says how long to wait", "tap(900, 10, {wait_ms: 50}); type('a')", "tap text", ""},
		{"which can't be caught", "try { tap(900, 10); tap(1, 1) } catch (e) {}\ntap(20, 10)", "tap", "nothing_happened"},
		{"an error of the board stops it", "type('broken'); type('b')", "text", "board lost"},
		{"mistakes send nothing", "tap(10)", "", "tap needs 2 numbers"},
		{"nor a word for a number", "tap('clamp', 0)", "", "tap needs 2 numbers"},
		{"unknown options", "tap(10, 10, {wait: 5})", "", "no option wait here"},
		{"what is no JavaScript", "tap(10, 10", "", "can't be read"},
		{"nothing but the functions", "require('fs')", "", "require is not defined"},
	} {
		t.Run(x.name, func(t *testing.T) {
			t.Parallel()
			out, sent := runScript(t, x.code, nil)
			got, _ := out["stopped"].(string)
			if cmds(sent) != x.sent || (x.stopped == "") != (got == "") || !strings.Contains(got, x.stopped) {
				t.Errorf("sent %q, stopped %q", cmds(sent), got)
			}
		})
	}
}

func TestScriptValues(t *testing.T) {
	out, sent := runScript(t, "for (const n of args.names) type(n)\ntap(10, 10)\npicture()\ntap(20, 10)\npicture()\nreturn changed()", map[string]any{"names": []any{"x", "y"}})
	if cmds(sent) != "text text tap tap" || out["value"] != "true" || len(out["images"].([]string)) != 1 || out["steps"] != 4 {
		t.Errorf("%v %v", cmds(sent), out)
	}
}

func TestScriptEnds(t *testing.T) {
	out, sent := runScript(t, "for (;;) type('a', {wait_ms: 0})", nil)
	if s, _ := out["stopped"].(string); len(sent) != scriptSteps || !strings.Contains(s, "script_too_long") {
		t.Errorf("%d steps, %v", len(sent), out)
	}
}

func TestScriptSaysWhereItStopped(t *testing.T) {
	for code, line := range map[string]int{
		"tap(10, 10)\ntap(900, 10)\ntap(20, 10)": 2, // not the line that was to come next
		"tap(10, 10)\n\ntap('a', 10)":            3,
	} {
		out, _ := runScript(t, code, nil)
		if out["line"] != line || strings.Contains(out["stopped"].(string), "internal/daemon") {
			t.Errorf("%q: line %v, %v; want line %d", code, out["line"], out["stopped"], line)
		}
	}
}

func TestSmallChanges(t *testing.T) {
	blank, tick := screen(1554, 1080), screen(1554, 1080, image.Rect(390, 290, 411, 311))
	caret := screen(1554, 1080, image.Rect(410, 285, 412, 315))
	at := func(x, y float64) Request { return Request{Cmd: "tap", Pts: []float64{x, y}} }
	if !didChange(blank, tick, at(400, 300)) {
		t.Error("a ticked box under the finger goes unnoticed")
	}
	if didChange(blank, tick, at(900, 300)) || didChange(blank, blank, at(400, 300)) || didChange(blank, caret, at(400, 300)) {
		t.Error("a change elsewhere, or a blinking cursor, counts as the tap's")
	}
	if !sameScreen(blank, screen(1554, 1080)) || sameScreen(blank, tick) {
		t.Error("sameScreen misses a ticked box, or sees one where none is")
	}
	if m := marks(blank, tick); m.Min.X < 386 || m.Min.Y < 286 || m.Max.X > 415 || m.Max.Y > 315 {
		t.Errorf("the ticked box is at %v", m)
	}
}

func TestTouchForAnOldPicture(t *testing.T) {
	dialog, after := screen(1554, 1080, image.Rect(600, 300, 1000, 900)), screen(1554, 1080)
	c := &Conn{frame: after, shown: dialog}
	tap := &Request{Cmd: "tap", Pts: []float64{800, 600}}
	if err := c.stale(&Request{Cmd: "tap", Pts: []float64{100, 100}}); err != nil {
		t.Error("held back where nothing changed:", err)
	}
	c.restless = true
	if err := c.stale(tap); err != nil {
		t.Error("held back on a screen that was moving already:", err)
	}
	c.restless = false
	if err := c.stale(tap); err == nil {
		t.Error("a tap on a dialog that has gone was let through")
	}
	if err := c.stale(tap); err != nil {
		t.Error("held back twice:", err)
	}
	c.begin("") // the next steps of a script have no picture of their own
	if err := c.stale(tap); err != nil {
		t.Error("held back in the middle of a script:", err)
	}
}
