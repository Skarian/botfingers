package daemon

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Skarian/botfingers/internal/config"
	"github.com/Skarian/botfingers/internal/mirror"
)

// The owner's devices by name ("my ipad"). Each is known from two sides: the screen (UxPlay says who mirrors) and
// Bluetooth (the board says whose address it is connected to). That both are the same device shows when it gets its
// name: a swipe through the board must change the picture.

// simple is a name for comparing: "My iPad" and "ipad" are the same.
func simple(name string) string {
	name = strings.ToLower(strings.ReplaceAll(strings.Join(strings.Fields(name), " "), "’", "'"))
	return strings.TrimPrefix(strings.TrimPrefix(name, "my "), "the ")
}

// find is the device that a name means: its own, the one it mirrors under, or its kind if there is one of that kind.
func find(all []config.Device, name string) *config.Device {
	want := simple(name)
	for _, is := range []func(config.Device) bool{
		func(d config.Device) bool { return simple(d.Name) == want },
		func(d config.Device) bool { return simple(d.ScreenName) == want },
		func(d config.Device) bool { return strings.ToLower(strings.TrimRight(d.Model, "0123456789,")) == want },
	} {
		var hits []config.Device
		for _, d := range all {
			if want != "" && is(d) {
				hits = append(hits, d)
			}
		}
		if len(hits) == 1 {
			return &hits[0]
		}
	}
	return nil
}

func names(all []config.Device) string {
	var ns []string
	for _, d := range all {
		ns = append(ns, fmt.Sprintf("%q", d.Name))
	}
	return strings.Join(ns, ", ")
}

// which device a request means (nil: none in particular), and which board.
func (s *Server) which(req Request) (*config.Device, string, error) {
	all := s.Config.List()
	if req.Cmd == "add" {
		return nil, "", nil
	}
	if d := find(all, req.Device); d != nil {
		return d, d.Board, nil
	}
	if req.Device != "" && len(s.Config.Match(req.Device)) == 0 && len(all) > 0 {
		return nil, "", &Problem{Code: "unknown_device", What: fmt.Sprintf("There is no device named %q.", req.Device),
			Next: "Use one of: " + names(all) + ". For a new one, call add_device."}
	}
	if req.Cmd != "start" {
		if req.Device == "" {
			s.mu.Lock()
			defer s.mu.Unlock()
			return nil, s.current, nil
		}
		return nil, req.Device, nil
	}
	switch len(all) {
	case 0:
		return nil, "", &Problem{Code: "no_devices", What: "No device has been added yet.",
			Next: `Ask the user what to call it (such as "my ipad"), then call add_device with that name.`}
	case 1:
		return &all[0], all[0].Board, nil
	}
	return nil, "", &Problem{Code: "several_devices", What: "There is more than one device.", Next: "Call connect with device, one of: " + names(all) + "."}
}

// android (under c.mu): the device we are connected to is one. Its screen comes from Miracast, and it needs neither Zoom nor
// an orientation (fit).
func (c *Conn) android() bool { return c.device != nil && c.device.Model == mirror.Android }

func (c *Conn) isAndroid() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.android()
}

// swap changes the board to the device we want, and waits for it to come: it connects by itself when it sees the board.
func (c *Conn) swap(ctx context.Context) error {
	st, d := c.firstStatus(), c.onDevice()
	at := func(k string) int { n, _ := st[k].(float64); return int(n) }
	if d == nil || st["device"] == nil || at("device") == d.Slot && at("pairing") == 0 {
		return nil
	}
	if _, err := c.Send(ctx, fmt.Sprintf("device %d", d.Slot)); err != nil {
		if strings.Contains(err.Error(), "paired there") {
			return &Problem{Code: "pair_again", What: fmt.Sprintf("The board no longer knows %q.", d.Name),
				Next: fmt.Sprintf("Tell the user: on %q open the Bluetooth settings and forget %q if it is listed. Then call pair_device, and add_device with the same name.", d.Name, c.Name)}
		}
		return err
	}
	for end := time.Now().Add(swapMost); time.Now().Before(end); {
		if err := sleepCtx(ctx, 100*time.Millisecond); err != nil {
			return err
		}
		if st, _ = c.Status(); at("device") == d.Slot && st["hid"] == "ok" {
			return nil
		}
	}
	return nil // bluetoothUp says what is missing
}

// swapMost is how long a device in range takes at most to come.
var swapMost = 15 * time.Second

// pairDevice lets a new device pair with the board.
func (c *Conn) pairDevice(ctx context.Context) (any, error) {
	if _, err := c.Send(ctx, "pair"); err != nil {
		return nil, err
	}
	c.setDevice(nil)
	return map[string]string{"message": fmt.Sprintf("The board is ready to pair with a new device for 3 minutes.\nNEXT: Tell the user: on the new device open the Bluetooth settings, tap %q under the other or available devices, and Pair. "+
		"An iPad or iPhone also needs Settings > Accessibility > Zoom turned on, and to mirror to this computer: Control Center > Screen Mirroring > %q. "+
		"An Android device needs no Zoom, and mirrors with Smart View (Samsung) or Cast in its Quick Settings. "+
		"When they say it is done, call add_device with the name they want for it. Without a new device the board goes back to the one before by itself.", c.Name, mirror.Name)}, nil
}

