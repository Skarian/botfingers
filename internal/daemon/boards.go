package daemon

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/board"
)

// Finding a board, pairing with it and keeping it connected.

var (
	errClosed      = errors.New("closed")
	errTaken       = errors.New("both of its Bluetooth slots are held (the iPad, and another computer or session)")
	errNotFound    = errors.New("board not found")
	errNotPaired   = errors.New("not paired with this board")
	errSeveral     = errors.New("several boards")
	errNoAnswer    = errors.New("the board did not answer")
	ownLinkGrace   = 20 * time.Second // a link of ours that failed can hold its slot on the board for 15 s
	connectTimeout = 15 * time.Second
)

type boardInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Paired    bool   `json:"paired"`
	Connected bool   `json:"connected"`
	Problem   string `json:"problem,omitempty"` // why a board in range can't be reached now
}

func (s *Server) boards(ctx context.Context) (any, error) {
	list, seen := []boardInfo{}, map[string]bool{}
	s.mu.Lock()
	for _, c := range s.conns {
		if c.connected() {
			list = append(list, boardInfo{ID: c.ID, Name: c.Name, Paired: true, Connected: true})
			seen[c.ID[8:]] = true
		}
	}
	s.mu.Unlock()
	found, err := s.scan(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		suf := f.Suffix()
		if seen[suf] {
			continue
		}
		d := boardInfo{ID: suf, Name: f.Name}
		if f.Taken {
			d.Problem = errTaken.Error()
		}
		if ids := s.Config.Match(suf); suf != "" && len(ids) == 1 {
			d.ID, d.Paired = ids[0], true
		}
		list = append(list, d)
	}
	return map[string]any{"boards": list}, nil
}

func (s *Server) scan(ctx context.Context) ([]board.Found, error) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	return s.Transport.Scan(ctx, s.ScanTime)
}

// is: whether sel, a board id or its last 4 digits, means the board id. "" means any.
func is(id, sel string) bool {
	return sel == "" || strings.EqualFold(id, sel) || len(sel) == 4 && strings.EqualFold(id[8:], sel)
}

// matches is `is` for a board in range, which shows only the last 4 digits; one without a name matches any.
func matches(f board.Found, sel string) bool {
	return sel == "" || f.Suffix() == "" || len(sel) >= 4 && strings.EqualFold(f.Suffix(), sel[len(sel)-4:])
}

// pick chooses the board to connect to: the one that sel means, else the only one, else the only paired one.
func (s *Server) pick(ctx context.Context, sel string, wantPaired bool) (board.Found, error) {
	found, err := s.scan(ctx)
	if err != nil {
		return board.Found{}, err
	}
	var free, paired, taken []board.Found
	var names []string
	for _, f := range found {
		switch {
		case !matches(f, sel):
		case f.Taken:
			taken = append(taken, f)
		default:
			free, names = append(free, f), append(names, f.Suffix())
			if f.Suffix() != "" && len(s.Config.Match(f.Suffix())) > 0 {
				paired = append(paired, f)
			}
		}
	}
	switch {
	case len(free) == 0 && len(taken) > 0:
		return board.Found{}, fmt.Errorf("board %s: %w", taken[0].Suffix(), errTaken)
	case len(free) == 0 && len(s.Config.Match("")) > 0:
		// a board with both slots held may show nothing at all, which looks the same as no board
		return board.Found{}, fmt.Errorf("%w; if it was found before, %w", errNotFound, errTaken)
	case len(free) == 0:
		return board.Found{}, errNotFound
	case len(free) == 1:
		return free[0], nil
	case wantPaired && len(paired) == 1:
		return paired[0], nil
	}
	return board.Found{}, fmt.Errorf("%w: %s", errSeveral, strings.Join(names, ", "))
}

// live is the connected board that sel means, nil if there is none, or more than one.
func (s *Server) live(sel string) *Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	var one *Conn
	for id, c := range s.conns {
		if c.connected() && is(id, sel) {
			if one != nil {
				return nil
			}
			one = c
		}
	}
	return one
}

// known: this daemon has been connected to the board since it started.
func (s *Server) known(sel string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range s.conns {
		if is(id, sel) {
			return true
		}
	}
	return false
}

