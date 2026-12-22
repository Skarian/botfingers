package daemon

import (
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/mirror"
)

func TestFind(t *testing.T) {
	pad := config.Device{Name: "my ipad", ScreenName: "Ann\u2019s iPad", Model: "iPad13,1"}
	mini := config.Device{Name: "kitchen", ScreenName: "iPad mini", Model: "iPad14,1"}
	phone := config.Device{Name: "work phone", ScreenName: "Bo", Model: "iPhone17,1"}
	for _, c := range []struct {
		all  []config.Device
		say  string
		want string
	}{
		{[]config.Device{pad, phone}, "My  iPad", "my ipad"},
		{[]config.Device{pad, phone}, "ipad", "my ipad"},
		{[]config.Device{pad, phone}, "Ann's iPad", "my ipad"},
		{[]config.Device{pad, phone}, "my iphone", "work phone"},
		{[]config.Device{mini, phone}, "the ipad", "kitchen"},
		{[]config.Device{pad, mini}, "ipad", "my ipad"},
		{[]config.Device{pad}, "", ""},
		{[]config.Device{pad}, "android", ""},
	} {
		got := ""
		if d := find(c.all, c.say); d != nil {
			got = d.Name
		}
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.say, got, c.want)
		}
	}
}

// A device gets its name, is connected to by it, and is told from another one on either side.
func TestDevices(t *testing.T) {
	b := fakeBoard()
	c, s := start(t, fakeTransport{b})
	rec.to(newKeeper(s.Dir))
	m := mirror.New(s.Dir)
	mirrors := func(line string) {
		if err := os.WriteFile(filepath.Join(s.Dir, "uxplay.log"), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	show := func(rs ...image.Rectangle) {
		s.show(mirror.Frame{Img: screen(1554, 1080, rs...), New: true, At: time.Now()})
	}
	want := func(req Request, code string) string {
		t.Helper()
		r, data := call(t, c, req)
		if code == "" && r.Status == "ok" {
			m, _ := data["message"].(string)
			return m
		}
		if code == "" || !strings.HasPrefix(r.Error, code+": ") {
			t.Fatalf("%s %s: want %q, got %s %v", req.Cmd, req.Text, code, r.Status, r.Error)
		}
		return r.Error
	}
	call(t, c, Request{Cmd: "pair"})
	s.mu.Lock()
	cn := s.conns["246f28aa6ad5"]
	s.mu.Unlock()
	cn.mirror = m
	b.Handle = func(cmd string) string { // a swipe opens Search, Home closes it
		switch {
		case strings.HasPrefix(cmd, "media 64"):
			show()
		case strings.HasPrefix(cmd, "touch"), strings.HasPrefix(cmd, "abs"):
			show(image.Rect(0, 0, 1554, 900))
		}
		return "ok"
	}
	want(Request{Cmd: "start"}, "no_devices")
	b.Status(`{"hid":"off","peer":""}`)
	if e := want(Request{Cmd: "add", Text: "my ipad"}, "ipad_bluetooth_off+ipad_not_mirroring"); !strings.Contains(e, "SECOND: ") {
		t.Error(e)
	}
	const pad, phone = "connection request from Ann (iPad13,1) with deviceID = C2:01\n", "connection request from Bo (iPhone17,1) with deviceID = C2:02\n"
	mirrors(pad)
	b.Status(`{"hid":"ok","peer":"aa01"}`)
	show()
	if got := want(Request{Cmd: "add", Text: " my  ipad"}, ""); !strings.HasPrefix(got, `"my ipad" added (iPad13,1).`) {
		t.Error(got)
	}
	if got := s.Config.List(); len(got) != 1 || got[0] != (config.Device{Name: "my ipad", Model: "iPad13,1", ScreenName: "Ann", ScreenID: "C2:01", Bluetooth: "aa01", Board: "246f28aa6ad5"}) {
		t.Fatalf("%+v", got)
	}
	want(Request{Cmd: "home"}, "")
	want(Request{Cmd: "start", Device: "tablet"}, "unknown_device")

	mirrors(pad + phone)
	show()
	want(Request{Cmd: "home"}, "other_device_mirroring")
	b.Status(`{"hid":"ok","peer":"bb02"}`)
	want(Request{Cmd: "start", Device: "ipad"}, "other_device_bluetooth+other_device_mirroring")
	show()
	want(Request{Cmd: "add", Text: "ipad"}, "name_taken")
	show()
	want(Request{Cmd: "add", Text: "phone"}, "")
	want(Request{Cmd: "home", Device: "my ipad"}, "not_connected")
	want(Request{Cmd: "start"}, "several_devices")

	mirrors(phone + strings.Replace(pad, "C2:01", "C2:09", 1)) // the iPad with a new address
	b.Status(`{"hid":"ok","peer":"aa01"}`)
	show()
	want(Request{Cmd: "start", Device: "my ipad"}, "")
	if got := find(s.Config.List(), "my ipad"); got.ScreenID != "C2:09" {
		t.Errorf("%+v", got)
	}
	want(Request{Cmd: "add", Text: "tablet"}, "") // another name for the same
	if got := names(s.Config.List()); got != `"phone", "tablet"` {
		t.Error(got)
	}
	if again, err := config.Load(s.Dir); err != nil || len(again.List()) != 2 || again.Key(mustHex("246f28aa6ad5")) == nil {
		t.Errorf("not kept: %v", err)
	}
	if r, _ := call(t, c, Request{Cmd: "remove", Text: "phone"}); r.Status != "ok" || len(s.Config.List()) != 1 {
		t.Errorf("%+v", r)
	}
	_, data := call(t, c, Request{Cmd: "devices"})
	if list, _ := data["devices"].([]any); len(list) != 1 || list[0].(map[string]any)["bluetooth"] != "connected" || list[0].(map[string]any)["screen"] != "not mirroring" {
		t.Errorf("%v", data)
	}
}

// The board changes to the device that is asked for, and pairs with a new one when told to.
func TestSwap(t *testing.T) {
	b := fakeBoard()
	c, s := start(t, fakeTransport{b})
	defer func(d time.Duration) { swapMost = d }(swapMost)
	swapMost = 300 * time.Millisecond
	call(t, c, Request{Cmd: "pair"})
	s.Config.Update(func([]config.Device) []config.Device {
		return []config.Device{{Name: "my ipad", Model: "iPad13,1", Bluetooth: "aa01", Board: "246f28aa6ad5"}}
	})
	b.Status(`{"hid":"ok","peer":"aa01","device":0,"pairing":0}`)
	if r, data := call(t, c, Request{Cmd: "pairdevice"}); r.Status != "ok" || !strings.Contains(data["message"].(string), `"botfingers 6AD5"`) {
		t.Fatalf("%+v", r)
	}
	b.Status(`{"hid":"ok","peer":"bb02","device":1,"pairing":0}`)
	time.Sleep(50 * time.Millisecond)
	if r, _ := call(t, c, Request{Cmd: "add", Text: "my android phone", Args: map[string]any{"android": true}}); r.Status != "ok" && !strings.Contains(r.Error, "ipad_not_mirroring") {
		t.Fatalf("%+v", r)
	}
	if d := find(s.Config.List(), "android phone"); d == nil || d.Slot != 1 || d.Bluetooth != "bb02" || d.Model != android {
		t.Fatalf("%+v", s.Config.List())
	}
	if r, _ := call(t, c, Request{Cmd: "start", Device: "my android phone"}); !strings.HasPrefix(r.Error, "no_android_screen: ") {
		t.Fatalf("%+v", r)
	}
	b.Handle = func(cmd string) string {
		if cmd == "device 0" {
			go b.Status(`{"hid":"off","peer":"","device":0,"pairing":0}`)
		}
		return "ok"
	}
	if r, _ := call(t, c, Request{Cmd: "start", Device: "ipad"}); !strings.HasPrefix(r.Error, "ipad_bluetooth_off") {
		t.Fatalf("%+v", r)
	}
	if got := strings.Join(b.Commands, ","); got != "ping,pair,device 0" {
		t.Errorf("board got %s", got)
	}
}
