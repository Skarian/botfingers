package daemon

import (
	"context"
	"image"
	"image/color"
	"math"
	"time"
)

// A coarse look at a frame (its brightness at lookW x lookH points), to tell a screen that changed from
// one where only a clock's hand moved. On the iPad's Home Screen the clock widget's second hand changes up to 14
// points of the 12288 (2026-12-21); comparing every pixel, that screen never settled.
const (
	lookW, lookH = 128, 96
	lookMoving   = 24 // points changed: the screen is still moving
	lookChanged  = 12 // points changed over an action: it did something one can see
	lookOther    = 2  // points changed: worth keeping as another frame of a recording
)

// When a screen that was touched is at rest (iPad Air 4 mirrored by UxPlay, 27 actions, 2026-12-21): its answer shows
// 400-900 ms after the touch, what shows sooner is left over from the action before, and an answer can pause for
// 380 ms halfway (a row lights up, then its tick moves).
const (
	answerFirst = 300 * time.Millisecond  // after the action began: no answer shows sooner
	answerLag   = 600 * time.Millisecond  // after it ended: the answer is on its way
	answerLast  = 1100 * time.Millisecond // after it ended: no answer by now is none
	answerQuiet = 450 * time.Millisecond  // without a change: at rest
	answerMost  = 3 * time.Second         // after it ended: show it as it is
	perLetter   = 30 * time.Millisecond   // the board says it is done typing before the letters are out
)

// atRest: whether the screen has answered the action from began to ended and stopped, and whether to stop waiting.
func atRest(now, began, ended, changed time.Time) (rest, stop bool) {
	since := now.Sub(ended)
	wait := answerLast
	if changed.After(began.Add(answerFirst)) {
		wait = answerLag
	}
	rest = since >= wait && now.Sub(changed) >= answerQuiet
	return rest, rest || since >= answerMost
}

// settle waits until the screen is at rest after the last action, or answerMost.
func (c *Conn) settle(ctx context.Context) {
	for {
		c.mu.Lock()
		_, stop := atRest(time.Now(), c.began, c.ended.Add(c.typing), c.changed)
		c.mu.Unlock()
		if stop || sleepCtx(ctx, 30*time.Millisecond) != nil {
			return
		}
	}
}

type look []uint8

func lookAt(img image.Image) look {
	b := img.Bounds()
	out := make(look, 0, lookW*lookH)
	rgba, _ := img.(*image.RGBA)
	for y := range lookH {
		py := b.Min.Y + (2*y+1)*b.Dy()/(2*lookH)
		for x := range lookW {
			px := b.Min.X + (2*x+1)*b.Dx()/(2*lookW)
			var c color.RGBA
			if rgba != nil {
				c = rgba.RGBAAt(px, py)
			} else {
				c = color.RGBAModel.Convert(img.At(px, py)).(color.RGBA)
			}
			out = append(out, uint8((int(c.R)*3+int(c.G)*6+int(c.B))/10))
		}
	}
	return out
}

// diff counts the points that changed clearly (more than JPEG noise).
func (a look) diff(b look) int {
	if len(a) != len(b) {
		return lookW * lookH
	}
	n := 0
	for i := range a {
		if d := int(a[i]) - int(b[i]); d > 24 || d < -24 {
			n++
		}
	}
	return n
}

func brightness(img image.Image, x, y int) int {
	if rgba, ok := img.(*image.RGBA); ok {
		c := rgba.RGBAAt(x, y)
		return (int(c.R)*3 + int(c.G)*6 + int(c.B)) / 10
	}
	c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
	return (int(c.R)*3 + int(c.G)*6 + int(c.B)) / 10
}

// changedAt: whether something changed right under a finger at x, y. A look is too coarse for a ticked box. On 28 taps
// that a look had called dead (2026-12-21), real changes were 4.7 % of these pixels and more, all else 1.7 % at most.
func changedAt(a, b image.Image, x, y float64) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return false
	}
	reach := max(a.Bounds().Dx(), a.Bounds().Dy()) / 64
	r := image.Rect(int(x)-reach, int(y)-reach, int(x)+reach, int(y)+reach).Intersect(a.Bounds())
	n := 0
	for py := r.Min.Y; py < r.Max.Y; py++ {
		for px := r.Min.X; px < r.Max.X; px++ {
			if d := brightness(a, px, py) - brightness(b, px, py); d > 12 || d < -12 {
				n++
			}
		}
	}
	return n*100 > 3*r.Dx()*r.Dy()
}

