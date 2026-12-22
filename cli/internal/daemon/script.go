package daemon

import (
	"context"
	"errors"
	"fmt"
	"image"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dop251/goja"
)

// botfingers' code mode: an agent sends a short script of steps it can already foresee, and gets one picture at the
// end instead of one for each step. The scripts are JavaScript with nothing but the functions here: no files, no
// network. A script runs blind, so it stops at the first sign that the screen is not what it was written for.
const (
	scriptSteps    = 100
	scriptTime     = 2 * time.Minute
	scriptPictures = 6
	scriptWait     = 10 * time.Second
	keyGap         = 120 * time.Millisecond // after typing, or a key that only moves the cursor
)

// quietKeys change little on the screen: the next step need not wait for it.
var quietKeys = map[string]bool{"tab": true, "shift+tab": true, "backspace": true, "space": true, "left": true, "right": true, "up": true, "down": true, "cmd+a": true}

var doesSomething = regexp.MustCompile(`\b(tap|longpress|swipe|drag|type|key|home)\b`)

type scriptRun struct {
	ready func(context.Context, *Conn, *Request, bool) error
	do    func(context.Context, Request) Response
	shoot func(context.Context, *Conn, map[string]any) Response

	c   *Conn
	ctx context.Context
	vm  *goja.Runtime
	of  []int

	steps, first, last int // steps done, and their numbers in the action log
	line               int // of the script, where the last step stands
	rest               time.Duration
	watch              bool // wait for the screen to answer the last step, not for rest
	changed            bool // the last step did something one can see
	strict             string
	acted              Request // the last step, in pixels of the screen
	before             image.Image
	pictured           bool // nothing was done since the last picture()
	pictures, said     []string
	failed             error
}

// options of a step: the last argument, if it is an object.
type options struct {
	Count, Fingers                int
	Flick                         bool
	Duration_ms, Hold_ms, Wait_ms *int
}

