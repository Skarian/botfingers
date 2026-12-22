package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func post(t *testing.T, url, token, origin, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestServeHTTPNeedsTheToken(t *testing.T) {
	srv := httptest.NewServer(new(Server).handler("s3cret"))
	defer srv.Close()
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

	for _, tok := range []string{"", "wrong"} {
		if res := post(t, srv.URL+"/mcp", tok, "", list); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q: %s", tok, res.Status)
		}
	}
	if res := post(t, srv.URL+"/mcp", "s3cret", "https://evil.example", list); res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: %s", res.Status)
	}
	res := post(t, srv.URL+"/mcp", "s3cret", "http://localhost:3000", list)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("tools/list: %s", res.Status)
	}
	var m struct {
		Result struct{ Tools []tool }
	}
	json.NewDecoder(res.Body).Decode(&m)
	if len(m.Result.Tools) != len(tools) || m.Result.Tools[0].Name != "start_session" {
		t.Fatalf("tools: %+v", m.Result.Tools)
	}
	// a notification has no reply
	if res := post(t, srv.URL+"/mcp", "s3cret", "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); res.StatusCode != http.StatusAccepted {
		t.Fatalf("notification: %s", res.Status)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/mcp", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %s", res.Status)
	}
}

func TestServeWithoutATokenStaysOnThisComputer(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1:7844": true, "localhost:1": true, "[::1]:1": true,
		":7300": false, "0.0.0.0:7300": false, "192.168.1.5:7300": false, "": false} {
		if loopback(addr) != want {
			t.Errorf("loopback(%q) = %v", addr, !want)
		}
	}
	srv := httptest.NewServer(new(Server).handler(""))
	defer srv.Close()
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if res := post(t, srv.URL+"/mcp", "", "", list); res.StatusCode != http.StatusOK {
		t.Fatalf("no token: %s", res.Status)
	}
	if res := post(t, srv.URL+"/mcp", "", "https://evil.example", list); res.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: %s", res.Status)
	}
}

func TestTokenIsMadeOnce(t *testing.T) {
	dir := t.TempDir()
	t1, err := Token(dir)
	if err != nil || len(t1) != 64 {
		t.Fatalf("token %q: %v", t1, err)
	}
	if t2, _ := Token(dir); t2 != t1 {
		t.Fatal("a second run made a new token")
	}
}
