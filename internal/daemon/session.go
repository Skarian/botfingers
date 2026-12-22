package daemon

import (
	"context"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/touch"
)

// An agent's session with the iPad. `start` checks the whole chain (board, Bluetooth, mirroring, touch) and which way
// round the iPad is; after it every action takes coordinates of the last picture, in whatever orientation, and answers
// with a new picture and a recording number.

// start checks everything. Without an orientation (req.Text) it finds it: on the Home Screen a swipe down in the
// middle opens Search, and a swipe up does nothing (iPad Air 4, 2026-12-21). So if Search opens, touches land the
// right way round; if it opens only with the axes turned, the iPad is the other way round; if neither, no touch
// arrives.
func (c *Conn) start(ctx context.Context, req Request) (string, error) {
	if err := c.swap(ctx); err != nil {
		return "", err
	}
	if err := both(c.bluetoothUp(), c.screenUp(ctx)); err != nil {
		return "", err
	}
	stay := req.Text != "" && req.Text != "auto"
	if stay && c.isAndroid() {
		return "touch was not tested", nil
	}
	if stay {
		return "orientation set as asked; touch was not tested", c.setOrientation(req.Text)
	}
	then := func(act func() error) (image.Image, error) {
		c.begin("")
		err := act()
		c.end()
		if err != nil {
			return nil, err
		}
		return c.settledFrame(ctx)
	}
	home := func() error { return c.home(ctx) }
	before, err := then(home)
	if err != nil {
		return "", err
	}
	if c.isAndroid() { // a swipe up on the Home Screen opens the list of apps
		n := 0
		for range 2 { // in the first seconds of mirroring the picture can be late
			after, err := then(func() error {
				return c.hand.Swipe(ctx, touch.Point{X: 0.5, Y: 0.6}, touch.Point{X: 0.5, Y: 0.25}, 1, true, touch.Size{})
			})
			if err != nil {
				return "", err
			}
			n = lookAt(before).diff(lookAt(after)) * 100 / (lookW * lookH)
			before, err = then(home)
			if err != nil {
				return "", err
			}
			if n >= 5 {
				return fmt.Sprintf("touch tested: a swipe up changed %d%% of the screen", n), nil
			}
		}
		return "", androidTouchIgnored(fmt.Sprintf("a swipe up changed %d%% of the screen", n))
	}
	c.mu.Lock()
	c.pad.shape = shapeOf(before)
	c.mu.Unlock()
	was := c.turn()
	var saw []string
	for _, turn := range []int{was, (was + 2) % 4} {
		if err := c.setTurn(turn); err != nil {
			return "", err
		}
		after, err := then(func() error {
			return c.hand.Swipe(ctx, touch.Point{X: 0.5, Y: 0.4}, touch.Point{X: 0.5, Y: 0.65}, 1, false, touch.Size{})
		})
		if err != nil {
			return "", err
		}
		n := lookAt(before).diff(lookAt(after))
		saw = append(saw, fmt.Sprintf("%s changed %d%% of the screen", orientations[turn], n*100/(lookW*lookH)))
		if n > lookW*lookH/4 {
			_, err := then(home)
			return "touch and orientation tested: " + strings.Join(saw, ", "), err
		}
	}
	err = c.setTurn(was)
	c.mu.Lock()
	c.pad.checked = false
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	if at := c.updated; at.Before(c.began) {
		saw = append(saw, fmt.Sprintf("no new frame for %.0f s: if the user sees the iPad's screen differ from your picture, mirroring is frozen and must be stopped and started again", time.Since(at).Seconds()))
	}
	c.mu.Unlock()
	return "", touchIgnored(strings.Join(saw, ", "))
}

