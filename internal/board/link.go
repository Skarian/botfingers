package board

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Found is one board in range.
type Found struct {
	Name string
	Addr string
	// Taken: the board shows itself to an iPad only, not to a computer: both of its Bluetooth slots are held.
	Taken bool
	ref   any
}

// Suffix is the 4 hex digits of the name, "botfingers 6AD5" → "6ad5" (the board id's last two bytes).
func (f Found) Suffix() string {
	i := strings.LastIndexByte(f.Name, ' ')
	if i < 0 || len(f.Name)-i-1 != 4 {
		return ""
	}
	return strings.ToLower(f.Name[i+1:])
}

// Transport finds boards and connects to them: BLE, or a test's.
type Transport interface {
	Scan(ctx context.Context, d time.Duration) ([]Found, error)
	Connect(ctx context.Context, f Found) (Link, error)
}

// chanLink is a Link fed by a callback: notifies go into a buffered channel.
type chanLink struct {
	ch    chan []byte
	once  sync.Once
	mu    sync.Mutex
	shut  bool
	write func([]byte) error
	close func()
}

func newChanLink(write func([]byte) error, close func()) *chanLink {
	return &chanLink{ch: make(chan []byte, 256), write: write, close: close}
}

// deliver hands a frame to the reader; a full buffer drops it, which ends the session through its
// counter.
func (l *chanLink) deliver(f []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.shut {
		return
	}
	select {
	case l.ch <- f:
	default:
	}
}

func (l *chanLink) Recv() <-chan []byte { return l.ch }

func (l *chanLink) Write(f []byte) error {
	l.mu.Lock()
	shut := l.shut
	l.mu.Unlock()
	if shut {
		return ErrSession
	}
	return l.write(f)
}

// drop marks the link gone (the board or the OS dropped it).
func (l *chanLink) drop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.shut {
		l.shut = true
		close(l.ch)
	}
}

func (l *chanLink) Close() error {
	l.once.Do(func() {
		l.drop()
		if l.close != nil {
			l.close()
		}
	})
	return nil
}
