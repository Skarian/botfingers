package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/mirror"
)

type fakeTransport struct{ b *board.FakeBoard }

func (f fakeTransport) Scan(context.Context, time.Duration) ([]board.Found, error) {
	return []board.Found{{Name: "botfingers 6AD5", Addr: "fake"}}, nil
}

func (f fakeTransport) Connect(context.Context, board.Found) (board.Link, error) {
	return f.b.Connect(), nil
}

// start runs a daemon in process, in a folder with a short path (a unix socket's is limited to ~100 bytes).
func start(t *testing.T, tr board.Transport) (*Client, *Server) {
	dir, err := os.MkdirTemp("", "bf")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cfg, err := config.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Transport: tr, Config: cfg, Dir: dir, Version: "test", ScanTime: time.Millisecond}
	ended := make(chan struct{})
	go func() { s.Serve(l); close(ended) }()
	t.Cleanup(func() { s.Stop(); <-ended })
	return &Client{Dir: dir, Version: "test", NoSpawn: true}, s
}

func call(t *testing.T, c *Client, req Request) (Response, map[string]any) {
	t.Helper()
	line, err := c.Call(req)
	if err != nil {
		t.Fatal(err)
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		t.Fatalf("%s: %v", line, err)
	}
	data, _ := r.Data.(map[string]any)
	return r, data
}

func fakeBoard() *board.FakeBoard {
	b, _ := hex.DecodeString("246f28aa6ad5")
	return board.NewFakeBoard(b)
}

func TestPairAndInfo(t *testing.T) {
	b := fakeBoard()
	c, s := start(t, fakeTransport{b})
	if r, _ := call(t, c, Request{Cmd: "info"}); !strings.HasPrefix(r.Error, "board_not_paired: ") {
		t.Fatalf("info before pairing: %+v", r)
	}
	r, data := call(t, c, Request{Cmd: "pair"})
	if r.Status != "ok" || data["id"] != "246f28aa6ad5" {
		t.Fatalf("pair: %+v", r)
	}
	if s.Config.Key(mustHex("246f28aa6ad5")) == nil {
		t.Fatal("key not stored")
	}
	b.Status(`{"fw":"0.2.1","up":5000,"hid":"ok","ble":{"mtu":247,"n":2}}`)
	b.Status(`{"up":6000,"ble":{"mtu":23}}`) // the short form keeps the rest
	time.Sleep(50 * time.Millisecond)
	r, data = call(t, c, Request{Cmd: "info"})
	if r.Status != "ok" || data["fw"] != "0.2.1" || data["up"] != 6000.0 || data["hid"] != "ok" {
		t.Fatalf("info: %+v", data)
	}
	if r, _ := call(t, c, Request{Cmd: "send", Text: "key enter"}); r.Status != "ok" {
		t.Fatalf("send: %+v", r)
	}
	if r, _ := call(t, c, Request{Cmd: "keys", Text: "enter"}); !strings.HasPrefix(r.Error, "ipad_not_mirroring: ") {
		t.Fatalf("a key without a screen: %+v", r)
	}
	if r, _ := call(t, c, Request{Cmd: "dance"}); r.Status != "error" || !strings.Contains(r.Error, "unknown command") {
		t.Fatalf("an unknown command: %+v", r)
	}
	if got := strings.Join(b.Commands, ","); got != "ping,key enter" {
		t.Fatalf("board got %s", got)
	}
	r, _ = call(t, c, Request{Cmd: "unpair"})
	if r.Status != "ok" || s.Config.Key(mustHex("246f28aa6ad5")) != nil {
		t.Fatalf("unpair: %+v", r)
	}
}

// The whole way of a tap: the picture's pixels, the board's commands, and the answer.
func TestTap(t *testing.T) {
	b := fakeBoard()
	c, s := start(t, fakeTransport{b})
	rec.to(newKeeper(s.Dir))
	call(t, c, Request{Cmd: "pair"})
	b.Status(`{"hid":"ok","ptr":"touch"}`)
	frame := func(rs ...image.Rectangle) {
		s.show(mirror.Frame{Img: screen(1554, 1080, rs...), New: true, At: time.Now()})
	}
	frame()
	if r, _ := call(t, c, Request{Cmd: "tap", Pts: []float64{512, 356}, Of: []int{1024, 712}}); !strings.HasPrefix(r.Error, "no_session: ") {
		t.Fatalf("a tap before the orientation is known: %+v", r)
	}
	if r, _ := call(t, c, Request{Cmd: "orientation", Text: "landscape"}); r.Status != "ok" {
		t.Fatalf("orientation: %+v", r)
	}
	was := len(b.Commands)
	time.AfterFunc(200*time.Millisecond, func() { frame(image.Rect(0, 0, 700, 700)) })
	r, data := call(t, c, Request{Cmd: "tap", Pts: []float64{512, 356}, Of: []int{1024, 712}})
	if r.Status != "ok" || data["changed"] != true || data["picture"] == nil || data["width"] != 1024.0 {
		delete(data, "picture")
		t.Fatalf("tap: %s %v", r.Error, data)
	}
	if got := b.Commands[was:]; strings.Join(got, ",") != "abs 16384 16384,click" {
		t.Fatalf("board got %q", got)
	}
}