// action does one thing on the iPad: it is checked first, recorded (recording.go), and answered with a picture.
func (s *Server) action(ctx context.Context, c *Conn, req Request) (out map[string]any, err error) {
	isTouch, args := false, actionArgs(req) // in the agent's own pixels
	switch req.Cmd {
	case "tap", "longpress", "swipe", "pinch", "rotate", "drag", "scrollcapture", "lift":
		isTouch = true
	case "start", "add", "text", "keys", "home":
	default:
		return nil, fmt.Errorf("unknown command %q", req.Cmd)
	}
	out = map[string]any{}
	connects := req.Cmd == "start" || req.Cmd == "add"
	if !connects {
		if err := c.ready(ctx, &req, isTouch); err != nil {
			if p, is := err.(*Problem); is && p.Code == "screen_changed" {
				if out["hint"] = p.Error(); c.picture(ctx, out) == nil {
					return out, nil
				}
			}
			return nil, err
		}
	}
	before := c.Frame()
	c.begin(req.typed())
	a := rec.begin(req.Cmd, args)
	defer func() {
		a.Orientation = c.orientation()
		if err != nil {
			a.Error = s.explain(err, c, req.Cmd).Error()
		}
		rec.end(a)
	}()
	switch req.Cmd {
	case "start":
		if out["message"], err = c.start(ctx, req); err == nil {
			err = s.remember(c)
		}
	case "add":
		out["message"], err = s.addDevice(ctx, c, req)
	case "scrollcapture":
		err = c.scrollCapture(ctx, req, out)
	default:
		if err = c.act(ctx, req); c.hand.Held() {
			out["held"] = true
			out["message"] = "the finger is still down at the end (it lets go by itself after 55 s): look, then drag on from there (the path's points after the finger) or lift"
		}
	}
	if err != nil {
		return nil, err
	}
	moved := time.Now()
	out["action"] = a.N
	if err := c.picture(ctx, out); err != nil {
		out["picture_error"] = s.explain(err, c, req.Cmd).Error()
	} else if before != nil && !connects {
		did := didChange(before, c.Frame(), req)
		a.Changed, out["changed"] = &did, did
		now := c.Frame()
		if !did && now.Bounds() == before.Bounds() && !marks(before, now).Empty() {
			// it may be a digit that the touch typed, or a clock: neither a success nor a miss
			delete(out, "changed")
			m, k := marks(before, now), min(1, shotMax/float64(max(now.Bounds().Dx(), now.Bounds().Dy())))
			out["hint"] = fmt.Sprintf("Only something small changed, between %.0f, %.0f and %.0f, %.0f. If that is what you wanted (a digit, a tick), go on. If it is just a clock or a cursor, the action did nothing.",
				float64(m.Min.X)*k, float64(m.Min.Y)*k, float64(m.Max.X)*k, float64(m.Max.Y)*k)
		} else if isTouch && req.Cmd != "lift" {
			if hint := missHint(c.missed(did), req.Cmd); hint != "" {
				out["hint"] = hint
			}
		}
	}
	a.Picture = time.Now().UnixMilli() - a.Start
	switch req.Cmd {
	case "swipe", "drag", "pinch", "rotate":
		// the picture runs behind the finger
		fs := spread(rec.frames(a.Start+answerFirst.Milliseconds(), moved.Add(answerLag).UnixMilli(), a.Start), 3)
		if moving(fs) {
			if img, err := sheet(fs, 3, shotMax); err == nil {
				out["strip"], _, _ = jpeg64(img, shotQuality, 0)
			}
		}
	}
	return out, nil
}

// typed is the text an action types, "" for any other.
func (req Request) typed() string {
	if req.Cmd == "text" {
		return req.Text
	}
	return ""
}

// actionArgs is what the action log says of a request: never what was typed.
func actionArgs(req Request) string {
	var parts []string
	add := func(k string, v any, on bool) {
		if on {
			parts = append(parts, fmt.Sprintf("%s=%v", k, v))
		}
	}
	add("at", req.Pts, len(req.Pts) > 0)
	if req.Cmd == "text" {
		add("characters", len([]rune(req.Text)), true)
	} else {
		add("what", req.Text, req.Text != "")
	}
	add("ms", req.Ms, req.Ms > 0)
	add("hold_ms", req.Hold, req.Hold > 0)
	add("fingers", req.Fingers, req.Fingers > 0)
	add("scale", req.Scale, req.Scale > 0)
	add("degrees", req.Deg, req.Deg != 0)
	add("count", req.Count, req.Count > 0)
	add("flick", true, req.Flick)
	add("keep_down", true, req.Keep)
	return strings.Join(parts, " ")
}

// ready: whether an action can be sent now; the agent's coordinates become the screen's.
func (c *Conn) ready(ctx context.Context, req *Request, isTouch bool) error {
	err := func() error {
		if err := c.bluetoothUp(); err != nil {
			return err
		}
		if err := c.screenUp(ctx); err != nil || !isTouch {
			return err
		}
		if err := c.place(req); err != nil {
			return err
		}
		return c.stale(req)
	}()
	if err == nil {
		return nil
	}
	p := *problem(err)
	if !strings.Contains(p.What, "Nothing was sent") {
		p.What += " Nothing was sent."
	}
	return &p
}

