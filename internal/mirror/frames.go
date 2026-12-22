package mirror

import (
	"bytes"
	"hash/fnv"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Frame is one picture of a device's screen. A screen where nothing moves sends none.
type Frame struct {
	Img     *image.RGBA
	JPEG    []byte
	New     bool // another picture than the last one
	At      time.Time
	Android bool // from Miracast, not from UxPlay
}

// Watch hands on every frame UxPlay writes, for ever.
func (r *Receiver) Watch(show func(Frame)) { watch(r.frames, show) }

func watch(dir string, show func(Frame)) {
	var last string
	var mod time.Time
	var sum uint64
	var f Frame
	for ; ; time.Sleep(20 * time.Millisecond) {
		name, at := newest(dir)
		if name == "" || name == last && at.Equal(mod) {
			continue
		}
		data, err := readShared(name)
		if err != nil {
			continue
		}
		h := fnv.New64a()
		h.Write(data)
		s := h.Sum64()
		if f.New = f.Img == nil || s != sum; f.New {
			dec, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				continue // half written: the next look gets it whole
			}
			rgba := image.NewRGBA(dec.Bounds()) // quicker to compare than JPEG's own colours
			draw.Draw(rgba, rgba.Bounds(), dec, dec.Bounds().Min, draw.Src)
			f.Img, f.JPEG, sum = rgba, data, s
		}
		f.At = time.Now()
		if last == "" { // it may have been there for hours
			f.At = at
		}
		last, mod = name, at
		show(f)
	}
}

// newest is the most recently finished frame in dir. GStreamer writes NAME.jpg.XXXXXX and renames it: those are
// skipped, as an open file would block the rename and end the mirroring.
func newest(dir string) (string, time.Time) {
	es, _ := os.ReadDir(dir)
	best, at := "", time.Time{}
	for _, e := range es {
		if !strings.HasSuffix(e.Name(), ".jpg") {
			continue
		}
		if fi, err := e.Info(); err == nil && !e.IsDir() && fi.ModTime().After(at) {
			best, at = filepath.Join(dir, e.Name()), fi.ModTime()
		}
	}
	return best, at
}