// didChange: whether a touch, or any other action, did something one can see.
func didChange(before, after image.Image, req Request) bool {
	return lookAt(before).diff(lookAt(after)) > lookChanged ||
		(req.Cmd == "tap" || req.Cmd == "longpress") && len(req.Pts) == 2 && changedAt(before, after, req.Pts[0], req.Pts[1])
}

// sameScreen: not even a small mark differs.
func sameScreen(a, b image.Image) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return false
	}
	return a == b || marks(a, b).Empty()
}

// marks is the part of the screen where a and b differ, empty if they are the same but for noise.
func marks(a, b image.Image) (r image.Rectangle) {
	n := 0
	for y := a.Bounds().Min.Y; y < a.Bounds().Max.Y; y += 4 {
		for x := a.Bounds().Min.X; x < a.Bounds().Max.X; x += 4 {
			if d := brightness(a, x, y) - brightness(b, x, y); d > 12 || d < -12 {
				n++
				r = r.Union(image.Rect(x, y, x+4, y+4))
			}
		}
	}
	if n <= 4 {
		return image.Rectangle{}
	}
	return r
}

// movedOn: whether another screen came under the finger after the agent's last picture was taken. Calendar pauses for
// half a second between closing "Delete this event?" and removing the event: an agent that was shown the pause tapped
// Delete again, and hit another event (2026-12-21). Of 1290 recorded touches this holds back that one only.
func movedOn(shown, now image.Image, x, y float64) bool {
	return changedAt(shown, now, x, y) && lookAt(shown).diff(lookAt(now)) > lookW*lookH/100
}

// scrolled: whether a swipe moved the content, however little.
func scrolled(before, after image.Image) bool {
	if before.Bounds() != after.Bounds() {
		return true
	}
	const grid = 64
	b, n := before.Bounds(), 0
	for y := range grid {
		for x := range grid {
			px, py := b.Min.X+x*b.Dx()/grid, b.Min.Y+y*b.Dy()/grid
			if d := brightness(before, px, py) - brightness(after, px, py); d > 24 || d < -24 {
				n++
			}
		}
	}
	return n*1000 > 4*grid*grid
}

// shift: how far the content between columns x0 and x1, below row y0 (a fixed header above), moved up from a to b, in
// pixels (negative: down), and how well the best shift matches (mean difference of brightness; 0 identical, under
// about 3 a match). ok is false when no shift leaves enough of both frames to compare.
func shift(a, b image.Image, x0, x1, y0 int) (d int, diff float64, ok bool) {
	if a.Bounds() != b.Bounds() {
		return 0, 0, false
	}
	const step = 4 // columns; rows go two at a time
	h, cols := a.Bounds().Dy(), (x1-x0+step-1)/step
	strip := func(img image.Image) []int {
		out, o := make([]int, 0, h*cols), img.Bounds().Min
		for y := range h {
			for x := x0; x < x1; x += step {
				out = append(out, brightness(img, o.X+x, o.Y+y))
			}
		}
		return out
	}
	ga, gb := strip(a), strip(b)
	diff = math.Inf(1)
	for s := -(h - y0 - 120); s <= h-y0-120; s++ { // at least some 120 rows in common
		sum, n := 0, 0
		for y := max(y0, y0+s); y < min(h, h+s); y += 2 {
			ra, rb := ga[y*cols:(y+1)*cols], gb[(y-s)*cols:]
			for x, v := range ra {
				sum += max(v-rb[x], rb[x]-v)
				n++
			}
		}
		if n < cols*60 {
			continue
		}
		if m := float64(sum) / float64(n); m < diff {
			d, diff, ok = s, m, true
		}
	}
	return d, diff, ok
}