func ms(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// lineOf gives the line of the script that a call came from.
func lineOf(stack []goja.StackFrame) int {
	for _, f := range stack {
		if f.SrcName() == "script" {
			return f.Position().Line
		}
	}
	return 0
}

func (r *scriptRun) stop(err error) {
	r.failed = err
	r.vm.Interrupt(err) // not an exception: a script can't catch it and go on
}

// settle waits until the last step has shown its effect, and says whether it did what a touch should do.
func (r *scriptRun) settle() error {
	if r.before == nil {
		return nil
	}
	before, strict := r.before, r.strict
	r.before, r.strict = nil, ""
	if !r.watch {
		if err := sleepCtx(r.ctx, r.rest); err != nil {
			return err
		}
		r.changed = didChange(before, r.c.Frame(), r.acted)
		return nil
	}
	r.c.settledIPad(r.ctx)
	r.changed = didChange(before, r.c.Frame(), r.acted)
	if !r.changed && strict != "" {
		return &Problem{Code: "nothing_happened", What: strict + " changed nothing that one can see, so the script stopped before its next step.",
			Next: "Look at the picture: is the target there, and can it be pressed? If a step may rightly change nothing (a field that has the focus already), give it wait_ms, such as tap(x, y, {wait_ms: 300}): it then waits just that long and goes on."}
	}
	return nil
}

func (r *scriptRun) step(req Request, o options, name string) {
	if r.failed != nil {
		return
	}
	if err := r.settle(); err != nil {
		r.stop(err)
		return
	}
	r.line = lineOf(r.vm.CaptureCallStack(0, nil))
	if r.steps >= scriptSteps {
		r.stop(&Problem{Code: "script_too_long", What: fmt.Sprintf("The script did %d steps, the most it may.", scriptSteps), Next: "Look at the picture, then go on with another script. Check that no loop runs for ever."})
		return
	}
	touch := req.Cmd != "text" && req.Cmd != "keys" && req.Cmd != "button"
	req.Device, req.Of, req.Shot = r.c.ID, r.of, true
	args := actionArgs(req)
	if err := r.ready(r.ctx, r.c, &req, touch); err != nil {
		r.stop(err)
		return
	}
	r.before, r.acted, r.pictured = r.c.Frame(), req, false
	r.c.began()
	a := rec.begin(req.Cmd, "script "+args)
	res := r.do(r.ctx, req)
	if res.err != nil {
		a.Error = res.err.Error()
	}
	a.Orientation = r.c.orientation()
	rec.end(a)
	r.steps++
	if r.last = a.N; r.first == 0 {
		r.first = a.N
	}
	if res.err != nil {
		r.stop(res.err)
		return
	}
	r.watch, r.rest, r.strict = true, 0, ""
	switch {
	case o.Wait_ms != nil:
		r.watch, r.rest = false, min(time.Duration(max(*o.Wait_ms, 0))*time.Millisecond, scriptWait)
	case req.Cmd == "text":
		r.watch, r.rest = false, time.Duration(len([]rune(req.Text)))*perLetter+keyGap
	case req.Cmd == "keys" && quietKeys[strings.ToLower(req.Text)]:
		r.watch, r.rest = false, keyGap
	case req.Cmd == "tap" || req.Cmd == "longpress":
		r.strict = fmt.Sprintf("Line %d, %s,", r.line, name)
	}
}

// bind gives the script its functions.
func (r *scriptRun) bind(args map[string]any) {
	vm := r.vm
	bad := func(format string, v ...any) { panic(vm.NewTypeError(fmt.Sprintf(format, v...))) }
	// n numbers, then perhaps options
	numbers := func(call goja.FunctionCall, fn string, n int, known string) ([]float64, options) {
		var o options
		pts := make([]float64, n)
		for i := range pts {
			v, isNumber := call.Argument(i).Export().(float64)
			if w, isInt := call.Argument(i).Export().(int64); isInt {
				v, isNumber = float64(w), true
			}
			if !isNumber {
				bad("%s needs %d numbers, in pixels of your last picture", fn, n)
			}
			pts[i] = v
		}
		r.options(call.Argument(n), &o, known, bad)
		return pts, o
	}
	touch := func(cmd, fn string, n int, known string) {
		vm.Set(fn, func(call goja.FunctionCall) goja.Value {
			pts, o := numbers(call, fn, n, known)
			r.step(Request{Cmd: cmd, Pts: pts, Count: o.Count, Fingers: o.Fingers, Flick: o.Flick, Ms: ms(o.Duration_ms)}, o, fmt.Sprintf("%s(%g, %g)", fn, pts[0], pts[1]))
			return goja.Undefined()
		})
	}
	touch("tap", "tap", 2, "count")
	touch("longpress", "longpress", 2, "duration_ms")
	touch("swipe", "swipe", 4, "flick fingers")
	vm.Set("drag", func(call goja.FunctionCall) goja.Value {
		var pts []float64
		if err := vm.ExportTo(call.Argument(0), &pts); err != nil || len(pts) < 4 || len(pts)%2 == 1 {
			bad("drag needs a list of points: drag([x1, y1, x2, y2])")
		}
		var o options
		r.options(call.Argument(1), &o, "hold_ms duration_ms", bad)
		r.step(Request{Cmd: "drag", Pts: pts, Hold: ms(o.Hold_ms), Ms: ms(o.Duration_ms)}, o, "drag")
		return goja.Undefined()
	})
	text := func(cmd, fn string) {
		vm.Set(fn, func(call goja.FunctionCall) goja.Value {
			t, isText := call.Argument(0).Export().(string)
			if !isText || t == "" {
				bad("%s needs a text", fn)
			}
			var o options
			r.options(call.Argument(1), &o, "", bad)
			r.step(Request{Cmd: cmd, Text: t}, o, fn)
			return goja.Undefined()
		})
	}
	text("text", "type")
	text("keys", "key")
	vm.Set("home", func() { r.step(Request{Cmd: "button", Text: "HOME"}, options{}, "home()") })
	vm.Set("wait", func(n int) {
		if err := r.settle(); err != nil {
			r.stop(err)
		} else if sleepCtx(r.ctx, min(time.Duration(max(n, 0))*time.Millisecond, scriptWait)) != nil {
			r.stop(r.ctx.Err())
		}
	})
	vm.Set("changed", func() bool {
		if err := r.settle(); err != nil {
			r.stop(err)
		}
		return r.changed
	})
	vm.Set("picture", func() {
		if err := r.settle(); err != nil {
			r.stop(err)
			return
		}
		if len(r.pictures) >= scriptPictures {
			r.stop(&Problem{Code: "script_too_long", What: fmt.Sprintf("The script took %d pictures, the most it may.", scriptPictures), Next: "Look at them, then go on with another script."})
			return
		}
		out := map[string]any{}
		if res := r.shoot(r.ctx, r.c, out); res.err != nil {
			r.stop(res.err)
			return
		}
		r.pictures, r.pictured = append(r.pictures, out["picture"].(string)), true
	})
	vm.Set("args", args)
}

func (r *scriptRun) options(v goja.Value, o *options, known string, bad func(string, ...any)) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return
	}
	names := append(strings.Fields(known), "wait_ms")
	obj, isObject := v.(*goja.Object)
	if !isObject {
		bad("the last argument must be options such as {wait_ms: 300}, not %v", v)
	}
	for _, k := range obj.Keys() {
		if !slices.Contains(names, k) {
			bad("there is no option %s here, only %s", k, strings.Join(names, ", "))
		}
	}
	if err := r.vm.ExportTo(v, o); err != nil {
		bad("options: %v", err)
	}
}

