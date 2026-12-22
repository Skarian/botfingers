package board

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

// The board's services and characteristics (docs/board-protocol.md).
const base = "6e400001-a9e8-4b1b-9c39-6d6f8a3c"

var (
	padUUID  = mustUUID(base + "0000") // on the identity the board shows an iPad
	svcUUID  = mustUUID(base + "0010")
	inUUID   = mustUUID(base + "0011")
	outUUID  = mustUUID(base + "0012")
	inNRUUID = mustUUID(base + "0013") // as inUUID, without a response to each write
)

func mustUUID(s string) bluetooth.UUID {
	u, err := bluetooth.ParseUUID(s)
	if err != nil {
		panic(err)
	}
	return u
}

// BLE talks to boards over Windows' Bluetooth. Windows never pairs with the board: the service for computers sits on an
// address of its own and needs no link encryption.
type BLE struct {
	once    sync.Once
	err     error
	adapter *bluetooth.Adapter
	mu      sync.Mutex // one scan or connect at a time
	links   sync.Map   // address → *chanLink
}

func (b *BLE) enable() error {
	b.once.Do(func() {
		b.adapter = bluetooth.DefaultAdapter
		b.adapter.SetConnectHandler(func(d bluetooth.Device, connected bool) {
			if l, ok := b.links.Load(d.Address.String()); ok && !connected {
				l.(*chanLink).drop()
			}
		})
		if err := b.adapter.Enable(); err != nil {
			b.err = fmt.Errorf("%w: %w", ErrBluetooth, err)
		}
	})
	return b.err
}

// Scan listens for boards for d.
func (b *BLE) Scan(ctx context.Context, d time.Duration) ([]Found, error) {
	if err := b.enable(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var mu sync.Mutex
	all := map[string]*seen{}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	go func() {
		<-ctx.Done()
		b.adapter.StopScan()
	}()
	err := b.adapter.Scan(func(_ *bluetooth.Adapter, r bluetooth.ScanResult) {
		mu.Lock()
		defer mu.Unlock()
		k := r.Address.String()
		s := all[k]
		if s == nil {
			s = &seen{f: Found{Addr: k, ref: r.Address}}
			all[k] = s
		}
		if n := r.LocalName(); n != "" { // the name often comes in the scan response, a separate report
			s.f.Name = n
		}
		s.svc = s.svc || r.HasServiceUUID(svcUUID)
		s.pad = s.pad || r.HasServiceUUID(padUUID)
	})
	if err != nil && ctx.Err() == nil {
		return nil, err
	}
	mu.Lock()
	defer mu.Unlock()
	return boards(all), nil
}

type seen struct {
	f        Found
	svc, pad bool // on the identity for computers, for iPads
}

// boards keeps what a computer can connect to, and what shows itself to iPads only as Taken.
func boards(all map[string]*seen) []Found {
	var out []Found
	free := map[string]bool{}
	for _, s := range all {
		if s.svc {
			if s.f.Name == "" {
				s.f.Name = "botfingers"
			}
			free[s.f.Suffix()] = true
			out = append(out, s.f)
		}
	}
	for _, s := range all {
		if !s.svc && s.pad && s.f.Suffix() != "" && !free[s.f.Suffix()] {
			s.f.Taken = true
			out = append(out, s.f)
		}
	}
	return out
}

var (
	ErrBluetooth = errors.New("bluetooth unavailable")
	ErrConnect   = errors.New("could not connect")
)

// connected: Connect gave a usable device. One that failed at once is reported as done, without a device.
func connected(dev bluetooth.Device) bool { return !reflect.ValueOf(dev).IsZero() }

// Connect opens a link to a board that Scan found.
func (b *BLE) Connect(ctx context.Context, f Found) (Link, error) {
	if err := b.enable(); err != nil {
		return nil, err
	}
	addr, ok := f.ref.(bluetooth.Address)
	if !ok {
		return nil, errors.New("board not found: scan again")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	dev, err := b.adapter.Connect(addr, bluetooth.ConnectionParams{ConnectionTimeout: bluetooth.NewDuration(10 * time.Second)})
	if err != nil {
		return nil, fmt.Errorf("%w to %s: %w", ErrConnect, f.Name, err)
	}
	if !connected(dev) {
		return nil, fmt.Errorf("%w to %s: the board dropped the link (busy, out of range, or no free Bluetooth slot)", ErrConnect, f.Name)
	}
	fail := func(err error) (Link, error) {
		dev.Disconnect()
		return nil, fmt.Errorf("%w to %s: %w", ErrConnect, f.Name, err)
	}
	svcs, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil || len(svcs) == 0 {
		return fail(fmt.Errorf("not the service botfingers needs (another firmware?): %v", err))
	}
	chars, err := svcs[0].DiscoverCharacteristics(nil)
	if err != nil {
		return fail(fmt.Errorf("characteristics missing: %v", err))
	}
	var in, out, inNR *bluetooth.DeviceCharacteristic
	for i := range chars {
		switch chars[i].UUID() {
		case inUUID:
			in = &chars[i]
		case outUUID:
			out = &chars[i]
		case inNRUUID:
			inNR = &chars[i]
		}
	}
	if in == nil || out == nil {
		return fail(errors.New("characteristics missing"))
	}
	// Frames that fit one packet go as write commands: a write request waits for its response. Longer ones (Windows
	// splits them into a long write) need requests. One write at a time keeps the frames in counter order.
	var wmu sync.Mutex
	l := newChanLink(func(p []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		if inNR != nil {
			if room, err := inNR.GetMTU(); err == nil && len(p) <= int(room) {
				_, err := inNR.WriteWithoutResponse(p)
				return err
			}
		}
		_, err := in.Write(p)
		return err
	}, func() {
		b.links.Delete(addr.String())
		dev.Disconnect()
	})
	b.links.Store(addr.String(), l)
	if err := out.EnableNotifications(func(buf []byte) { l.deliver(append([]byte{}, buf...)) }); err != nil {
		l.Close()
		return nil, fmt.Errorf("%w to %s: subscribe: %w", ErrConnect, f.Name, err)
	}
	return l, nil
}
