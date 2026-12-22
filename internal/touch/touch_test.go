package touch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// testHand keeps what it sends; turn is the screen's.
func testHand() (h *Hand, sent *[]string, turn *int) {
	sent, turn = new([]string), new(int)
	h = New(func(_ context.Context, line string) error { *sent = append(*sent, line); return nil }, func() int { return *turn })
	h.Sleep = func(context.Context, time.Duration) error { return nil }
	return h, sent, turn
}

var (
	ctx    = context.Background()
	square = Size{1000, 1000}
	middle = Point{0.5, 0.5}
)

// A gesture goes out as one `touch` command.
func TestTouch(t *testing.T) {
	h, sent, turn := testHand()
	// a flick: one finger, start to end, no rest
	if err := h.Swipe(ctx, Point{0.5, 0.75}, Point{0.5, 0.25}, 1, true, square); err != nil {
		t.Fatal(err)
	}
	// a precise full-screen swipe: three strokes of a third from the start, each eased to a stop that stands, stirring
	h.Swipe(ctx, Point{0.5, 0}, Point{0.5, 1}, 0, false, square)
	// landscape: turned back to the iPad's portrait
	*turn = 1
	h.Tap(ctx, Point{0, 0}, 1)
	*turn = 0
	// a pinch out of two fingers on a square screen: 45 and 225 degrees, from a quarter of the radius to all of it
	h.Pinch(ctx, middle, 4, 0, 400, square)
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
	if got := strings.Join(*sent, "\n"); got != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}

	*sent = nil
	if err := h.Rotate(ctx, middle, 90, 2, 0, square); err != nil {
		t.Fatal(err)
	}
	if f := strings.Fields((*sent)[0]); f[0] != "touch" || f[2] != "2" || (len(f)-3)/4 != 8 { // 6 points on the arc (5 chords) + a stop of 2
		t.Fatalf("rotate: %s", (*sent)[0])
	}
	if err := h.Swipe(ctx, Point{0.5, 0.8}, Point{0.5, 0.2}, 3, true, square); !errors.Is(err, errThreeFingers) {
		t.Fatalf("three fingers: %v", err)
	}
	*sent = nil
	h.Swipe(ctx, Point{0.5, 0.8}, Point{0.5, 0.2}, 2, true, square) // side by side across a vertical stroke
	if f := strings.Fields((*sent)[0]); f[2] != "2" || f[4] != f[6] || f[3] == f[5] {
		t.Fatalf("two-finger swipe: %s", (*sent)[0])
	}
}

func TestTapAndLongPress(t *testing.T) {
	h, sent, _ := testHand()
	h.Tap(ctx, Point{0.25, 0.5}, 2)
	h.LongPress(ctx, middle, 8*time.Second) // past the board's 5 s idle lift
	if got := strings.Join(*sent, ";"); got != "abs 8192 16384;click;click;abs 16384 16384;press_for 13000;release" {
		t.Fatal(got)
	}
}

func TestType(t *testing.T) {
	h, sent, _ := testHand()
	if err := h.Type(ctx, "Caf\u00e9 at 5\n"+strings.Repeat("x", 200)); err != nil {
		t.Fatal(err)
	}
	want := "type Cafe;key space;type at;key space;type 5" + strings.Repeat("x", 159) + ";type " + strings.Repeat("x", 41)
	if got := strings.Join(*sent, ";"); got != want {
		t.Fatal(got)
	}
	if err := h.Type(ctx, "\u4f60\u597d"); err == nil {
		t.Fatal("typed what the board can't")
	}
}

// A drag is one press held by the board's timer, moves, a stop that stirs, and a release.
func TestDrag(t *testing.T) {
	h, sent, _ := testHand()
	if err := h.Drag(ctx, []Point{{0.5, 0.8}, {0.5, 0.5}, {0.8, 0.5}}, 800*time.Millisecond, 300*time.Millisecond, false); err != nil {
		t.Fatal(err)
	}
	s := *sent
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
}

// keep leaves the finger down; the next drag goes on from there, and Lift lets go.
func TestDragKeepsTheFingerDown(t *testing.T) {
	h, sent, _ := testHand()
	h.Drag(ctx, []Point{{0.5, 0.5}, {0.5, 0.25}}, 0, 300*time.Millisecond, true)
	if s := *sent; !h.Held() || s[len(s)-1] == "release" || s[1] != "press_for 55300" {
		t.Fatalf("keep: %q", s)
	}
	*sent = nil
	h.Drag(ctx, []Point{{0.25, 0.25}}, 0, 300*time.Millisecond, true)
	if s := *sent; !h.Held() || s[0] != "press_for 55300" || s[len(s)-1] != "abs 8192 8192 1000" {
		t.Fatalf("go on: %q", s)
	}
	*sent = nil
	if h.Lift(ctx); h.Held() || strings.Join(*sent, ";") != "release" {
		t.Fatalf("lift: %q", *sent)
	}
	if h.Lift(ctx); len(*sent) != 1 {
		t.Fatal("lifted twice")
	}
}
