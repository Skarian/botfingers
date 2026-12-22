// Package daemon keeps the connection to the board and the iPad's screen between calls, and does what is asked of
// them. The first command starts it (`botfingers daemon`), and every command reaches it over a socket in the botfingers
// folder. It ends after a while without requests.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"github.com/Skarian/botfingers/internal/board"
	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/mirror"
)

// Request is one command.
type Request struct {
	Cmd     string         `json:"cmd"`
	Device  string         `json:"device,omitempty"` // a device's name, or a board's id or its last 4 digits
	Pts     []float64      `json:"pts,omitempty"`    // x, y, ... in pixels of a picture of size Of
	Of      []int          `json:"of,omitempty"`
	Text    string         `json:"text,omitempty"`
	Ms      int            `json:"ms,omitempty"`
	Hold    int            `json:"hold_ms,omitempty"` // drag: hold still this long first
	Keep    bool           `json:"keep,omitempty"`    // drag: leave the finger down
	Count   int            `json:"count,omitempty"`
	Fingers int            `json:"fingers,omitempty"`
	Flick   bool           `json:"flick,omitempty"` // swipe: let go while moving
	Scale   float64        `json:"scale,omitempty"` // pinch
	Deg     float64        `json:"deg,omitempty"`   // rotate: degrees, clockwise
	Args    map[string]any `json:"args,omitempty"`  // what a playbook sees as args
}

// Response is the answer: {"status":"ok","data":…} or {"status":"error","error":"…"}.
type Response struct {
	Status string `json:"status"`
	Data   any    `json:"data,omitempty"`
	Error  string `json:"error,omitempty"`
}

type Server struct {
	Transport board.Transport
	Mirror    *mirror.Receiver // the iPad's screen; nil: none (tests)
	Cast      *mirror.Miracast // an Android device's
	Config    *config.Config
	Dir       string
	Version   string
	Idle      time.Duration // end after this long without requests (0: never)
	ScanTime  time.Duration

	mu      sync.Mutex
	conns   map[string]*Conn
	current string          // the board of the device connected to last: requests that name none mean it
	latest  [2]mirror.Frame // for a board that connects later
	last    time.Time
	active  int
	linkMu  sync.Mutex // one scan or connect at a time
	stop    chan struct{}
	once    sync.Once
}

// Listen opens the daemon's socket.
func Listen(dir string) (net.Listener, error) {
	path := SocketPath(dir)
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return nil, errors.New("a daemon is already running")
	}
	os.Remove(path)
	return net.Listen("unix", path)
}

func (s *Server) Serve(l net.Listener) error {
	s.conns, s.last, s.stop = map[string]*Conn{}, time.Now(), make(chan struct{})
	if s.ScanTime == 0 {
		s.ScanTime = 4 * time.Second
	}
	if s.Mirror != nil {
		rec.to(newKeeper(s.Dir))
		go s.Mirror.Run()
		go s.Mirror.Watch(s.show)
	}
	if s.Cast != nil {
		go s.Cast.Watch(s.show)
	}
	go func() {
		<-s.stop
		l.Close()
	}()
	if s.Idle > 0 {
		go s.idle()
	}
	for {
		nc, err := l.Accept()
		if err != nil {
			select {
			case <-s.stop:
				s.closeAll()
				return nil
			default:
				return err
			}
		}
		go s.handle(nc)
	}
}

func (s *Server) Stop() { s.once.Do(func() { close(s.stop) }) }

func (s *Server) closeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		c.close(errClosed)
	}
}

// show takes a frame from a device. Only the screens that are in use are recorded: the iPad's until we know better.
func (s *Server) show(f mirror.Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest[kind(f.Android)] = f
	used := len(s.conns) == 0 && !f.Android
	for _, c := range s.conns {
		c.show(f)
		used = used || c.isAndroid() == f.Android
	}
	if f.New && used {
		rec.add(f.JPEG, f.At, lookAt(f.Img))
	}
}

func (s *Server) idle() {
	for {
		select {
		case <-s.stop:
			return
		case <-time.After(10 * time.Second):
		}
		s.mu.Lock()
		quiet := s.active == 0 && time.Since(s.last) > s.Idle
		s.mu.Unlock()
		if quiet {
			log.Printf("idle for %v, exiting", s.Idle)
			s.Stop()
			return
		}
	}
}

func (s *Server) busy(delta int) {
	s.mu.Lock()
	s.last, s.active = time.Now(), s.active+delta
	s.mu.Unlock()
}

func (s *Server) handle(nc net.Conn) {
	defer nc.Close()
	s.busy(1)
	defer s.busy(-1)
	var req Request
	if err := json.NewDecoder(bufio.NewReader(nc)).Decode(&req); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { // whoever asked went away: stop what they asked for
		io.Copy(io.Discard, nc)
		cancel()
	}()
	started := time.Now()
	resp := s.Do(ctx, req)
	if debug { // never what was typed
		log.Printf("debug: %s device=%q -> %s %s (%s)", req.Cmd, req.Device, resp.Status, resp.Error, time.Since(started).Round(time.Millisecond))
	}
	json.NewEncoder(nc).Encode(resp)
	if req.Cmd == "stop" {
		s.Stop()
	}
}

// Do runs one request. An error says what to do about it (problem.go).
func (s *Server) Do(ctx context.Context, req Request) Response {
	out, c, err := s.run(ctx, req)
	if err != nil {
		return Response{Status: "error", Error: s.explain(err, c, req.Cmd).Error()}
	}
	return Response{Status: "ok", Data: out}
}

func (s *Server) run(ctx context.Context, req Request) (out any, c *Conn, err error) {
	switch req.Cmd {
	case "version":
		return map[string]string{"version": s.Version}, nil, nil
	case "stop":
		return map[string]string{"message": "daemon stopping"}, nil, nil
	case "boards":
		out, err = s.boards(ctx)
		return out, nil, err
	case "devices":
		return s.devices(ctx), nil, nil
	case "remove":
		out, err = s.removeDevice(ctx, req.Text)
		return out, nil, err
	case "pair":
		out, err = s.pair(ctx, req.Device)
		return out, nil, err
	case "unpair":
		out, err = s.unpair(req.Device)
		return out, nil, err
	case "recording":
		out, err = s.recording(req)
		return out, nil, err
	}
	dev, on, err := s.which(req)
	if err != nil {
		return nil, nil, err
	}
	if c, err = s.conn(ctx, on); err != nil {
		return nil, nil, err
	}
	switch req.Cmd {
	case "info", "send", "boardlog":
	case "pairdevice":
		out, err = c.pairDevice(ctx)
		return out, c, err
	case "start", "add":
		c.setDevice(dev)
		s.mu.Lock()
		s.current = c.ID
		s.mu.Unlock()
	default:
		if err := c.isOn(dev); err != nil {
			return nil, c, err
		}
	}
	switch req.Cmd {
	case "info":
		out = c.info()
	case "send": // one raw board command, for setup and debugging
		var reply string
		reply, err = c.Send(ctx, req.Text)
		out = map[string]string{"reply": reply}
	case "boardlog":
		out, err = c.boardLog(ctx)
	case "orientation":
		if err = c.screenUp(ctx); err == nil {
			err = c.setOrientation(req.Text)
		}
		if err == nil {
			shot := map[string]any{"message": "orientation set"}
			out, err = shot, c.picture(ctx, shot)
		}
	case "zoom":
		out, err = c.zoom(req)
	case "script":
		out, err = s.playbook(ctx, c, req)
	case "screenshot":
		out, err = c.screenshot(ctx, req)
	default:
		out, err = s.action(ctx, c, req)
	}
	return out, c, err
}
