package app

import "testing"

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
