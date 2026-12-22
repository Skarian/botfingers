package daemon

import (
	"context"
	"fmt"
	"image"
	"image/draw"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

// botfingers: an agent's session with the iPad. `start` checks the whole chain (board, Bluetooth, mirroring, touch)
// and which way round the iPad is; after it every action takes coordinates of the last picture, in whatever
// orientation, and answers with a new picture and a recording number.

const (
	shotMax     = 1024 // a picture's longer side: readable, and under half the tokens of the full 1554
	shotQuality = 75
)

// orientations by the turn from the iPad's natural portrait (pointer/abs.go, natural).
var orientations = []string{"portrait", "landscape", "portrait_reversed", "landscape_reversed"}

// padState is what the session knows of the iPad (under Conn.mu).
type padState struct {
	checked   bool // the orientation was tested or set for this shape
	landscape bool
	misses    int     // touches in a row that changed nothing
	shape     float64 // the screen's longer side by its shorter, seen on the Home Screen; 0: not seen
}

// shapeOf a picture: its longer side by its shorter.
func shapeOf(img image.Image) float64 {
	w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	return max(w, h) / min(w, h)
}

// contentOnly: an app sends the mirror something other than the iPad's screen. Photos does with an open photo: a
// 16:9 picture without its buttons (iPadOS 27.3, 2026-12-21).
func (p padState) contentOnly(img image.Image) bool {
	return p.shape > 0 && math.Abs(shapeOf(img)-p.shape) > 0.03
}

func ipad() bool { return os.Getenv("ESP32AGENT_IPAD") != "" && uxplay() }

func landscape(img image.Image) bool { return img != nil && img.Bounds().Dx() > img.Bounds().Dy() }

func turnFor(wide bool) int {
	if wide {
		return landscapeTurn()
	}
	return int(portraitFound.Load())
}

func (c *Conn) orientation() string {
	wide := landscape(c.Frame())
	c.mu.Lock()
	known := c.pad.checked && c.pad.landscape == wide
	c.mu.Unlock()
	if !known {
		return orientations[turnFor(wide)] + " (not checked)"
	}
	return orientations[turnFor(wide)]
}

func (c *Conn) setTurn(dir string, turn int) error {
	c.mu.Lock()
	c.pad = padState{checked: true, landscape: turn%2 == 1, shape: c.pad.shape}
	c.mu.Unlock()
	return saveTurn(dir, turn)
}

// setOrientation takes one of orientations; the picture's shape must agree.
func (s *Server) setOrientation(c *Conn, name string) error {
	turn := slices.Index(orientations, name)
	if turn < 0 {
		return &Problem{Code: "bad_request", What: fmt.Sprintf("There is no orientation %q.", name), Next: "Use one of: " + strings.Join(orientations, ", ") + "."}
	}
	f := c.Frame()
	if f == nil {
		return uxplayErr()
	}
	if landscape(f) != (turn%2 == 1) {
		now := "portrait"
		if landscape(f) {
			now = "landscape"
		}
		return &Problem{Code: "orientation_mismatch", What: fmt.Sprintf("The iPad's picture is %s now, so it can't be %s.", now, name),
			Next: "Set the one that matches the picture, or ask the user to turn the iPad first (Rotation Lock off in Control Center). start_session finds it by itself."}
	}
	return c.setTurn(s.Dir, turn)
}

// start checks everything. Without an orientation (req.Text) it finds it: on the Home Screen a swipe down in the
// middle opens Search, and a swipe up does nothing (iPad Air 4, 2026-12-21). So if Search opens, touches land the
// right way round; if it opens only with the axes turned, the iPad is the other way round; if neither, no touch
// arrives.
func (s *Server) start(ctx context.Context, c *Conn, req Request) (string, error) {
	touch := c.touchScreen() // waits for the board's first status
	if st, _ := c.Status(); st["hid"] != "ok" {
		return "", noHID(c)
	}
	if !touch {
		return "", notTouch("")
	}
	if err := s.videoState(ctx, c); err != nil {
		return "", err
	}
	if req.Text != "" && req.Text != "auto" {
		return "orientation set as asked; touch was not tested", s.setOrientation(c, req.Text)
	}
	p := c.pointer(s.Dir)
	then := func(act func() error) (image.Image, error) {
		c.began()
		err := act()
		c.acted()
		if err != nil {
			return nil, err
		}
		return s.frame(ctx, c)
	}
	home := func() error { return p.GoHome(ctx) }
	before, err := then(home)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.pad.shape = shapeOf(before)
	c.mu.Unlock()
	was := turnFor(landscape(before))
	var saw []string
	for _, turn := range []int{was, (was + 2) % 4} {
		if err := c.setTurn(s.Dir, turn); err != nil {
			return "", err
		}
		after, err := then(func() error { return p.Swipe(ctx, 0.5, 0.4, 0.5, 0.65, true) })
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
	err = c.setTurn(s.Dir, was)
	c.mu.Lock()
	c.pad.checked = false
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	if at := c.updated; at.Before(c.actBegan) {
		saw = append(saw, fmt.Sprintf("no new frame for %.0f s: if the user sees the iPad's screen differ from your picture, mirroring is frozen and must be stopped and started again", time.Since(at).Seconds()))
	}
	c.mu.Unlock()
	return "", touchIgnored(strings.Join(saw, ", "))
}

// place turns coordinates of the picture the agent saw (req.Of) into pixels of the screen, and refuses them when
// that picture no longer stands for the screen.
func (c *Conn) place(req *Request) error {
	f := c.Frame()
	if f == nil {
		return uxplayErr()
	}
	c.mu.Lock()
	pad := c.pad
	c.mu.Unlock()
	if !pad.checked {
		return &Problem{Code: "no_session", What: "It isn't known yet which way round the iPad is, so touches could land on the wrong side. Nothing was sent.",
			Next: "Call start_session (it goes to the Home Screen to test), or set_orientation if you know it and want to stay in this app."}
	}
	if wide := landscape(f); wide != pad.landscape {
		now := "portrait"
		if wide {
			now = "landscape"
		}
		return &Problem{Code: "ipad_turned", What: "The screen has turned to " + now + " since the orientation was checked. Nothing was sent.",
			Next: fmt.Sprintf("If the iPad itself was turned, call start_session. If the app turned the screen by itself, call set_orientation %s; if touches then land on the opposite side, use %s_reversed.", now, now)}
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

// doIPad is Do for botfingers: actions are recorded (clips.go), errors say what to do (problem.go), and an agent's
// (req.Shot) are checked first and answered with a picture.
func (s *Server) doIPad(ctx context.Context, req Request) Response {
	var c *Conn
	explained := func(r Response) Response {
		if r.err == nil {
			return r
		}
		return fail(s.explainFor(r.err, c, req.Cmd))
	}
	switch req.Cmd {
	case "version", "stop", "devices", "pair", "unpair":
		return explained(s.do(ctx, req))
	case "recording":
		return explained(s.recording(req))
	}
	var err error
	if c, err = s.conn(ctx, req.Device); err != nil {
		return explained(fail(err))
	}
	touch, args := false, actionArgs(req) // in the agent's own pixels
	switch req.Cmd {
	case "tap", "longpress", "swipe", "pinch", "rotate", "drag", "scrollcapture", "lift":
		touch = true
	case "start", "text", "keys", "button":
	case "info":
		r := s.do(ctx, req)
		if m, isMap := r.Data.(map[string]any); isMap {
			m["orientation"], m["mirroring"] = c.orientation(), c.uxplayLive()
		}
		return explained(r)
	case "orientation":
		if err = s.videoState(ctx, c); err == nil {
			err = s.setOrientation(c, req.Text)
		}
		if err != nil {
			return explained(fail(err))
		}
		return explained(s.picture(ctx, c, map[string]any{"message": "orientation set"}))
	case "zoom":
		return explained(c.zoom(req))
	case "script":
		return explained(s.script(ctx, c, req))
	case "screenshot":
		if req.Shot {
			c.mu.Lock()
			last, told := c.shown, c.toldSame
			c.mu.Unlock()
			r := s.picture(ctx, c, map[string]any{})
			// Agents ask again for the picture they just got. Asked twice, they get it: they may have lost it.
			out, _ := r.Data.(map[string]any)
			same := r.err == nil && len(req.Of) == 2 && !told && out["moving"] == nil && sameScreen(last, c.Frame())
			c.mu.Lock()
			c.toldSame = same
			c.mu.Unlock()
			if same {
				delete(out, "picture")
				out["same"] = true
			}
			return explained(r)
		}
		fallthrough
	default:
		return explained(s.do(ctx, req))
	}

	if req.Cmd != "start" {
		if err := s.ready(ctx, c, &req, touch); err != nil {
			if p, is := err.(*Problem); is && p.Code == "screen_changed" {
				if r := s.picture(ctx, c, map[string]any{"hint": p.Error()}); r.err == nil {
					return r
				}
			}
			return explained(fail(err))
		}
	}
	before := c.Frame()
	c.began()
	if req.Cmd == "text" {
		c.mu.Lock()
		c.typing = time.Duration(len([]rune(req.Text))) * perLetter
		c.mu.Unlock()
	}
	a := rec.begin(req.Cmd, args)
	var r Response
	if req.Cmd == "start" {
		how, err := s.start(ctx, c, req)
		if r = ok(map[string]any{"message": how}); err != nil {
			r = fail(err)
		}
	} else {
		r = s.do(ctx, req)
	}
	moved := time.Now()
	if out, isMap := r.Data.(map[string]any); isMap {
		out["action"] = a.N
		if req.Shot {
			if shot := s.picture(ctx, c, out); shot.err != nil {
				out["picture_error"] = s.explainFor(shot.err, c, req.Cmd).Error()
			} else if before != nil && req.Cmd != "start" {
				did := didChange(before, c.Frame(), req)
				a.Changed, out["changed"] = &did, did
				if touch && req.Cmd != "lift" {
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
		}
	}
	a.Orientation = c.orientation()
	if r.err != nil {
		a.Error = r.err.Error()
	}
	rec.end(a)
	return explained(r)
}

// ready: whether an action can be sent now; an agent's coordinates become the screen's.
func (s *Server) ready(ctx context.Context, c *Conn, req *Request, touch bool) (err error) {
	if st, _ := c.Status(); st["hid"] == "off" {
		err = noHID(c)
	} else if req.Shot {
		if err = s.videoState(ctx, c); err == nil && touch {
			if err = c.place(req); err == nil {
				err = c.stale(req)
			}
		}
	}
	if err == nil {
		return nil
	}
	p := *problem(err)
	if !strings.Contains(p.What, "Nothing was sent") {
		p.What += " Nothing was sent."
	}
	return &p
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

func (c *Conn) began() {
	c.mu.Lock()
	c.acting, c.refused = true, false
	c.actBegan, c.typing, c.toldSame = time.Now(), 0, false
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
	return fmt.Sprintf("%d touches in a row changed nothing visible. Don't repeat them. Try one tap on something that surely reacts, such as another row or tab. If that does nothing either, call start_session (it leaves the app): "+
		"it tests whether touches arrive at all and whether the iPad was turned round, and says how to fix it.", misses)
}

// picture puts the settled screen into out, small enough for a model.
func (s *Server) picture(ctx context.Context, c *Conn, out map[string]any) Response {
	img, err := s.frame(ctx, c)
	if err != nil {
		return fail(err)
	}
	pic, r, err := jpeg64(img, shotQuality, shotMax)
	if err != nil {
		return fail(err)
	}
	s.recordShot(img, r.Dx(), r.Dy())
	c.mu.Lock()
	c.shown, c.acting, c.restless = img, false, time.Since(c.changed) < answerQuiet
	if c.pad.contentOnly(img) {
		out["note"] = "CONTENT ONLY: this app shows the mirror just its content (such as an open photo), not the iPad's screen: its buttons are there but not in this picture. " +
			"A touch lands at the same fraction of the iPad's screen as of this picture, so a button at the top right is still at the top right. " +
			"get_recording of the action that opened this often shows the buttons."
	}
	if c.restless {
		out["moving"] = true
	}
	c.mu.Unlock()
	out["picture"], out["width"], out["height"], out["orientation"] = pic, r.Dx(), r.Dy(), c.orientation()
	return ok(out)
}

// zoom is part of the last picture in full detail, not of the screen now: what it shows is where the picture has it.
func (c *Conn) zoom(req Request) Response {
	c.mu.Lock()
	img := c.shown
	c.mu.Unlock()
	if img == nil {
		return fail(&Problem{Code: "no_picture", What: "There is no picture to zoom into yet.", Next: "Take a screenshot first, then use its pixels."})
	}
	pts, err := onScreen(req.Pts, req.Of, img.Bounds())
	if err != nil {
		return fail(err)
	}
	var r image.Rectangle
	if len(pts) == 4 {
		r = image.Rect(int(pts[0]), int(pts[1]), int(pts[2]), int(pts[3])).Intersect(img.Bounds()) // Rect puts the corners in order
	}
	if r.Dx() < 8 || r.Dy() < 8 {
		return fail(&Problem{Code: "bad_request", What: "zoom needs a rectangle inside the picture.", Next: "Give two opposite corners, x1, y1, x2, y2, in pixels of your last picture."})
	}
	part := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(part, part.Bounds(), img, r.Min, draw.Src)
	pic, size, err := jpeg64(part, 90, shotMax)
	if err != nil {
		return fail(err)
	}
	return ok(map[string]any{"picture": pic, "width": size.Dx(), "height": size.Dy()})
}
