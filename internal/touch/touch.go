// Package touch turns gestures and typing into commands for the board, which is the iPad's Bluetooth touch screen and
// keyboard. Places are fractions of the screen as it looks (0..1 from its top left).
package touch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Point is a place on the screen, in fractions of its width and height.
type Point struct{ X, Y float64 }

// Hand is the fingers and the keyboard on one iPad.
type Hand struct {
	Send  func(ctx context.Context, line string) error // one command to the board
	Turn  func() int                                   // quarter turns of the screen from the iPad's portrait
	Fit   func(Point) Point                            // where the touch screen has a place of the screen; nil: the same
	Sleep func(ctx context.Context, d time.Duration) error

	held *Point // where a drag left the finger down, nil: up
}

func New(send func(context.Context, string) error, turn func() int) *Hand {
	return &Hand{Send: send, Turn: turn, Sleep: sleep}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (h *Hand) send(ctx context.Context, format string, a ...any) error {
	return h.Send(ctx, fmt.Sprintf(format, a...))
}

const full = 32767 // the touch screen's far edge

// place is a point in the touch screen's own coordinates: iPadOS keeps its axes on the portrait display, so a point on
// a turned screen is turned back first.
func (h *Hand) place(p Point) (x, y int) {
	if h.Fit != nil {
		p = h.Fit(p)
	}
	switch h.Turn() & 3 {
	case 1:
		p = Point{1 - p.Y, p.X}
	case 2:
		p = Point{1 - p.X, 1 - p.Y}
	case 3:
		p = Point{p.Y, 1 - p.X}
	}
	scale := func(f float64) int { return int(math.Round(math.Min(math.Max(f, 0), 1) * full)) }
	return scale(p.X), scale(p.Y)
}

// tapGap: stay still after a tap, so that iPadOS sees it finished.
const tapGap = 150 * time.Millisecond

// Tap touches p count times (at least once): 2 is a double tap.
func (h *Hand) Tap(ctx context.Context, p Point, count int) error {
	x, y := h.place(p)
	if err := h.send(ctx, "abs %d %d", x, y); err != nil {
		return err
	}
	for range max(count, 1) {
		if err := h.send(ctx, "click"); err != nil {
			return err
		}
	}
	return h.Sleep(ctx, tapGap)
}

// LongPress holds p for d. The press is a timed one: the board lifts any other idle finger after 5 s.
func (h *Hand) LongPress(ctx context.Context, p Point, d time.Duration) error {
	x, y := h.place(p)
	if err := h.send(ctx, "abs %d %d", x, y); err != nil {
		return err
	}
	if err := h.send(ctx, "press_for %d", (d + 5*time.Second).Milliseconds()); err != nil {
		return err
	}
	err := h.Sleep(ctx, d)
	if rerr := h.send(context.WithoutCancel(ctx), "release"); err == nil {
		err = rerr
	}
	return err
}

// The board's `touch MS N` takes keyframes of N points: N fingers go down at the first, move through the rest over MS
// and lift.
const (
	touchFingers = 5
	touchLine    = 480 // the board takes a command of up to 512 bytes
	touchFrames  = 16  // the board's keyframe limit
)

// maxFrames: as many keyframes of n points as fit the board's line and limit.
func maxFrames(n int) int { return min(touchFrames, touchLine/(n*12)) }

// touchSend: N fingers through the keyframes (each one point per finger, screen fractions) over ms.
func (h *Hand) touchSend(ctx context.Context, ms int, frames [][]Point) error {
	var b strings.Builder
	fmt.Fprintf(&b, "touch %d %d", ms, len(frames[0]))
	for _, f := range frames {
		for _, pt := range f {
			x, y := h.place(pt)
			fmt.Fprintf(&b, " %d %d", x, y)
		}
	}
	return h.send(ctx, "%s", b.String())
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
func (h *Hand) touchStroke(ctx context.Context, frames [][]Point, moveMs int, rest bool) error {
	if !rest {
		return h.touchSend(ctx, moveMs, frames)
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
	return h.touchSend(ctx, moveMs*(moving+stand)/moving, frames)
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
func (h *Hand) touchSwipe(ctx context.Context, start, end []Point, flick bool) error {
	dx, dy := end[0].X-start[0].X, end[0].Y-start[0].Y
	if flick {
		return h.touchStroke(ctx, [][]Point{start, end}, strokeMs(math.Hypot(dx, dy), true), false)
	}
	k := max(1, int(math.Ceil(math.Max(math.Abs(dx), math.Abs(dy))/strokeMax-1e-9)))
	to := make([]Point, len(start))
	for f := range start {
		to[f] = Point{start[f].X + (end[f].X-start[f].X)/float64(k), start[f].Y + (end[f].Y-start[f].Y)/float64(k)}
	}
	for i := range k {
		if i > 0 {
			if err := h.Sleep(ctx, strokeGap*time.Millisecond); err != nil {
				return err
			}
		}
		if err := h.touchStroke(ctx, [][]Point{start, to}, strokeMs(math.Hypot(dx, dy)/float64(k), false), true); err != nil {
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

// With Zoom on, iPadOS keeps an exact three-finger touch for Zoom itself.
var errThreeFingers = errors.New("three fingers are Zoom's own gesture on the iPad: use 1, 2, 4 or 5")

// fingersCheck: a count the touch screen takes as a gesture of its own.
func fingersCheck(n int) error {
	switch {
	case n == 3:
		return errThreeFingers
	case n < 1 || n > touchFingers:
		return fmt.Errorf("fingers must be 1-%d", touchFingers)
	}
	return nil
}

// Size is the screen in pixels, to space several fingers evenly on it.
type Size struct{ W, H float64 }

func (s Size) short() float64 { return math.Min(s.W, s.H) }

// Swipe goes from a to b: precisely, or as a flick that lets go while moving. n fingers (0: one) go side by side: two
// pan a map or tilt it, four or five switch apps on an iPad.
func (h *Hand) Swipe(ctx context.Context, a, b Point, n int, flick bool, screen Size) error {
	n = max(n, 1)
	if err := fingersCheck(n); err != nil {
		return err
	}
	if n == 1 {
		return h.touchSwipe(ctx, []Point{a}, []Point{b}, flick)
	}
	dx, dy := (b.X-a.X)*screen.W, (b.Y-a.Y)*screen.H
	l := math.Hypot(dx, dy)
	if l == 0 {
		return errors.New("a swipe needs two different points")
	}
	gap := 0.07 * screen.short() // pixels between fingers, across the stroke
	px, py := -dy/l*gap/screen.W, dx/l*gap/screen.H
	start, end := make([]Point, n), make([]Point, n)
	for i := range n {
		o := float64(i) - float64(n-1)/2
		start[i] = Point{a.X + o*px, a.Y + o*py}
		end[i] = Point{b.X + o*px, b.Y + o*py}
	}
	return h.touchSwipe(ctx, start, end, flick)
}

// ring: n fingers evenly round c at radius r (pixels), the first at angle a (degrees, clockwise from the right as the
// screen looks).
func ring(c Point, r, a float64, n int, screen Size) []Point {
	pts := make([]Point, n)
	for i := range n {
		t := (a + 360*float64(i)/float64(n)) * math.Pi / 180
		pts[i] = Point{c.X + r*math.Cos(t)/screen.W, c.Y + r*math.Sin(t)/screen.H}
	}
	return pts
}

// Pinch: n fingers (2 by default) round c move apart (scale > 1: zoom in) or together (scale < 1) over ms.
func (h *Hand) Pinch(ctx context.Context, c Point, scale float64, n, ms int, screen Size) error {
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
	big := 0.25 * screen.short()
	r0, r1 := big/scale, big
	if scale < 1 {
		r0, r1 = big, big*scale
	}
	least := 0.03 * screen.short()
	r0, r1 = math.Max(r0, least), math.Max(r1, least)
	return h.touchStroke(ctx, [][]Point{ring(c, r0, 45, n, screen), ring(c, r1, 45, n, screen)}, ms, true)
}

// Rotate: n fingers (2 by default) round c turn deg degrees (clockwise as the screen looks) over ms.
func (h *Hand) Rotate(ctx context.Context, c Point, deg float64, n, ms int, screen Size) error {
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
	r := 0.15 * screen.short()
	k := min(maxFrames(n)-1, int(math.Ceil(math.Abs(deg)/20))+1) // the arc in chords of 20 degrees or less
	frames := make([][]Point, k)
	for i := range k {
		frames[i] = ring(c, r, 45+deg*float64(i)/float64(k-1), n, screen)
	}
	return h.touchStroke(ctx, frames, ms, true)
}

// dragStep: how often a drag moves the finger on (the board answers each move over Bluetooth, so about this).
const dragStep = 30 * time.Millisecond

// along: the point d along the path (screen fractions).
func along(pts []Point, d float64) Point {
	for i := 1; i < len(pts); i++ {
		l := math.Hypot(pts[i].X-pts[i-1].X, pts[i].Y-pts[i-1].Y)
		if d <= l && l > 0 {
			t := d / l
			return Point{pts[i-1].X + (pts[i].X-pts[i-1].X)*t, pts[i-1].Y + (pts[i].Y-pts[i-1].Y)*t}
		}
		d -= l
	}
	return pts[len(pts)-1]
}

// Drag: one finger down at pts[0], still for hold (a long press first picks a thing up, for drag and drop),
// then along pts in one unbroken stroke over move (0: by its length), then it stops, stirring, and lifts. After a
// hold it waits there, jiggling a few pixels, as long as it held (0.6 s at least), so what it carries can land (a
// Home Screen makes room first). keep leaves the finger down there instead (the board lets go by itself after
// keepMost), so a screenshot can show where the thing would land: a next Drag goes on from there (its path
// after the finger's point) and Lift lets go. Unlike Swipe it never lifts on the way: sliders, scrubbing, moving
// things. The finger moves by `abs` while a timed press holds it down (`press_for`: no keyframe limit).
func (h *Hand) Drag(ctx context.Context, pts []Point, hold, move time.Duration, keep bool) error {
	held := h.held
	if held != nil {
		pts, hold = append([]Point{*held}, pts...), 0
	}
	l := pathLen(pts)
	if len(pts) < 2 || l == 0 {
		return errors.New("a drag needs two different points or more")
	}
	if move <= 0 {
		move = time.Duration(math.Min(math.Max(l*1500, 300), 3000)) * time.Millisecond
	}
	stop := stopMs * time.Millisecond
	if hold > 0 || held != nil {
		stop = max(hold, 600*time.Millisecond)
	}
	total := hold + move + stop + 5*time.Second // the board lets go by itself after this
	if keep {
		total = min(hold+move+keepMost, 60*time.Second)
	}
	if total > 60*time.Second {
		return errors.New("a drag holds and moves for 55 s at most")
	}
	at := func(pt Point) error { // the board glides there in steps of up to 1000 (of 32767) a report
		x, y := h.place(pt)
		return h.send(ctx, "abs %d %d 1000", x, y)
	}
	h.held = nil
	if held == nil {
		if err := at(pts[0]); err != nil {
			return err
		}
	}
	if err := h.send(ctx, "press_for %d", total.Milliseconds()); err != nil { // also renews a held finger's time
		return err
	}
	err := func() error {
		if err := h.Sleep(ctx, hold); err != nil {
			return err
		}
		start, steps := time.Now(), max(2, int(move/dragStep))
		for i := 1; i <= steps; i++ {
			t := float64(i) / float64(steps)
			if err := at(along(pts, l*t*t*t*(t*(6*t-15)+10))); err != nil {
				return err
			}
			if err := h.Sleep(ctx, max(0, move*time.Duration(i)/time.Duration(steps)-time.Since(start))); err != nil {
				return err
			}
		}
		// it stops: stirs back and forth (a pixel; after a hold, a few, as a hand holding a thing does), ending still
		end, n, back := pts[len(pts)-1], 2, along(pts, l-wobble)
		if stop > stopMs*time.Millisecond {
			n, back = int(stop/(100*time.Millisecond)), along(pts, l-3*wobble)
		}
		for i := range n {
			pt := end
			if i%2 == 0 && i < n-1 {
				pt = back
			}
			if err := at(pt); err != nil {
				return err
			}
			if err := h.Sleep(ctx, stop/time.Duration(n)); err != nil {
				return err
			}
		}
		return nil
	}()
	if err == nil && keep {
		end := pts[len(pts)-1]
		h.held = &end
		return nil
	}
	if rerr := h.send(context.WithoutCancel(ctx), "release"); err == nil {
		err = rerr
	}
	return err
}

// keepMost: how long a finger a drag left down stays down without another drag or a lift.
const keepMost = 55 * time.Second

// Held: a drag left the finger down.
func (h *Hand) Held() bool { return h.held != nil }

// Lift: lets go of a finger a drag left down (nothing if none).
func (h *Hand) Lift(ctx context.Context) error {
	if h.held == nil {
		return nil
	}
	h.held = nil
	return h.send(context.WithoutCancel(ctx), "release")
}
