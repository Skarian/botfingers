package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/daemon"
)

// MCP over HTTP: POST one JSON-RPC message to /mcp, get a JSON reply. Every request carries the token as
// "Authorization: Bearer <token>", unless the server takes requests from this computer only.

// Serve answers on addr until ctx ends; then it finishes the call it is in and stops the daemon. token "" takes
// requests without one, on a loopback address only.
func (s *Server) Serve(ctx context.Context, addr, token string) error {
	if token == "" && !loopback(addr) {
		return errors.New("--no-token needs a --listen address on this computer only, such as 127.0.0.1:7844")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Printf("MCP over HTTP on http://%s/mcp", l.Addr())
	srv := &http.Server{Handler: s.handler(token), ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(l) }()
	go s.keepDaemon(ctx)
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	srv.Shutdown(context.Background())
	s.mu.Lock() // for good: keepDaemon must not start another
	s.Client.StopRunning()
	return nil
}

// keepDaemon asks for the board's status at the start, so that the iPad can mirror before the first call, and now and
// then, for the daemon ends after a while without requests.
func (s *Server) keepDaemon(ctx context.Context) {
	for try := 1; ; try++ {
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		b, err := s.Client.Call(daemon.Request{Cmd: "info", Device: os.Getenv("BOTFINGERS_DEVICE")})
		s.mu.Unlock()
		wait := 2 * time.Minute
		var r daemon.Response
		if try <= 3 && (err != nil || json.Unmarshal(b, &r) != nil || r.Status != "ok") {
			wait = 3 * time.Second // the board takes a moment to notice that the daemon before this one is gone
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Token is the one kept in home, made on first use.
func Token(home string) (string, error) {
	path := filepath.Join(home, "serve-token")
	if b, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(b)) > 0 {
		return string(bytes.TrimSpace(b)), nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b)
	return t, os.WriteFile(path, []byte(t+"\n"), 0o600)
}

// loopback: whether only this computer can reach a listen address.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	ip := net.ParseIP(host)
	return err == nil && (host == "localhost" || ip != nil && ip.IsLoopback())
}

func (s *Server) handler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "missing or wrong token (botfingers serve token)", http.StatusUnauthorized)
			return
		}
		// a browser page must not drive the iPad through a local port (DNS rebinding): no foreign Origin
		if o := r.Header.Get("Origin"); o != "" && !localOrigin(o) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "POST one JSON-RPC message", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		resp := s.handle(body)
		s.mu.Unlock()
		if resp == nil { // a notification
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func localOrigin(o string) bool {
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}
