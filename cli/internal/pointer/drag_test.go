package pointer

import (
	"context"
	"image"
	"image/color"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// botfingers: a drag is one press held by the board's timer, moves, a stop that stirs, and a release.
func TestFingerDrag(t *testing.T) {
	d := &fakeDevice{}
	p := New(d, nil, "")
	p.Sleep = func(context.Context, time.Duration) error { return nil }
	p.Pen = func() (int, bool) { return 0, true }
	p.Touch = func() bool { return true }
	if err := p.FingerDrag(context.Background(), []Point{{0.5, 0.8}, {0.5, 0.5}, {0.8, 0.5}}, 800*time.Millisecond,
		300*time.Millisecond, false); err != nil {
		t.Fatal(err)
	}
	s := d.sent
	if s[0] != "abs 16384 26214 1000" || s[1] != "press_for 6900" || s[len(s)-1] != "release" {
		t.Fatalf("drag: %q", s)
	}
	if s[len(s)-2] != "abs 26214 16384 1000" || s[len(s)-3] == s[len(s)-2] { // the end, after a pixel back
		t.Fatalf("drag end: %q", s[len(s)-3:])
	}
	if n := len(s) - 3 - 8; n != 10 { // 300 ms in steps of 30, then 800 ms of jiggling in steps of 100
		t.Fatalf("drag moves: %d", n)
	}
	if got := along([]Point{{0, 0}, {0, 1}, {1, 1}}, 1.5); got != (Point{0.5, 1}) {
		t.Fatalf("along: %v", got)
	}
	// keep: the finger stays down; the next drag goes on from there, then Lift lets go
	d.sent = nil
	p.FingerDrag(context.Background(), []Point{{0.5, 0.5}, {0.5, 0.25}}, 0, 300*time.Millisecond, true)
	if !p.Held() || d.sent[len(d.sent)-1] == "release" || d.sent[1] != "press_for 30300" {
		t.Fatalf("keep: %q", d.sent)
	}
	d.sent = nil
	p.FingerDrag(context.Background(), []Point{{0.25, 0.25}}, 0, 300*time.Millisecond, false)
	if p.Held() || d.sent[0] != "press_for 5900" || d.sent[len(d.sent)-2] != "abs 8192 8192 1000" ||
		d.sent[len(d.sent)-1] != "release" {
		t.Fatalf("go on: %q", d.sent)
	}
	if p.Lift(context.Background()); len(d.sent) == 0 || d.sent[len(d.sent)-1] != "release" {
		t.Fatal("lift")
	}
	p.Touch = func() bool { return false }
	if err := p.FingerDrag(context.Background(), []Point{{0, 0}, {1, 1}}, 0, 0, false); err != ErrNoTouch {
		t.Fatalf("no touch screen: %v", err)
	}
	d.sent = nil
	p.Touch = func() bool { return true }
	p.LongPress(context.Background(), 0.5, 0.5, 8*time.Second) // past the board's 5 s idle lift
	if strings.Join(d.sent, ";") != "abs 16384 16384;press_for 13000;release" {
		t.Fatalf("long press: %q", d.sent)
	}
}

func TestVShift(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	rows := make([]uint8, 1400)
	for i := range rows {
		rows[i] = uint8(r.Intn(256))
	}
	page := func(top int) image.Image { // rows of a long page from top, under a fixed header
		img := image.NewGray(image.Rect(0, 0, 200, 600))
		for y := 0; y < 600; y++ {
			for x := 0; x < 200; x++ {
				v := rows[top+y]
				if y < 50 {
					v = 30
				}
				img.SetGray(x, y, color.Gray{v ^ uint8(x/40)})
			}
		}
		return img
	}
	for _, c := range []struct{ from, to int }{{0, 137}, {300, 40}, {200, 200}} {
		d, diff, ok := VShift(page(c.from), page(c.to), 0, 200, 50)
		if !ok || d != c.to-c.from || diff != 0 {
			t.Fatalf("%v: shift %d (diff %.2f, %v)", c, d, diff, ok)
		}
	}
}