// conn returns the connected board that sel means, connecting if needed.
func (s *Server) conn(ctx context.Context, sel string) (*Conn, error) {
	if c := s.live(sel); c != nil {
		return c, nil
	}
	f, err := s.pick(ctx, sel, true)
	// After a link of ours failed, the board can look taken by ourselves for a while (2026-11-28).
	for end := time.Now().Add(ownLinkGrace); errors.Is(err, errTaken) && !errors.Is(err, errNotFound) && s.known(sel) && time.Now().Before(end); {
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			return nil, err
		}
		f, err = s.pick(ctx, sel, true)
	}
	if err != nil {
		return nil, err
	}
	return s.open(ctx, f, sel, nil)
}

// open connects to f and starts a session. l: a link that is open already (after pairing).
func (s *Server) open(ctx context.Context, f board.Found, sel string, l board.Link) (*Conn, error) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if l == nil {
		if f.Suffix() != "" {
			if c := s.live(f.Suffix()); c != nil { // another call connected it meanwhile
				return c, nil
			}
		}
		var err error
		if l, err = s.Transport.Connect(ctx, f); err != nil && ctx.Err() == nil { // the first try after a restart can fail
			l, err = s.Transport.Connect(ctx, f)
		}
		if err != nil {
			return nil, err
		}
	}
	sess, err := board.Hello(ctx, l, s.Config.ClientIDBytes(), s.Config.Key)
	if err != nil {
		l.Close()
		var said board.BoardError
		if errors.As(err, &said) && said == "not paired" {
			return nil, errNotPaired
		}
		return nil, err
	}
	id := hex.EncodeToString(sess.BoardID)
	if !is(id, sel) {
		sess.Close()
		return nil, fmt.Errorf("%w (found %s)", errNotFound, id)
	}
	s.mu.Lock()
	c := s.conns[id]
	first := c == nil
	if first {
		c = newConn(id, f.Name, s.Dir, s.Mirror, s.Cast)
		for _, f := range s.latest {
			if f.Img != nil {
				c.show(f)
			}
		}
		s.conns[id] = c
	}
	s.mu.Unlock()
	c.attach(sess)
	if _, err := c.Send(ctx, "ping"); err != nil { // also proves to the board that we have the key
		c.detach(sess, err)
		return nil, fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	log.Printf("%s: connected (%s)", id, f.Name)
	if first && c.onDevice() == nil { // after a restart: go on with the device the board is on
		st := c.firstStatus()
		slot, known := st["device"].(float64)
		pairing, _ := st["pairing"].(float64)
		for _, d := range s.Config.List() {
			if known && pairing == 0 && d.Board == id && d.Slot == int(slot) {
				c.setDevice(&d)
			}
		}
	}
	return c, nil
}

func (s *Server) pair(ctx context.Context, sel string) (any, error) {
	f, err := s.pick(ctx, sel, false)
	if err != nil {
		return nil, err
	}
	l, id, err := s.exchangeKeys(ctx, f)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if old := s.conns[id]; old != nil {
		old.close(errClosed)
		delete(s.conns, id)
	}
	s.mu.Unlock()
	c, err := s.open(ctx, f, "", l)
	if err != nil {
		return nil, fmt.Errorf("paired, but the session failed: %w", err)
	}
	return map[string]any{"id": c.ID, "name": c.Name, "message": "paired"}, nil
}

func (s *Server) exchangeKeys(ctx context.Context, f board.Found) (board.Link, string, error) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	l, err := s.Transport.Connect(ctx, f)
	if err != nil {
		return nil, "", err
	}
	k, id, err := board.Pair(ctx, l, s.Config.ClientIDBytes())
	if err == nil {
		err = s.Config.SetKey(id, k, f.Name)
	}
	if err != nil {
		l.Close()
		return nil, "", err
	}
	return l, hex.EncodeToString(id), nil
}

func (s *Server) unpair(sel string) (any, error) {
	ids := s.Config.Match(sel)
	if len(ids) != 1 {
		return nil, fmt.Errorf("%d paired boards match; pass --device with the id of one", len(ids))
	}
	s.mu.Lock()
	if c := s.conns[ids[0]]; c != nil {
		c.close(errClosed)
		delete(s.conns, ids[0])
	}
	s.mu.Unlock()
	if err := s.Config.Forget(ids[0]); err != nil {
		return nil, err
	}
	return map[string]string{"id": ids[0], "message": "forgotten on this computer"}, nil
}
