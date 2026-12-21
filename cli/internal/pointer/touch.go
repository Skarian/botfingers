package pointer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// botfingers: the board's Bluetooth touch screen (`ptrmode touch`, hardware/hid_bridge/hid_bridge.ino touchCommand).
// `touch MS N` then keyframes of N points: N fingers go down at the first, move through the rest over MS and lift.
// Points go out like the pen's (abs.go): 0-32767 in the display's natural orientation.

var ErrNoTouch = errors.New("this needs the board's touch screen: botfingers device send ptrmode touch " +
	"(the board restarts; then pair it again on the iPad, with Settings > Accessibility > Zoom on)")

// ErrThreeFingers: with Zoom on, iPadOS keeps an exact three-finger touch for Zoom itself.
var ErrThreeFingers = errors.New("three fingers are Zoom's own gesture on the iPad: use 1, 2, 4 or 5")

const (
	touchFingers = 5
	touchLine    = 480 // the board takes a command of up to 512 bytes
	touchFrames  = 16  // the board's keyframe limit
)

func (p *Pointer) touchOn() bool { return p.Touch != nil && p.Touch() }

// maxFrames: as many keyframes of n points as fit the board's line and limit.
func maxFrames(n int) int { return min(touchFrames, touchLine/(n*12)) }

// touchSend: N fingers through the keyframes (each one point per finger, screen fractions) over ms.
func (p *Pointer) touchSend(ctx context.Context, ms int, frames [][]Point) error {
	rot, _ := p.pen()
	var b strings.Builder
	fmt.Fprintf(&b, "touch %d %d", ms, len(frames[0]))
	for _, f := range frames {
		for _, pt := range f {
			fmt.Fprintf(&b, " %d %d", absX(pt.X, pt.Y, rot), absY(pt.X, pt.Y, rot))
		}
	}
	p.Seen, p.Miss = false, 0
	return p.send(ctx, "%s", b.String())
}

const restMs = 250 // the longest segment of a stroke that rests at its end, and so about the rest

// touchStroke: frames of moving fingers, then (rest) a pause at the end before they lift, so a list stops there
// instead of flying on. The board gives every segment the same time, and the pause is one more segment: a straight
// stroke is cut into segments of up to restMs first.
func (p *Pointer) touchStroke(ctx context.Context, frames [][]Point, moveMs int, rest bool) error {
	if rest {
		if m := min((moveMs+restMs-1)/restMs, maxFrames(len(frames[0]))-2); len(frames) == 2 && m > 1 {
			a, b := frames[0], frames[1]
			frames = make([][]Point, m+1)
			for i := range frames {
				t := float64(i) / float64(m)
				frames[i] = make([]Point, len(a))
				for f := range a {
					frames[i][f] = Point{a[f].X + (b[f].X-a[f].X)*t, a[f].Y + (b[f].Y-a[f].Y)*t}
				}
			}
		}
		frames = append(frames, frames[len(frames)-1])
		moveMs += moveMs / (len(frames) - 2)
	}
	return p.touchSend(ctx, moveMs, frames)
}

// strokeMs: how long a stroke of length d (screen fractions) takes: a calm drag, or a flick.
func strokeMs(d float64, flick bool) int {
	if flick {
		return int(math.Min(math.Max(d*300, 80), 250))
	}
	return int(math.Min(math.Max(d*700, 150), 900))
}

func pathLen(pts []Point) float64 {
	d := 0.0
	for i := 1; i < len(pts); i++ {
		d += math.Hypot(pts[i].X-pts[i-1].X, pts[i].Y-pts[i-1].Y)
	}
	return d
}

// touchDrag: one finger along pts (Drag and Swipe on the touch screen).
func (p *Pointer) touchDrag(ctx context.Context, pts []Point, hold bool) error {
	if len(pts) > maxFrames(1)-1 {
		pts = append(pts[:maxFrames(1)-2], pts[len(pts)-1])
	}
	frames := make([][]Point, len(pts))
	for i, pt := range pts {
		frames[i] = []Point{pt}
	}
	if len(frames) == 1 {
		frames = append(frames, frames[0])
	}
	return p.touchStroke(ctx, frames, strokeMs(pathLen(pts), !hold), hold)
}

