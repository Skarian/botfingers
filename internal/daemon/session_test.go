package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/mirror"
)

func screen(w, h int, rects ...image.Rectangle) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.Gray{200}), image.Point{}, draw.Src)
	for _, r := range rects {
		draw.Draw(img, r, image.NewUniform(color.Black), image.Point{}, draw.Src)
	}
	return img
}

// A clock's hand must not keep a screen from settling; a switch's knob must count as a change.
func TestLookClockAndSwitch(t *testing.T) {
	still := lookAt(screen(1554, 1080))
	if n := still.diff(lookAt(screen(1554, 1080, image.Rect(230, 100, 234, 170)))); n > lookChanged {
		t.Errorf("a clock hand changed %d points", n)
	}
	if n := still.diff(lookAt(screen(1554, 1080, image.Rect(1400, 300, 1460, 336)))); n <= lookChanged {
		t.Errorf("a switch changed only %d points", n)
	}
	if n := still.diff(lookAt(screen(1080, 1554, image.Rect(0, 0, 1080, 1554)))); n != lookW*lookH {
		t.Errorf("another screen changed %d points", n)
	}
}

// From the first agent's run, 2026-12-21: ms after the action began, its end, the changes, and when it was at rest.
func TestAtRest(t *testing.T) {
	for name, c := range map[string]struct {
		ended    int
		changes  []int
		earliest int
	}{
		"left over from the action before, then the answer": {100, []int{29, 530, 909, 1147}, 1147},
		"an answer that pauses halfway":                     {100, []int{446, 825, 1087}, 1087},
		"a late answer":                                     {10, []int{857, 1231}, 1231},
		"no answer":                                         {100, nil, 1100},
	} {
		t0 := time.UnixMilli(1e12)
		at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
		for now := c.ended; ; now += 10 {
			changed := at(-500)
			for _, ch := range c.changes {
				if ch <= now {
					changed = at(ch)
				}
			}
			if rest, stop := atRest(at(now), t0, at(c.ended), changed); stop {
				if !rest || now < c.earliest || now > c.earliest+500 {
					t.Errorf("%s: at rest %v after %d ms", name, rest, now)
				}
				break
			}
		}
	}
	now := time.Now()
	if rest, stop := atRest(now, now.Add(-4*time.Second), now.Add(-answerMost), now); rest || !stop {
		t.Error("a video should stop the wait, and not count as rest")
	}
}

func code(err error) string {
	var p *Problem
	if errors.As(err, &p) {
		return p.Code
	}
	return fmt.Sprint(err)
}

func TestOnScreen(t *testing.T) {
	wide := image.Rect(0, 0, 1554, 1080)
	got, err := onScreen([]float64{512, 356, 1024, 712}, []int{1024, 712}, wide)
	if err != nil || fmt.Sprint(got) != "[777 540 1554 1080]" {
		t.Errorf("got %v, %v", got, err)
	}
	for want, c := range map[string]struct {
		pts []float64
		of  []int
	}{
		"no_picture":      {[]float64{1, 1}, nil},
		"old_picture":     {[]float64{1, 1}, []int{712, 1024}},
		"outside_picture": {[]float64{1100, 1}, []int{1024, 712}},
	} {
		if _, err := onScreen(c.pts, c.of, wide); code(err) != want {
			t.Errorf("want %s, got %v", want, err)
		}
	}
}

// Touches go nowhere until the orientation is known, nor after the screen turned.
func TestPlaceNeedsOrientation(t *testing.T) {
	dir := t.TempDir()
	c := newConn("246f28aa6ad5", "botfingers 6AD5", dir, nil)
	c.frame = screen(1554, 1080)
	req := func() *Request { return &Request{Pts: []float64{1, 1}, Of: []int{1024, 712}} }
	if err := c.place(req()); code(err) != "no_session" {
		t.Error(err)
	}
	if err := c.setOrientation("portrait"); code(err) != "orientation_mismatch" {
		t.Error(err)
	}
	if err := c.setOrientation("landscape_reversed"); err != nil || c.orientation() != "landscape_reversed" {
		t.Error(err, c.orientation())
	}
	if err := c.place(req()); err != nil {
		t.Error(err)
	}
	c.frame = screen(1080, 1554)
	if err := c.place(req()); code(err) != "ipad_turned" {
		t.Error(err)
	}
	if err := c.setOrientation("portrait_reversed"); err != nil {
		t.Error(err)
	}
	var kept padState
	if kept.load(dir); kept.turn(true) != 3 || kept.turn(false) != 2 {
		t.Errorf("kept %d and %d", kept.turn(true), kept.turn(false))
	}
}