func (c *Conn) setDevice(d *config.Device) {
	c.mu.Lock()
	defer c.mu.Unlock()
	was := c.android()
	c.device = d
	if is := c.android(); is != was { // the other screen
		c.frame, c.shown, c.seen, c.updated, c.pad.shape = nil, nil, nil, time.Time{}, 0
		if f := c.latest[kind(is)]; f.Img != nil {
			c.frame, c.updated, c.changed = f.Img, f.At, f.At
			rec.add(f.JPEG, time.Now(), lookAt(f.Img))
		}
	}
}

func (c *Conn) onDevice() *config.Device {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.device
}

// isOn: the board was connected to that device last.
func (c *Conn) isOn(d *config.Device) error {
	if on := c.onDevice(); d == nil || on != nil && on.Name == d.Name {
		return nil
	}
	return &Problem{Code: "not_connected", What: fmt.Sprintf("You are not connected to %q. Nothing was sent.", d.Name), Next: "Call connect with that device first."}
}

// sameClient: cl is d. Its id can change (iPadOS makes a new address now and then), so the same name and model will do.
func sameClient(d config.Device, cl mirror.Client) bool {
	return cl.ID != "" && cl.ID == d.ScreenID || cl.Name != "" && cl.Name == d.ScreenName && cl.Model == d.Model
}

func (c *Conn) client() mirror.Client {
	switch {
	case c.isAndroid() && c.cast != nil:
		return c.cast.Client()
	case !c.isAndroid() && c.airplay != nil:
		return c.airplay.Client()
	}
	return mirror.Client{}
}

// mirroring: a device is connected to the receiver that c watches, even if nothing on its screen moves.
func (c *Conn) mirroring() bool {
	if c.isAndroid() {
		return c.cast != nil && c.cast.Connected()
	}
	return c.airplay != nil && c.airplay.Connected()
}

// rightScreen: the picture is that of the device we are connected to.
func (c *Conn) rightScreen() error {
	d, cl := c.onDevice(), c.client()
	if d == nil || d.ScreenName == "" || cl == (mirror.Client{}) || sameClient(*d, cl) {
		return nil
	}
	if d.Model == mirror.Android {
		return &Problem{Code: "other_device_mirroring", What: fmt.Sprintf("The screen that arrives is that of %q, not of %q.", cl.Name, d.Name),
			Next: fmt.Sprintf("Tell the user: on %q open the Quick Settings, tap Smart View and disconnect. Then on %q: %s Then call connect.", cl.Name, d.Name, castSteps)}
	}
	return &Problem{Code: "other_device_mirroring", What: fmt.Sprintf("The screen that arrives is that of %q (%s), not of %q.", cl.Name, cl.Model, d.Name),
		Next: fmt.Sprintf("Tell the user: on %q open Control Center, tap Screen Mirroring and Stop Mirroring. Then on %q open Control Center, tap Screen Mirroring and choose %q. Then call connect.", cl.Name, d.Name, mirror.Name)}
}

func (c *Conn) peer() string {
	st, _ := c.Status()
	p, _ := st["peer"].(string)
	return p
}

// bluetoothUp: the board is connected to the device, and to no other.
func (c *Conn) bluetoothUp() error {
	if st, _ := c.Status(); st["hid"] != "ok" {
		return noHID(c)
	}
	d, p := c.onDevice(), c.peer()
	if d == nil || p == "" || d.Bluetooth == "" || p == d.Bluetooth {
		return nil
	}
	return &Problem{Code: "other_device_bluetooth", What: fmt.Sprintf("The board's Bluetooth is connected to another device, not to %q, so touches would go there.", d.Name),
		Next: fmt.Sprintf("Tell the user: on the other device open Settings > Bluetooth, tap (i) next to %q and Disconnect. Then on %q open Settings > Bluetooth and tap %q. Then call connect.", c.Name, d.Name, c.Name)}
}

// both makes one problem of two, so that the user hears of both at once.
func both(bluetooth, screen error) error {
	if bluetooth == nil || screen == nil {
		if bluetooth != nil {
			return bluetooth
		}
		return screen
	}
	b, s := problem(bluetooth), problem(screen)
	return &Problem{Code: b.Code + "+" + s.Code, What: "Two things are missing. Bluetooth: " + b.What + " Screen: " + s.What,
		Next: "Both must be done. FIRST: " + b.Next + " SECOND: " + s.Next, Detail: s.Detail}
}

// describe is what the two sides say now of the device behind the board.
func (c *Conn) describe(name string) config.Device {
	cl := c.client()
	st, _ := c.Status()
	slot, _ := st["device"].(float64)
	return config.Device{Name: name, Model: cl.Model, ScreenName: cl.Name, ScreenID: cl.ID, Bluetooth: c.peer(), Board: c.ID, Slot: int(slot)}
}

