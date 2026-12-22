package board

import (
	"testing"

	"tinygo.org/x/bluetooth"
)

func TestConnectedRejectsZeroDevice(t *testing.T) {
	if connected(bluetooth.Device{}) {
		t.Fatal("a zero Device must not count as connected")
	}
}

func TestBoards(t *testing.T) {
	all := map[string]*seen{
		"a": {f: Found{Name: "CLI botfingers E029", Addr: "a"}, svc: true},
		"b": {f: Found{Name: "botfingers E029", Addr: "b"}, pad: true}, // the same board, as an iPad sees it: dropped
		"c": {f: Found{Name: "botfingers 6AD5", Addr: "c"}, pad: true}, // only as an iPad sees it: taken
		"d": {f: Found{Name: "Keyboard", Addr: "d"}},                   // not a board
	}
	got := map[string]Found{}
	for _, f := range boards(all) {
		got[f.Addr] = f
	}
	if len(got) != 2 || got["a"].Taken || !got["c"].Taken {
		t.Fatalf("boards = %+v", got)
	}
}
