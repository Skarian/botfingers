package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/mirror"
	"github.com/Skarian/botfingers/internal/touch"
)

// Conn is one board and the iPad it touches: the session with the board (made again when it is lost), and what is
// known of the iPad's screen.
type Conn struct {
	ID   string // 12 hex digits
	Name string

	dir     string
	airplay *mirror.Receiver // nil: none (tests)
	cast    *mirror.Miracast
	hand    *touch.Hand

	keyMu   sync.Mutex // held across the gap and the send of key and type commands
	lastKey time.Time  // when the board acknowledged the last one

	mu sync.Mutex // guards the rest

	sess     *board.Session
	nextID   int
	pending  map[string]chan string
	status   map[string]any
	statusAt time.Time

	frame   image.Image
	seen    look          // the screen when it last clearly changed
	changed time.Time     // when that was
	updated time.Time     // when the last frame came
	wake    chan struct{} // closed and replaced on every frame

	device   *config.Device  // which one it was connected to (devices.go)
	latest   [2]mirror.Frame // of the iPad and of the Android device: one of them is frame
	pad      padState
	began    time.Time     // when the last action began: what changed since is its doing
	ended    time.Time     // when it ended
	typing   time.Duration // how long its letters take to come out
	shot     time.Time     // when the last picture was taken
	shown    image.Image   // that picture, in full
	restless bool          // the screen was still changing in it
	acting   bool          // something was done since
	refused  bool          // the agent's last touch was held back, for the screen had changed
	toldSame bool          // its last screenshot was answered with: nothing changed
}

func newConn(id, name, dir string, airplay *mirror.Receiver, cast *mirror.Miracast) *Conn {
	c := &Conn{ID: id, Name: name, dir: dir, airplay: airplay, cast: cast, pending: map[string]chan string{}, status: map[string]any{}, wake: make(chan struct{})}
	c.pad.load(dir)
	c.hand = touch.New(c.command, c.turn)
	c.hand.Fit = c.fit
	return c
}

func (c *Conn) connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess != nil
}

func (c *Conn) attach(s *board.Session) {
	c.close(errors.New("replaced"))
	c.mu.Lock()
	c.sess = s
	c.mu.Unlock()
	go c.read(s)
}

func (c *Conn) close(why error) {
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s != nil {
		c.detach(s, why)
	}
}

// detach ends a session; whoever waits for a reply on it gets an error.
func (c *Conn) detach(s *board.Session, why error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sess != s {
		return
	}
	s.Close()
	c.sess = nil
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	log.Printf("%s: session ended: %v", c.ID, why)
}

func (c *Conn) read(s *board.Session) {
	for f := range s.Recv() {
		m, ok, err := s.Decode(f)
		if err != nil {
			c.detach(s, err)
			return
		}
		switch {
		case !ok:
		case m.Kind == 'r':
			id, reply, _ := strings.Cut(string(m.Data), " ")
			c.mu.Lock()
			if ch := c.pending[id]; ch != nil {
				ch <- reply
				delete(c.pending, id)
			}
			c.mu.Unlock()
		case m.Kind == 's':
			c.onStatus(m.Data)
		}
	}
	c.detach(s, board.ErrSession)
}

// Send runs one board command and returns the reply after "ok"; an "err" reply is an error.
func (c *Conn) Send(ctx context.Context, line string) (string, error) {
	c.mu.Lock()
	s := c.sess
	if s == nil {
		c.mu.Unlock()
		return "", board.ErrSession
	}
	c.nextID++
	id := strconv.Itoa(c.nextID)
	ch := make(chan string, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := s.Send(id + " " + line); err != nil {
		c.detach(s, err)
		return "", err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		word, _, _ := strings.Cut(line, " ")
		return "", fmt.Errorf("%w to %s", errNoAnswer, word)
	case r, open := <-ch:
		if !open {
			return "", board.ErrSession
		}
		if r == "ok" || strings.HasPrefix(r, "ok ") {
			return strings.TrimPrefix(strings.TrimPrefix(r, "ok"), " "), nil
		}
		return "", errors.New(strings.TrimPrefix(r, "err "))
	}
}

// keyGap separates key and type commands: sent back to back, iOS dropped a backspace (2026-10-21).
const keyGap = 80 * time.Millisecond

// command is Send for the hand.
func (c *Conn) command(ctx context.Context, line string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if strings.HasPrefix(line, "key ") || strings.HasPrefix(line, "type ") {
		c.keyMu.Lock()
		defer c.keyMu.Unlock()
		if err := sleepCtx(ctx, time.Until(c.lastKey.Add(keyGap))); err != nil {
			return err
		}
		defer func() { c.lastKey = time.Now() }()
	}
	_, err := c.Send(ctx, line)
	return err
}

// onStatus takes the board's status, sent every second: some come short, with a few of the fields.
func (c *Conn) onStatus(b []byte) {
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range m {
		c.status[k] = v
	}
	c.statusAt = time.Now()
}

// Status is a copy of the board's status, and its age: -1 before the first.
func (c *Conn) Status() (map[string]any, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]any{}
	for k, v := range c.status {
		out[k] = v
	}
	if c.statusAt.IsZero() {
		return out, -1
	}
	return out, time.Since(c.statusAt)
}

// firstStatus is the status, waiting for it on a board that has just connected.
func (c *Conn) firstStatus() map[string]any {
	st, age := c.Status()
	for i := 0; i < 15 && age < 0; i++ {
		time.Sleep(200 * time.Millisecond)
		st, age = c.Status()
	}
	return st
}

func (c *Conn) info() map[string]any {
	st, age := c.Status()
	st["id"], st["name"], st["orientation"], st["mirroring"] = c.ID, c.Name, c.orientation(), c.live()
	if age >= 0 {
		st["age_ms"] = age.Milliseconds()
	}
	return st
}

// show takes a new picture: it is the screen if it comes from the kind of device we are connected to.
func (c *Conn) show(f mirror.Frame) {
	c.mu.Lock()
	c.latest[kind(f.Android)] = f
	ours := f.Android == c.android()
	c.mu.Unlock()
	if ours {
		c.setFrame(f.Img, f.At)
	}
}

func kind(android bool) int {
	if android {
		return 1
	}
	return 0
}

// setFrame is the screen now. A clock's hand is no change.
func (c *Conn) setFrame(img image.Image, at time.Time) {
	l := lookAt(img)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil || c.seen.diff(l) > lookMoving {
		c.seen, c.changed = l, at
	}
	c.frame, c.updated = img, at
	close(c.wake)
	c.wake = make(chan struct{})
}

func (c *Conn) Frame() image.Image {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frame
}

// live: a frame came lately, or an iPad is still connected: a screen where nothing moves sends no frames at all (a web
// page, 40 s; 2026-12-21), and the last one is how it looks.
func (c *Conn) live() bool {
	c.mu.Lock()
	seen, at := c.frame != nil, c.updated
	c.mu.Unlock()
	return seen && (time.Since(at) < 5*time.Second || c.mirroring())
}

// screenUp waits for the device's screen; an error says why there is none.
func (c *Conn) screenUp(ctx context.Context) error {
	for end := time.Now().Add(5 * time.Second); c.Frame() == nil && time.Now().Before(end); {
		c.mu.Lock()
		wake := c.wake
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !c.live() {
		return c.noScreen()
	}
	return c.rightScreen()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