// remember keeps what has changed since on the device that c is connected to.
func (s *Server) remember(c *Conn) error {
	d := c.onDevice()
	if d == nil {
		return nil
	}
	now := c.describe(d.Name)
	if now.ScreenName == "" {
		now.Model, now.ScreenName, now.ScreenID = d.Model, d.ScreenName, d.ScreenID
	}
	if now.Bluetooth == "" {
		now.Bluetooth = d.Bluetooth
	}
	if now == *d {
		return nil
	}
	c.setDevice(&now)
	return s.Config.Update(func(all []config.Device) []config.Device {
		for i := range all {
			if all[i].Name == now.Name {
				all[i] = now
			}
		}
		return all
	})
}

// addDevice gives the device that is connected now a name. One that has a name gets the new one.
func (s *Server) addDevice(ctx context.Context, c *Conn, req Request) (string, error) {
	name, isAndroid := strings.Join(strings.Fields(req.Text), " "), req.Args["android"] == true
	if simple(name) == "" {
		return "", &Problem{Code: "bad_request", What: "A device needs a name.", Next: `Ask the user what to call it, such as "my ipad".`}
	}
	if isAndroid {
		slot, _ := c.firstStatus()["device"].(float64)
		c.setDevice(&config.Device{Name: name, Model: mirror.Android, Board: c.ID, Slot: int(slot)})
	}
	message, err := c.start(ctx, Request{})
	if err != nil {
		c.setDevice(nil)
		return "", err
	}
	now := c.describe(name)
	same := func(d config.Device) bool {
		return now.Bluetooth != "" && now.Bluetooth == d.Bluetooth || sameClient(d, mirror.Client{Name: now.ScreenName, Model: now.Model, ID: now.ScreenID})
	}
	for _, d := range s.Config.List() {
		if simple(d.Name) == simple(name) && !same(d) {
			return "", &Problem{Code: "name_taken", What: fmt.Sprintf("Another device is named %q already.", d.Name),
				Next: "Ask the user for another name, or call remove_device first if the old one is gone."}
		}
	}
	err = s.Config.Update(func(all []config.Device) []config.Device { return append(slices.DeleteFunc(all, same), now) })
	c.setDevice(&now)
	return fmt.Sprintf("%q added (%s). %s", name, now.Model, message), err
}

func (s *Server) removeDevice(ctx context.Context, name string) (any, error) {
	all := s.Config.List()
	d := find(all, name)
	if d == nil {
		return nil, &Problem{Code: "unknown_device", What: fmt.Sprintf("There is no device named %q.", name), Next: "The devices are: " + names(all) + "."}
	}
	if c, err := s.conn(ctx, d.Board); err == nil {
		c.Send(ctx, fmt.Sprintf("forget %d", d.Slot)) // it may have been forgotten there already
	}
	err := s.Config.Update(func(all []config.Device) []config.Device {
		return slices.DeleteFunc(all, func(o config.Device) bool { return o.Name == d.Name })
	})
	return map[string]string{"removed": d.Name}, err
}

type deviceInfo struct {
	Name      string `json:"name"`
	Model     string `json:"model,omitempty"`
	Bluetooth string `json:"bluetooth"`
	Screen    string `json:"screen"`
}

// devices lists the devices with their two states, and what is in the way.
func (s *Server) devices(ctx context.Context) map[string]any {
	out, all := map[string]any{}, s.Config.List()
	on := map[mirror.Client]bool{} // who mirrors, and whether we know them
	if s.Mirror != nil && s.Mirror.Connected() {
		on[s.Mirror.Client()] = false
	}
	if s.Cast != nil && s.Cast.Connected() {
		on[s.Cast.Client()] = false
	}
	list, dead := []deviceInfo{}, map[string]bool{}
	for _, d := range all {
		i := deviceInfo{Name: d.Name, Model: d.Model, Bluetooth: "not connected", Screen: "not mirroring"}
		for cl := range on {
			if sameClient(d, cl) {
				i.Screen, on[cl] = "mirroring", true
			}
		}
		var c *Conn
		if !dead[d.Board] { // a board that is not there takes seconds to look for
			var err error
			if c, err = s.conn(ctx, d.Board); err != nil {
				dead[d.Board], out["board_problem"] = true, s.explain(err, nil, "devices").Error()
			}
		}
		if c == nil {
			i.Bluetooth = "unknown: the board can't be reached"
		} else if st := c.firstStatus(); st["hid"] == "ok" && (c.peer() == "" || d.Bluetooth == "" || c.peer() == d.Bluetooth) {
			i.Bluetooth = "connected"
		}
		list = append(list, i)
	}
	out["devices"] = list
	strange := []map[string]string{}
	for cl, known := range on {
		if !known && cl != (mirror.Client{}) {
			strange = append(strange, map[string]string{"name": cl.Name, "model": cl.Model})
		}
	}
	if len(strange) > 0 {
		out["mirroring_but_not_added"] = strange
	}
	if len(all) == 0 || len(strange) > 0 {
		out["next"] = "To add a device: it must mirror to this computer and be connected to the board's Bluetooth. If its Bluetooth is not, call pair_device first. Then ask the user what to call it, and call add_device."
	}
	return out
}
