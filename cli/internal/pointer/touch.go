package pointer

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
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

const (
	stopMs    = 170    // how long fingers stand still, stirring, before they lift from a precise stroke
	wobble    = 0.0015 // how far (screen fraction, about a pixel) a standing finger stirs back
	strokeMax = 0.35   // the longest precise stroke (screen fraction, either axis); a longer swipe takes several
	strokeGap = 200    // ms between the strokes of a long precise swipe
)

// touchStroke: frames of moving fingers; a precise one (rest) then stands still before it lifts, as a finger that
// means to stop a list there does. On lift iOS carries a list on at the speed it last saw the finger move: a finger
// that stops before it lifts stops the list. A still finger here sends the same point again, which iOS seems not to
// count as a stop (the speed of the last movement stood): a real finger stirs as it stands, so these stir back and
// forth by a pixel. A straight stroke also eases in and out. The board gives every segment the same time.
// iPad Air 4, 2026-12-21, Settings list, 250 ms strokes, a 170 ms stop: 200 px moved it 187 px 8 times in 8, two of
// 250 px 474 px 4 in 4 (the touch slop costs some 13 px a stroke); with a 40 ms stop one in three flew on, a 200 px
// stroke 620 px.
func (p *Pointer) touchStroke(ctx context.Context, frames [][]Point, moveMs int, rest bool) error {
	if !rest {
		return p.touchSend(ctx, moveMs, frames)
	}
	room := maxFrames(len(frames[0]))
	if m := max(2, (room-1)*moveMs/(moveMs+stopMs)); len(frames) == 2 {
		a, b := frames[0], frames[1]
		frames = make([][]Point, m+1)
		for i := range frames {
			t := float64(i) / float64(m)
			t = t * t * t * (t*(6*t-15) + 10) // smootherstep: no speed, and hardly any just before, at either end
			frames[i] = make([]Point, len(a))
			for f := range a {
				frames[i][f] = Point{a[f].X + (b[f].X-a[f].X)*t, a[f].Y + (b[f].Y-a[f].Y)*t}
			}
		}
	}
	moving := len(frames) - 1
	stand := max(1, min(room-len(frames), int(math.Ceil(stopMs*float64(moving)/float64(moveMs)))))
	end, back := frames[moving], make([]Point, len(frames[moving]))
	for f, e := range end { // a pixel back the way the finger came
		back[f] = e
		if d := math.Hypot(frames[0][f].X-e.X, frames[0][f].Y-e.Y); d > 0 {
			back[f] = Point{e.X + (frames[0][f].X-e.X)/d*wobble, e.Y + (frames[0][f].Y-e.Y)/d*wobble}
		}
	}
	for i := range stand {
		if i%2 == 0 && i < stand-1 {
			frames = append(frames, back)
		} else {
			frames = append(frames, end)
		}
	}
	return p.touchSend(ctx, moveMs*(moving+stand)/moving, frames)
}

// strokeMs: how long a stroke of length d (screen fractions) moves: a flick, or a precise stroke.
func strokeMs(d float64, flick bool) int {
	if flick {
		return int(math.Min(math.Max(d*300, 80), 250))
	}
	return int(math.Min(math.Max(d*700, 180), 250))
}

// touchSwipe: fingers from start to end. A flick is one quick stroke that lets go moving (a list flies on: for
// big moves). A precise swipe moves a little and stops, as a finger does: one longer than strokeMax goes as several
// equal strokes, each from start again.
func (p *Pointer) touchSwipe(ctx context.Context, start, end []Point, hold bool) error {
	dx, dy := end[0].X-start[0].X, end[0].Y-start[0].Y
	if !hold {
		return p.touchStroke(ctx, [][]Point{start, end}, strokeMs(math.Hypot(dx, dy), true), false)
	}
	k := max(1, int(math.Ceil(math.Max(math.Abs(dx), math.Abs(dy))/strokeMax-1e-9)))
	to := make([]Point, len(start))
	for f := range start {
		to[f] = Point{start[f].X + (end[f].X-start[f].X)/float64(k), start[f].Y + (end[f].Y-start[f].Y)/float64(k)}
	}
	for i := range k {
		if i > 0 {
			if err := p.Sleep(ctx, strokeGap*time.Millisecond); err != nil {
				return err
			}
		}
		if err := p.touchStroke(ctx, [][]Point{start, to}, strokeMs(math.Hypot(dx, dy)/float64(k), false), true); err != nil {
			return err
		}
	}
	return nil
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
	if len(pts) == 2 {
		return p.touchSwipe(ctx, pts[:1], pts[1:], hold)
	}
	if most := maxFrames(1) - 4; len(pts) > most { // room for the stop
		pts = append(pts[:most-1], pts[len(pts)-1])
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
	return p.touchSwipe(ctx, start, end, hold)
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
