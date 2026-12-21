package pointer

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// botfingers: the touch screen's gestures go out as one `touch` command each (touch.go).
func TestTouch(t *testing.T) {
	d := &fakeDevice{}
	p := New(d, nil, "")
	p.Sleep = func(context.Context, time.Duration) error { return nil }
	rot, touch := 0, true
	p.Pen = func() (int, bool) { return rot, true }
	p.Touch = func() bool { return touch }
	ctx := context.Background()

	// a flick: one finger, start to end, no rest
	if err := p.Swipe(ctx, 0.5, 0.75, 0.5, 0.25, false); err != nil {
		t.Fatal(err)
	}
	// a precise full-screen swipe: three strokes of a third from the start, each eased to a stop that stands, stirring
	p.Swipe(ctx, 0.5, 0, 0.5, 1, true)
	// landscape: turned to the natural orientation like the pen's taps
	rot = 1
	p.Tap(ctx, 0, 0, false, false, 1)
	rot = 0
	// a pinch out of two fingers on a square screen: 45 and 225 degrees, from a quarter of the radius to all of it
	p.Pinch(ctx, 0.5, 0.5, 4, 0, 400, 1000, 1000)
	want := []string{
		"touch 150 1 16384 24575 16384 8192",
		"touch 407 1 16384 0 16384 175 16384 1131 16384 3006 16384 5461 16384 7916 16384 9792 16384 10747 " +
			"16384 10922 16384 10873 16384 10922 16384 10873 16384 10922 16384 10873 16384 10922",
		"touch 407 1 16384 0 16384 175 16384 1131 16384 3006 16384 5461 16384 7916 16384 9792 16384 10747 " +
			"16384 10922 16384 10873 16384 10922 16384 10873 16384 10922 16384 10873 16384 10922",
		"touch 407 1 16384 0 16384 175 16384 1131 16384 3006 16384 5461 16384 7916 16384 9792 16384 10747 " +
			"16384 10922 16384 10873 16384 10922 16384 10873 16384 10922 16384 10873 16384 10922",
		"abs 32767 0", "click",
		"touch 600 2 17832 17832 14935 14935 17869 17869 14898 14898 18083 18083 14684 14684 18540 18540 " +
			"14227 14227 19211 19211 13556 13556 20004 20004 12763 12763 20797 20797 11970 11970 21467 21467 " +
			"11300 11300 21924 21924 10843 10843 22139 22139 10628 10628 22176 22176 10591 10591 22141 22141 " +
			"10626 10626 22176 22176 10591 10591 22141 22141 10626 10626 22176 22176 10591 10591 22176 22176 " +
			"10591 10591",
	}
	if got := strings.Join(d.sent, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}

	d.sent = nil
	if err := p.Rotate(ctx, 0.5, 0.5, 90, 2, 0, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	if f := strings.Fields(d.sent[0]); f[0] != "touch" || f[2] != "2" || (len(f)-3)/4 != 8 { // 6 points on the arc (5 chords) + a stop of 2
		t.Fatalf("rotate: %s", d.sent[0])
	}
	if err := p.MultiSwipe(ctx, 0.5, 0.8, 0.5, 0.2, 3, false, 1000, 1000); !errors.Is(err, ErrThreeFingers) {
		t.Fatalf("three fingers: %v", err)
	}
	d.sent = nil
	p.MultiSwipe(ctx, 0.5, 0.8, 0.5, 0.2, 2, false, 1000, 1000) // side by side across a vertical stroke
	if f := strings.Fields(d.sent[0]); f[2] != "2" || f[4] != f[6] || f[3] == f[5] {
		t.Fatalf("two-finger swipe: %s", d.sent[0])
	}
	touch = false
	if err := p.Pinch(ctx, 0.5, 0.5, 2, 2, 0, 100, 100); !errors.Is(err, ErrNoTouch) {
		t.Fatalf("no touch screen: %v", err)
	}
}
