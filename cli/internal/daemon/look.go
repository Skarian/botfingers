package daemon

import (
	"context"
	"image"
	"image/color"
	"time"
)

// botfingers: a coarse look at a frame (its brightness at lookW x lookH points), to tell a screen that changed from
// one where only a clock's hand moved. On the iPad's Home Screen the clock widget's second hand changes up to 14
// points of the 12288 (2026-12-21); comparing every pixel, that screen never settled.
const (
	lookW, lookH = 128, 96
	lookMoving   = 24 // points changed: the screen is still moving
	lookChanged  = 12 // points changed over an action: it did something one can see
	lookOther    = 2  // points changed: worth keeping as another frame of a recording
)

// settledIPad waits until the screen has answered the last action and come to rest. An answer can take a while to
// begin (going Home, some 600 ms, 2026-12-21), so a screen that did nothing yet gets a second.
func (c *Conn) settledIPad(ctx context.Context) {
	const (
		quiet    = 300 * time.Millisecond
		noAnswer = time.Second
		most     = 2 * time.Second
	)
	c.mu.Lock()
	began := c.actBegan
	c.mu.Unlock()
	for start := time.Now(); time.Since(start) < most; {
		_, _, changed, _ := c.times()
		if changed.After(began) && time.Since(changed) >= quiet || time.Since(start) >= noAnswer && time.Since(changed) >= quiet {
			return
		}
		if sleepCtx(ctx, 50*time.Millisecond) != nil {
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
