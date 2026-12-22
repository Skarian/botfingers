package daemon

import (
	"context"
	"errors"
	"fmt"
	"image"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/touch"
)

// act does one gesture or key; places are in pixels of the screen.
func (c *Conn) act(ctx context.Context, req Request) error {
	defer c.end()
	h := c.hand
	if req.Cmd != "drag" && h.Held() { // a finger that a drag left down goes up before anything else
		if err := h.Lift(ctx); err != nil {
			return err
		}
	}
	switch req.Cmd {
	case "lift":
		return nil
	case "text":
		return h.Type(ctx, req.Text)
	case "keys":
		if key := strings.ToLower(req.Text); key != "back" || !c.isAndroid() {
			return h.Key(ctx, key)
		}
		return h.Media(ctx, touch.AndroidBack)
	case "home":
		return c.home(ctx)
	}
	f := c.Frame()
	if f == nil {
		return c.noScreen()
	}
	size := touch.Size{W: float64(f.Bounds().Dx()), H: float64(f.Bounds().Dy())}
	pts := make([]touch.Point, len(req.Pts)/2)
	for i := range pts {
		pts[i] = touch.Point{X: req.Pts[2*i] / size.W, Y: req.Pts[2*i+1] / size.H}
	}
	need := 1
	if req.Cmd == "swipe" || req.Cmd == "drag" && !h.Held() {
		need = 2
	}
	if len(req.Pts)%2 != 0 || len(pts) < need {
		return fmt.Errorf("%s needs x, y pairs for %d points or more", req.Cmd, need)
	}
	switch req.Cmd {
	case "tap":
		return h.Tap(ctx, pts[0], req.Count)
	case "longpress":
		d := time.Duration(req.Ms) * time.Millisecond
		if d <= 0 {
			d = time.Second
		}
		return h.LongPress(ctx, pts[0], d)
	case "swipe":
		return h.Swipe(ctx, pts[0], pts[1], req.Fingers, req.Flick, size)
	case "drag":
		return h.Drag(ctx, pts, time.Duration(req.Hold)*time.Millisecond, time.Duration(req.Ms)*time.Millisecond, req.Keep)
	case "pinch":
		return h.Pinch(ctx, pts[0], req.Scale, req.Fingers, req.Ms, size)
	case "rotate":
		return h.Rotate(ctx, pts[0], req.Deg, req.Fingers, req.Ms, size)
	}
	return fmt.Errorf("unknown command %q", req.Cmd)
}

func (c *Conn) home(ctx context.Context) error {
	if c.isAndroid() {
		return c.hand.Media(ctx, touch.AndroidHome)
	}
	return c.hand.Media(ctx, touch.IPadHome)
}

const (
	captureMost    = 20 // swipes one scroll capture takes at most
	captureDefault = 5
)

// scrollCapture reads a long screen: the screen, then a precise swipe and the screen again, up to req.Count times,
// until a swipe changes nothing (the end). req.Text "up" goes back toward the top.
func (c *Conn) scrollCapture(ctx context.Context, req Request, out map[string]any) error {
	n := req.Count
	if n <= 0 {
		n = captureDefault
	}
	y1, y2 := 0.8, 0.3 // half a screen, the finger well clear of the edges (system gestures)
	switch req.Text {
	case "", "down":
	case "up":
		y1, y2 = y2, y1
	default:
		return errors.New("direction must be down (toward the end, the default) or up")
	}
	var pictures []string
	keep := func(img image.Image) error {
		pic, _, err := jpeg64(img, 80, shotMax)
		pictures = append(pictures, pic)
		return err
	}
	img, err := c.settledFrame(ctx)
	if err == nil {
		err = keep(img)
	}
	if err != nil {
		return err
	}
	end := false
	var moved []int // how far each swipe took the content, in the pictures' pixels
	for range min(n, captureMost) {
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		c.begin("")
		if err := c.act(ctx, Request{Cmd: "swipe", Pts: []float64{float64(w) / 2, y1 * float64(h), float64(w) / 2, y2 * float64(h)}}); err != nil {
			return err
		}
		next, err := c.settledFrame(ctx)
		if err != nil {
			return err
		}
		d, diff, found := shift(img, next, w*4/10, w*6/10, h/8)
		found = found && diff < 8
		// at the end a list can still settle by a few pixels
		if end = !scrolled(img, next) || found && max(d, -d) < h/100; end {
			break
		}
		if err := keep(next); err != nil {
			return err
		}
		if found {
			moved = append(moved, max(d, -d)*min(shotMax, max(w, h))/max(w, h))
		}
		img = next
	}
	msg := fmt.Sprintf("%d pictures, each overlapping the last", len(pictures))
	if len(moved) == len(pictures)-1 && len(moved) > 0 {
		msg += fmt.Sprintf(" (the content moved %v px between them)", moved)
	}
	switch {
	case !end:
		msg += "; not at the end yet: call again to go on"
	case req.Text == "up":
		msg += "; the last swipe moved nothing: the end (the top)"
	default:
		msg += "; the last swipe moved nothing: the end"
	}
	out["message"], out["images"] = msg, pictures
	return nil
}
