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
	c := &Conn{frame: screen(1024, 712)}
	var sent []Request
	blocks := []image.Rectangle{}
	r := &scriptRun{c: c, of: []int{1024, 712},
		ready: func(context.Context, *Conn, *Request, bool) error { return nil },
		do: func(_ context.Context, req Request) Response {
			sent = append(sent, req)
			c.acted()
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
				return fail(errors.New("board lost"))
			}
			return ok(nil)
		},
		shoot: func(_ context.Context, _ *Conn, out map[string]any) Response {
			out["picture"] = "jpeg"
			return ok(out)
		}}
	res := r.run(context.Background(), Request{Text: code, Args: args}, error.Error)
	if res.err != nil {
		return map[string]any{"stopped": res.err.Error()}, sent
	}
	return res.Data.(map[string]any), sent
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
		{"steps in order", "tap(10, 10); type('a'); key('enter'); home()", "tap text keys button", ""},
		{"a dead tap stops it", "tap(10, 10)\ntap(900, 10)\ntap(20, 10)", "tap tap", "nothing_happened: Line 2"},
		{"also as the last step", "tap(900, 10)", "tap", "nothing_happened"},
		{"unless it says how long to wait", "tap(900, 10, {wait_ms: 50}); type('a')", "tap text", ""},
		{"which can't be caught", "try { tap(900, 10); tap(1, 1) } catch (e) {}\ntap(20, 10)", "tap", "nothing_happened"},
		{"an error of the board stops it", "type('broken'); type('b')", "text", "board lost"},
		{"mistakes send nothing", "tap(10)", "", "tap needs 2 numbers"},
		{"nor a word for a number", "tap('clamp', 0)", "", "tap needs 2 numbers"},
		{"unknown options", "tap(10, 10, {wait: 5})", "", "no option wait"},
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
	out, sent := runScript(t, "for (const n of args.names) type(n)\ntap(10, 10)\npicture()\nreturn changed()", map[string]any{"names": []any{"x", "y"}})
	if cmds(sent) != "text text tap" || out["value"] != "true" || len(out["images"].([]string)) != 1 || out["steps"] != 3 {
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
