// Package mcp is what an agent talks to: a small MCP server (JSON-RPC 2.0) with the iPad's tools, over stdio (`botfingers
// mcp`) or HTTP (`botfingers serve`). It asks the daemon for everything.
package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
	"sync/atomic"

	"github.com/Skarian/botfingers/internal/daemon"
)

type Server struct {
	Client *daemon.Client

	pic atomic.Pointer[[]int] // width and height of the last picture, which coordinates refer to
	mu  sync.Mutex            // one HTTP call at a time
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Stdio answers one message a line until in ends.
func (s *Server) Stdio(in io.Reader, out io.Writer) {
	r, enc := bufio.NewReaderSize(in, 1<<20), json.NewEncoder(out)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if resp := s.handle(line); resp != nil {
				enc.Encode(resp)
			}
		}
		if err != nil {
			return
		}
	}
}

// handle answers one message; nil for a notification.
func (s *Server) handle(body []byte) *message {
	var m message
	if json.Unmarshal(body, &m) != nil {
		return &message{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}}
	}
	if m.ID == nil {
		return nil
	}
	resp := &message{JSONRPC: "2.0", ID: m.ID}
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		resp.Result = raw(map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo":   map[string]string{"name": "botfingers", "version": s.Client.Version},
			"instructions": instructions})
	case "ping":
		resp.Result = raw(map[string]any{})
	case "tools/list":
		resp.Result = raw(map[string]any{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			resp.Error = &rpcError{-32602, err.Error()}
			break
		}
		resp.Result = raw(s.call(p.Name, p.Arguments))
	default:
		resp.Error = &rpcError{-32601, "method not found: " + m.Method}
	}
	return resp
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