// place turns coordinates of the picture the agent saw (req.Of) into pixels of the screen, and refuses them when
// that picture no longer stands for the screen.
func (c *Conn) place(req *Request) error {
	f := c.Frame()
	if f == nil {
		return c.noScreen()
	}
	c.mu.Lock()
	pad := c.pad
	c.mu.Unlock()
	if c.isAndroid() {
		pts, err := onScreen(req.Pts, req.Of, f.Bounds())
		req.Pts = pts
		return err
	}
	if !pad.checked {
		return &Problem{Code: "no_session", What: "It isn't known yet which way round the iPad is, so touches could land on the wrong side. Nothing was sent.",
			Next: "Call connect (it goes to the Home Screen to test), or set_orientation if you know it and want to stay in this app."}
	}
	if wide := landscape(f); wide != pad.landscape {
		now := shapeName(wide)
		return &Problem{Code: "ipad_turned", What: "The screen has turned to " + now + " since the orientation was checked. Nothing was sent.",
			Next: fmt.Sprintf("If the iPad itself was turned, call connect. If the app turned the screen by itself, call set_orientation %s; if touches then land on the opposite side, use %s_reversed.", now, now)}
	}
	pts, err := onScreen(req.Pts, req.Of, f.Bounds())
	req.Pts = pts
	return err
}

// onScreen scales points of a picture of size of to the screen's.
func onScreen(pts []float64, of []int, screen image.Rectangle) ([]float64, error) {
	if len(pts) == 0 {
		return nil, nil
	}
	if len(of) != 2 || of[0] <= 0 || of[1] <= 0 {
		return nil, &Problem{Code: "no_picture", What: "Coordinates need a picture to refer to. Nothing was sent.", Next: "Take a screenshot first, then use its pixels."}
	}
	if (of[0] > of[1]) != (screen.Dx() > screen.Dy()) {
		return nil, &Problem{Code: "old_picture", What: "The screen has turned since your last picture, so its coordinates no longer fit. Nothing was sent.",
			Next: "Take a screenshot and use its coordinates."}
	}
	size, out := [2]int{screen.Dx(), screen.Dy()}, make([]float64, len(pts))
	for i, v := range pts {
		if v < 0 || v > float64(of[i%2]) {
			return nil, &Problem{Code: "outside_picture", What: fmt.Sprintf("%g is outside the picture (%dx%d). Nothing was sent.", v, of[0], of[1]),
				Next: "Use pixels of the last picture you got: x from its left, y from its top."}
		}
		out[i] = v * float64(size[i%2]) / float64(of[i%2])
	}
	return out, nil
}

// stale holds back a touch that was meant for what is no longer there, if the picture it was meant for looked at rest.
// On a screen that was moving already (a video, a game, icons that wiggle while the Home Screen is edited) a change says
// nothing, and the agent was told: 72 of 73 touches held back in one session were those (2026-12-21). Only once: a video
// may have started since.
func (c *Conn) stale(req *Request) error {
	if req.Cmd != "tap" && req.Cmd != "longpress" && req.Cmd != "drag" || len(req.Pts) < 2 {
		return nil
	}
	now := c.Frame()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shown == nil || c.restless || c.acting || c.refused || !movedOn(c.shown, now, req.Pts[0], req.Pts[1]) {
		return nil
	}
	c.refused = true
	return &Problem{Code: "screen_changed", What: "The screen changed after your last picture was taken, also where you wanted to touch. Nothing was sent.",
		Next: "Look at the new picture: your last action may have worked after all. Then decide again."}
}

// begin marks the start of an action, which types text or "".
func (c *Conn) begin(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acting, c.refused, c.toldSame = true, false, false
	c.began, c.typing = time.Now(), time.Duration(len([]rune(text)))*perLetter
}

func (c *Conn) end() {
	c.mu.Lock()
	c.ended = time.Now()
	c.mu.Unlock()
}

// missed counts the touches in a row that changed nothing.
func (c *Conn) missed(changed bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pad.misses++; changed {
		c.pad.misses = 0
	}
	return c.pad.misses
}

// missHint: what to try when touches change nothing.
func missHint(misses int, cmd string) string {
	switch {
	case misses == 0:
		return ""
	case misses == 1 && (cmd == "swipe" || cmd == "scrollcapture"):
		return "Nothing visible moved: this may be the end of the list, or not something that scrolls."
	case misses == 1:
		return "Nothing visible changed. Check on the picture that the target is where you touched and can be pressed. Something slow may still be loading: take a screenshot. A very small change can go unnoticed here."
	}
	return fmt.Sprintf("%d touches in a row changed nothing visible. Don't repeat them. Try one tap on something that surely reacts, such as another row or tab. If that does nothing either, call connect (it leaves the app): "+
		"it tests whether touches arrive at all and whether the iPad was turned round, and says how to fix it.", misses)
}
