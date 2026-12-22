package app

import (
	"os"
	"path/filepath"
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

func TestScriptOf(t *testing.T) {
	js, txt := filepath.Join(t.TempDir(), "a.js"), filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(js, []byte("home()"), 0o600)
	os.WriteFile(txt, []byte("home()"), 0o600)
	for _, ok := range [][2]string{{"home()", ""}, {"", js}} {
		if s, err := scriptOf(ok[0], ok[1]); s != "home()" || err != nil {
			t.Errorf("%v: %q %v", ok, s, err)
		}
	}
	for _, bad := range [][2]string{{"", ""}, {"home()", js}, {"", txt}, {"", "a.js"}, {"", js + ".js"}} {
		if s, err := scriptOf(bad[0], bad[1]); err == nil {
			t.Errorf("%v gave %q", bad, s)
		}
	}
}