// fingersCheck: a count the touch screen takes as a gesture of its own.
func fingersCheck(n int) error {
	switch {
	case n == 3:
		return ErrThreeFingers
	case n < 1 || n > touchFingers:
		return fmt.Errorf("fingers must be 1-%d", touchFingers)
	}
	return nil
}

// MultiSwipe: n fingers side by side (w, h: the screen in pixels, so they are spaced evenly) from x1, y1 to x2, y2.
// Two fingers pan a map or tilt it; four or five switch apps on an iPad.
func (p *Pointer) MultiSwipe(ctx context.Context, x1, y1, x2, y2 float64, n int, hold bool, w, h float64) error {
	if !p.touchOn() {
		return ErrNoTouch
	}
	if err := fingersCheck(n); err != nil {
		return err
	}
	if n == 1 {
		return p.touchDrag(ctx, []Point{{x1, y1}, {x2, y2}}, hold)
	}
	dx, dy := (x2-x1)*w, (y2-y1)*h
	l := math.Hypot(dx, dy)
	if l == 0 {
		return errors.New("a swipe needs two different points")
	}
	gap := 0.07 * math.Min(w, h) // pixels between fingers, across the stroke
	px, py := -dy/l*gap/w, dx/l*gap/h
	start, end := make([]Point, n), make([]Point, n)
	for i := range n {
		o := float64(i) - float64(n-1)/2
		start[i] = Point{x1 + o*px, y1 + o*py}
		end[i] = Point{x2 + o*px, y2 + o*py}
	}
	return p.touchStroke(ctx, [][]Point{start, end}, strokeMs(math.Hypot(x2-x1, y2-y1), !hold), hold)
}

// ring: n fingers evenly round x, y (fractions) at radius r (pixels; w, h the screen's), the first at angle a
// (degrees, clockwise from the right as the screen looks).
func ring(x, y, r, a float64, n int, w, h float64) []Point {
	pts := make([]Point, n)
	for i := range n {
		t := (a + 360*float64(i)/float64(n)) * math.Pi / 180
		pts[i] = Point{x + r*math.Cos(t)/w, y + r*math.Sin(t)/h}
	}
	return pts
}

// Pinch: n fingers (2 by default) round x, y move apart (scale > 1: zoom in) or together (scale < 1) over ms.
func (p *Pointer) Pinch(ctx context.Context, x, y, scale float64, n, ms int, w, h float64) error {
	if !p.touchOn() {
		return ErrNoTouch
	}
	if n == 0 {
		n = 2
	}
	if err := fingersCheck(n); err != nil {
		return err
	}
	if n < 2 || scale <= 0 || scale == 1 {
		return errors.New("a pinch needs 2, 4 or 5 fingers and a scale other than 1 (above 1 zooms in)")
	}
	if ms <= 0 {
		ms = 400
	}
	big := 0.25 * math.Min(w, h)
	r0, r1 := big/scale, big
	if scale < 1 {
		r0, r1 = big, big*scale
	}
	least := 0.03 * math.Min(w, h)
	r0, r1 = math.Max(r0, least), math.Max(r1, least)
	return p.touchStroke(ctx, [][]Point{ring(x, y, r0, 45, n, w, h), ring(x, y, r1, 45, n, w, h)}, ms, true)
}

// Rotate: n fingers (2 by default) round x, y turn deg degrees (clockwise as the screen looks) over ms.
func (p *Pointer) Rotate(ctx context.Context, x, y, deg float64, n, ms int, w, h float64) error {
	if !p.touchOn() {
		return ErrNoTouch
	}
	if n == 0 {
		n = 2
	}
	if err := fingersCheck(n); err != nil {
		return err
	}
	if n < 2 || deg == 0 || math.Abs(deg) > 360 {
		return errors.New("a rotation needs 2, 4 or 5 fingers and an angle of up to 360 degrees")
	}
	if ms <= 0 {
		ms = 600
	}
	r := 0.15 * math.Min(w, h)
	k := min(maxFrames(n)-1, int(math.Ceil(math.Abs(deg)/20))+1) // the arc in chords of 20 degrees or less
	frames := make([][]Point, k)
	for i := range k {
		frames[i] = ring(x, y, r, 45+deg*float64(i)/float64(k-1), n, w, h)
	}
	return p.touchStroke(ctx, frames, ms, true)
}
