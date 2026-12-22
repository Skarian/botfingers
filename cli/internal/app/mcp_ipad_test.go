package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotNumber(t *testing.T) {
	props := map[string]any{"x": map[string]any{"type": "number"}, "path": map[string]any{"type": "array"}, "text": map[string]any{"type": "string"}}
	args := map[string]any{"x": "440", "path": []any{1.0, "2"}, "text": "clamp"}
	if k, _ := notNumber(props, args); k != "" || args["x"] != 440.0 || args["path"].([]any)[1] != 2.0 {
		t.Errorf("%q %v", k, args)
	}
	for _, bad := range []map[string]any{{"x": "clamp"}, {"x": nil}, {"x": "NaN"}, {"path": []any{1.0, "a"}}, {"path": "1,2"}} {
		if k, _ := notNumber(props, bad); k == "" {
			t.Errorf("%v was taken for numbers", bad)
		}
	}
}

func TestReadPlaybook(t *testing.T) {
	js, txt := filepath.Join(t.TempDir(), "a.js"), filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(js, []byte("home()"), 0o600)
	os.WriteFile(txt, []byte("home()"), 0o600)
	if s, err := readPlaybook(js); s != "home()" || err != nil {
		t.Errorf("%q %v", s, err)
	}
	for _, bad := range []string{txt, "a.js", js + ".js", "home()"} {
		if s, err := readPlaybook(bad); err == nil {
			t.Errorf("%v gave %q", bad, s)
		}
	}
}

// The guide's example is the playbook that was tested on an iPad.
func TestPlaybookGuide(t *testing.T) {
	b, err := os.ReadFile("../../../playbooks/ipados/open-page.js")
	if err != nil {
		t.Fatal(err)
	}
	plain := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
	if !strings.Contains(plain(playbookGuide), plain(string(b))) {
		t.Error("the guide shows another open-page.js than playbooks/ipados has")
	}
}