// script runs req.Text and answers with the screen at its end, or where it stopped.
func (s *Server) script(ctx context.Context, c *Conn, req Request) Response {
	r := &scriptRun{ready: s.ready, do: s.do, shoot: s.picture, c: c, of: req.Of}
	return r.run(ctx, req, func(err error) string { return s.explainFor(err, c, "script").Error() })
}

func (r *scriptRun) run(ctx context.Context, req Request, explain func(error) string) Response {
	ctx, cancel := context.WithTimeout(ctx, scriptTime)
	defer cancel()
	r.ctx, r.vm = ctx, goja.New()
	r.vm.SetFieldNameMapper(goja.UncapFieldNameMapper())
	r.bind(req.Args)
	unwatch := context.AfterFunc(ctx, func() { r.vm.Interrupt(ctx.Err()) })
	defer unwatch()
	began := time.Now()
	prog, err := goja.Compile("script", "(function(){"+req.Text+"\n})()", false) // on one line, so that line numbers fit
	var value goja.Value
	if err != nil {
		return fail(&Problem{Code: "bad_script", What: "The script can't be read, so nothing was sent: " + err.Error(), Next: "Correct it. It is plain JavaScript: the functions wait by themselves, so no await."})
	}
	if !doesSomething.MatchString(req.Text) {
		return fail(&Problem{Code: "bad_script", What: "This script only waits or looks. Nothing was sent.",
			Next: "Go on from the picture you have: every action already waits until the screen is at rest before its picture. Only if something was still loading there, take a screenshot. Use run_script for two steps or more."})
	}
	value, err = r.vm.RunProgram(prog)
	if err == nil && r.failed == nil {
		r.failed = r.settle()
	}
	if r.pictured && len(r.pictures) > 0 {
		r.pictures = r.pictures[:len(r.pictures)-1] // the one below shows the same
	}
	out := map[string]any{"steps": r.steps, "ms": time.Since(began).Milliseconds(), "images": r.pictures}
	if r.steps > 0 {
		out["actions"] = []int{r.first, r.last}
	}
	if err != nil && r.failed == nil {
		var thrown *goja.Exception
		if errors.As(err, &thrown) {
			r.line = lineOf(thrown.Stack())
			r.failed = &Problem{Code: "bad_script", What: "The script stopped with an error: " + thrown.Value().String(), Next: "Correct it. The steps before that line were done: go on from the picture."}
		} else {
			r.failed = &Problem{Code: "script_too_long", What: fmt.Sprintf("The script ran for %v, the longest it may.", scriptTime), Next: "Look at the picture, then go on with a shorter one. Check that no loop runs for ever."}
		}
	}
	if r.failed != nil {
		out["stopped"], out["line"] = explain(r.failed), r.line
	} else if value != nil && !goja.IsUndefined(value) {
		if t := value.String(); len(t) <= 2000 {
			out["value"] = t
		}
	}
	// the caller still wants to see where a script that ran out of time has stopped
	last, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	if shot := r.shoot(last, r.c, out); shot.err != nil {
		out["picture_error"] = explain(shot.err)
	}
	return ok(out)
}