func TestRecorder(t *testing.T) {
	jpg := func(rs ...image.Rectangle) ([]byte, look) {
		img := screen(200, 100, rs...)
		var b bytes.Buffer
		jpeg.Encode(&b, img, nil)
		return b.Bytes(), lookAt(img)
	}
	dir := t.TempDir()
	r := &recorder{k: keeper{dir: dir, max: 1 << 30}}
	now := time.Now()
	a, la := jpg()
	b, lb := jpg(image.Rect(0, 0, 100, 100))
	c, lc := jpg(image.Rect(100, 0, 200, 100))
	r.add(a, now.Add(-10*time.Second), la)
	if fs, _ := filepath.Glob(filepath.Join(dir, "*", "*.jpg")); len(fs) != 0 {
		t.Fatalf("recorded without an action: %v", fs)
	}
	act := r.begin("tap", "at=[1 2]")
	r.add(b, time.Now().Add(5*time.Millisecond), lb)
	r.add(b, time.Now().Add(6*time.Millisecond), lb) // the same again: not kept
	r.end(act)
	r.add(c, time.Now().Add(100*time.Millisecond), lc)           // the tail
	r.add(a, time.Now().Add(clipAfter+500*time.Millisecond), la) // too late
	fs := r.frames(act.Start-clipBefore.Milliseconds(), act.Start+5000, act.Start)
	if len(fs) != 3 || fs[0].At > -400 {
		t.Fatalf("frames: %v", fs)
	}
	if img, err := sheet(fs, 3, 300); err != nil || img.Bounds().Dx() != 300 {
		t.Error(err)
	}
	if as := r.actions(); len(as) != 1 || as[0].N != 1 || as[0].Args != "at=[1 2]" {
		t.Errorf("actions: %+v", as)
	}
	next := (&recorder{k: r.k}).begin("tap", "") // numbers go on after a restart
	if next.N != 2 {
		t.Errorf("next action is #%d", next.N)
	}
}

func TestContentOnly(t *testing.T) {
	p := padState{shape: shapeOf(screen(1554, 1080))}
	if !p.contentOnly(screen(1554, 874)) || p.contentOnly(screen(1554, 1080)) || p.contentOnly(screen(1080, 1554)) || (padState{}).contentOnly(screen(1554, 874)) {
		t.Error("a 16:9 picture from a 1.44:1 screen is an app's content, the screen itself either way up is not")
	}
}

func TestSpread(t *testing.T) {
	var fs []savedFrame
	for i := range 20 {
		fs = append(fs, savedFrame{At: int64(i * i)})
	}
	got := spread(fs, 6)
	if len(got) != 6 || got[0].At != 0 || got[5].At != 361 {
		t.Errorf("%v", got)
	}
}

// Every known fault has its own code, a next step, and the original error for a bug report.
func TestProblems(t *testing.T) {
	for want, err := range map[string]error{
		"ipad_not_mirroring":     noScreen(&mirror.Receiver{}),
		"board_not_paired":       fmt.Errorf("x: %w", board.ErrNoKey),
		"board_not_found":        fmt.Errorf("%w; if it was found before, %w", errNotFound, errTaken),
		"board_taken":            fmt.Errorf("board a251: %w", errTaken),
		"board_not_touch":        notTouch(),
		"computer_bluetooth_off": fmt.Errorf("%w: x", board.ErrBluetooth),
		"several_boards":         fmt.Errorf("%w: a251, 6ad5", errSeveral),
		"board_link_lost":        fmt.Errorf("%w to ping", errNoAnswer),
		"action_failed":          errors.New("a swipe needs two different points"),
	} {
		s := &Server{Dir: "x"}
		msg := s.explain(err, nil, "tap").Error()
		if !strings.HasPrefix(msg, want+": ") || !strings.Contains(msg, "\nNEXT: ") || !strings.Contains(msg, "\nDETAILS: ") || !strings.Contains(msg, "command tap") {
			t.Errorf("want %s:\n%s", want, msg)
		}
	}
	if msg := noHID(&Conn{Name: "CLI botfingers A251"}).Error(); !strings.Contains(msg, `"botfingers A251"`) || strings.Contains(msg, "CLI bot") {
		t.Error(msg)
	}
}

func TestTypedTextIsNotLogged(t *testing.T) {
	if got := actionArgs(Request{Cmd: "text", Text: "hunter2"}); got != "characters=7" {
		t.Error(got)
	}
}

func TestShift(t *testing.T) {
	rows := make([]uint8, 1400)
	for i := range rows {
		rows[i] = uint8(i * i * 7919 >> 5)
	}
	page := func(top int) image.Image { // rows of a long page from top, under a fixed header
		img := image.NewGray(image.Rect(0, 0, 200, 600))
		for y := range 600 {
			for x := range 200 {
				v := rows[top+y]
				if y < 50 {
					v = 30
				}
				img.SetGray(x, y, color.Gray{Y: v ^ uint8(x/40)})
			}
		}
		return img
	}
	for _, c := range []struct{ from, to int }{{0, 137}, {300, 40}, {200, 200}} {
		d, diff, ok := shift(page(c.from), page(c.to), 0, 200, 50)
		if !ok || d != c.to-c.from || diff != 0 {
			t.Errorf("%v: shift %d (diff %.2f, %v)", c, d, diff, ok)
		}
		if moved := scrolled(page(c.from), page(c.to)); moved != (c.from != c.to) {
			t.Errorf("%v: scrolled %v", c, moved)
		}
	}
}
