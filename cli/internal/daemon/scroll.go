package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"time"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/pointer"
)

// botfingers: reading a long screen in precise swipes, and finding which way a landscape iPad lies.

const (
	captureMost    = 20 // swipes one scroll capture takes at most
	captureDefault = 5
)

// acted: an action just happened, so the next frame waits for the screen to settle (frame).
func (c *Conn) acted() {
	c.mu.Lock()
	c.lastAction = time.Now()
	c.mu.Unlock()
}

// scrollCapture: the screen, then a precise swipe and the screen again, up to req.Count times (default 5), until a
// swipe changes nothing (the end). req.Text "up" goes back toward the top; req.Pts, if given, is the column to
// swipe in (x pixels; default the middle). Every frame is kept in captures/ as JPEG.
func (s *Server) scrollCapture(ctx context.Context, c *Conn, req Request) Response {
	if !c.touchScreen() {
		return fail(pointer.ErrNoTouch)
	}
	n := req.Count
	if n <= 0 {
		n = captureDefault
	}
	n = min(n, captureMost)
	up := req.Text == "up"
	if req.Text != "" && req.Text != "up" && req.Text != "down" {
		return fail(errors.New("direction must be down (toward the end, the default) or up"))
	}
	img, err := s.frame(ctx, c)
	if err != nil {
		return fail(err)
	}
	b := img.Bounds()
	x := 0.5
	if len(req.Pts) > 0 {
		x = req.Pts[0] / float64(b.Dx())
	}
	if x <= 0 || x >= 1 {
		return fail(errors.New("x must be inside the screen"))
	}
	// most of a screen a swipe, the finger well clear of the edges (system gestures)
	y1, y2 := 0.8, 0.3
	if up {
		y1, y2 = y2, y1
	}
	dir := filepath.Join(s.Dir, "captures", time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fail(err)
	}
	var frames []string
	keep := func(img image.Image) error {
		data, _, err := encode(img, "jpeg", 85, 1, 0)
		if err != nil {
			return err
		}
		f := filepath.Join(dir, fmt.Sprintf("%02d.jpg", len(frames)))
		frames = append(frames, f)
		return os.WriteFile(f, data, 0o644)
	}
	if err := keep(img); err != nil {
		return fail(err)
	}
	p, end := c.pointer(s.Dir), false
	var moved []int // how far each swipe took the content, in the small copies' pixels
	for range n {
		c.began()
		err := p.Swipe(ctx, x, y1, x, y2, true)
		c.acted()
		if err != nil {
			return fail(err)
		}
		next, err := s.frame(ctx, c)
		if err != nil {
			return fail(err)
		}
		if !pointer.Changed(img, next, 0.004) {
			end = true
			break
		}
		if err := keep(next); err != nil {
			return fail(err)
		}
		if req.MaxSize > 0 {
			cx, half := int(x*float64(b.Dx())), b.Dx()/10
			if d, diff, found := pointer.VShift(img, next, cx-half, cx+half, b.Dy()/8); found && diff < 8 {
				moved = append(moved, max(d, -d)*min(req.MaxSize, max(b.Dx(), b.Dy()))/max(b.Dx(), b.Dy()))
			}
		}
		img = next
	}
	msg := fmt.Sprintf("%d frames, each about half a screen on from the last", len(frames))
	if req.MaxSize > 0 {
		msg = fmt.Sprintf("%d pictures, each overlapping the last", len(frames))
		if len(moved) == len(frames)-1 && len(moved) > 0 {
			msg += fmt.Sprintf(" (the content moved %v px between them)", moved)
		}
	}
	if end {
		msg += "; the last swipe moved nothing: the end"
		if up {
			msg += " (the top)"
		}
	} else {
		msg += "; not at the end yet: call again to go on"
	}
	out := map[string]any{"message": msg, "frames": frames, "end": end, "width": b.Dx(), "height": b.Dy()}
	if req.MaxSize > 0 { // smaller copies inline (the MCP tool shows them)
		var small []string
		for _, f := range frames {
			im, err := readJPEG(f)
			if err != nil {
				return fail(err)
			}
			data, _, err := encode(im, "jpeg", 80, 1, req.MaxSize)
			if err != nil {
				return fail(err)
			}
			small = append(small, base64.StdEncoding.EncodeToString(data))
		}
		out["images"] = small
	}
	return ok(out)
}

func readJPEG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jpeg.Decode(f)
}

// orient: which way a landscape iPad lies, found by a short precise swipe up the middle of the screen (and back): the
// content follows the finger, so if it went down the touch screen's axes are turned the other way. Kept for later.
func (s *Server) orient(ctx context.Context, c *Conn) Response {
	if !c.touchScreen() {
		return fail(pointer.ErrNoTouch)
	}
	img, err := s.frame(ctx, c)
	if err != nil {
		return fail(err)
	}
	b := img.Bounds()
	if b.Dx() <= b.Dy() {
		return fail(errors.New("the iPad is upright: only a landscape iPad can lie either way"))
	}
	p, was := c.pointer(s.Dir), landscapeTurn()
	x0, x1, top := b.Dx()*3/10, b.Dx()*7/10, b.Dy()/8
	for _, y := range [][2]float64{{0.6, 0.4}, {0.4, 0.6}} { // up, then down (the list may be at its end)
		err := p.Swipe(ctx, 0.5, y[0], 0.5, y[1], true)
		c.acted()
		if err != nil {
			return fail(err)
		}
		next, err := s.frame(ctx, c)
		if err != nil {
			return fail(err)
		}
		d, diff, found := pointer.VShift(img, next, x0, x1, top)
		if !found || diff > 4 || (d > -20 && d < 20) {
			img = next
			continue
		}
		back := p.Swipe(ctx, 0.5, y[1], 0.5, y[0], true) // put it back
		c.acted()
		meant := y[1] < y[0] // the finger went up as it was told
		turn := was
		if (d > 0) != meant {
			turn = 4 - was // 1 <-> 3
		}
		if err := saveLandscape(s.Dir, turn); err != nil {
			return fail(err)
		}
		side := map[int]string{1: "right", 3: "left"}[turn]
		msg := fmt.Sprintf("landscape %s (turn %d): the content moved %d px as the finger did", side, turn, d)
		if turn != was {
			msg = fmt.Sprintf("landscape %s (turn %d): it was set the other way round; touches land right now", side, turn)
		}
		if back != nil {
			msg += "; putting the screen back failed: " + back.Error()
		}
		if os.Getenv("ESP32AGENT_IPAD_LANDSCAPE") != "" {
			msg += "; ESP32AGENT_IPAD_LANDSCAPE is set and still wins: unset it"
		}
		return ok(map[string]any{"message": msg, "turn": turn})
	}
	return fail(errors.New("nothing scrolled under the middle of the screen: open a long list (Settings) and run it again"))
}