func TestPairingWindowClosed(t *testing.T) {
	b := fakeBoard()
	b.PairOpen = false
	c, _ := start(t, fakeTransport{b})
	if r, _ := call(t, c, Request{Cmd: "pair"}); r.Status != "error" || !strings.Contains(r.Error, "pairing window closed") {
		t.Fatalf("pair: %+v", r)
	}
}

func TestReconnectsAfterTheLinkDrops(t *testing.T) {
	b := fakeBoard()
	c, _ := start(t, fakeTransport{b})
	call(t, c, Request{Cmd: "pair"})
	b.Inject([]byte{board.TData, 9, 9, 9, 9}) // garbage is dropped, the session stays
	b.SkipB()
	b.Status(`{}`) // a control counter gap ends the session
	time.Sleep(50 * time.Millisecond)
	if r, _ := call(t, c, Request{Cmd: "send", Text: "key esc"}); r.Status != "ok" {
		t.Fatalf("after reconnect: %+v", r)
	}
	if got := strings.Join(b.Commands, ","); got != "ping,ping,key esc" {
		t.Fatalf("board got %s", got)
	}
}

func mustHex(s string) []byte { b, _ := hex.DecodeString(s); return b }

type takenTransport struct{}

func (takenTransport) Scan(context.Context, time.Duration) ([]board.Found, error) {
	return []board.Found{{Name: "botfingers E029", Addr: "app", Taken: true}}, nil
}

func (takenTransport) Connect(context.Context, board.Found) (board.Link, error) {
	panic("a board without a free slot must not be connected to")
}

// A board whose slots are taken is listed with the reason, not left out.
func TestBoardWithSlotsTaken(t *testing.T) {
	c, _ := start(t, takenTransport{})
	r, data := call(t, c, Request{Cmd: "devices"})
	list, _ := data["devices"].([]any)
	if r.Status != "ok" || len(list) != 1 {
		t.Fatalf("devices: %+v", r)
	}
	if d := list[0].(map[string]any); d["id"] != "e029" || !strings.Contains(d["problem"].(string), "slots are held") {
		t.Fatalf("device: %+v", d)
	}
	if r, _ := call(t, c, Request{Cmd: "info"}); !strings.HasPrefix(r.Error, "board_taken: ") || !strings.Contains(r.Error, "board e029") {
		t.Fatalf("info: %+v", r)
	}
}

type emptyTransport struct{}

func (emptyTransport) Scan(context.Context, time.Duration) ([]board.Found, error) { return nil, nil }
func (emptyTransport) Connect(context.Context, board.Found) (board.Link, error) {
	panic("nothing to connect to")
}

// A board with both slots held may show nothing at all: a computer that was paired with one is told so.
func TestNothingFoundMentionsFullSlotsOnlyAfterPairing(t *testing.T) {
	c, s := start(t, emptyTransport{})
	if r, _ := call(t, c, Request{Cmd: "info"}); !strings.HasPrefix(r.Error, "board_not_found: ") || strings.Contains(r.Error, "slots") {
		t.Fatalf("unpaired: %+v", r)
	}
	if err := s.Config.SetKey([]byte{0x1c, 0x29, 0x04, 0x3e, 0x21, 0xd9}, make([]byte, 16), "botfingers 21D9"); err != nil {
		t.Fatal(err)
	}
	if r, _ := call(t, c, Request{Cmd: "info"}); !strings.HasPrefix(r.Error, "board_not_found: ") || !strings.Contains(r.Error, "slots are held") {
		t.Fatalf("paired: %+v", r)
	}
}

// heldTransport: the fake board, but its next `held` scans show it taken (our own dead link still holds its slot).
type heldTransport struct {
	fakeTransport
	mu   sync.Mutex
	held int
}

func (h *heldTransport) Scan(ctx context.Context, d time.Duration) ([]board.Found, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held > 0 {
		h.held--
		return []board.Found{{Name: "botfingers 6AD5", Addr: "app", Taken: true}}, nil
	}
	return h.fakeTransport.Scan(ctx, d)
}

// A board this daemon was just connected to, whose slot our own failed link still holds, is waited for
// (scanned again) instead of reported as taken at once.
func TestOwnDeadLinkIsWaitedOutNotReportedAsTaken(t *testing.T) {
	b := fakeBoard()
	tr := &heldTransport{fakeTransport: fakeTransport{b}}
	c, s := start(t, tr)
	if r, _ := call(t, c, Request{Cmd: "pair"}); r.Status != "ok" {
		t.Fatalf("pair: %+v", r)
	}
	if r, _ := call(t, c, Request{Cmd: "info"}); r.Status != "ok" {
		t.Fatalf("info: %+v", r)
	}
	s.mu.Lock()
	cc := s.conns["246f28aa6ad5"]
	s.mu.Unlock()
	cc.mu.Lock()
	sess := cc.sess
	cc.mu.Unlock()
	cc.detach(sess, errors.New("did not answer"))
	tr.mu.Lock()
	tr.held = 2
	tr.mu.Unlock()
	began := time.Now()
	if r, _ := call(t, c, Request{Cmd: "info"}); r.Status != "ok" {
		t.Fatalf("info after our own link failed: %+v", r)
	}
	if time.Since(began) < 3*time.Second {
		t.Fatalf("connected without waiting (%v): the held scans were skipped", time.Since(began))
	}
}
