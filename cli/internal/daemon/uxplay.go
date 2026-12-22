package daemon

import (
	"bytes"
	"errors"
	"hash/fnv"
	"image"
	"image/draw"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// botfingers: the screen comes from a UxPlay AirPlay receiver on this computer instead of the board's own receiver
// (ESP32AGENT_SCREEN=uxplay). UxPlay writes numbered JPEG frames to a folder:
//
//	uxplay -vs "jpegenc quality=80 ! multifilesink location=DIR/%06d.jpg max-files=60"
//
// ESP32AGENT_UXPLAY_DIR names DIR. Frames round the agent's actions are also kept full size in the config dir's
// frames/<yyyyMMdd-HH>/<unix ms>.jpg (clips.go), the oldest hours going once they pass ESP32AGENT_KEEP_MB (default 2048).

func uxplay() bool { return os.Getenv("ESP32AGENT_SCREEN") == "uxplay" }

var errUxPlay = errors.New("no screen from UxPlay: on the iPad open Control Center, tap Screen Mirroring and " +
	"choose botfingers (UxPlay on this computer)")

// uxplayLive: UxPlay sent a frame lately, or an iPad is still connected to it: a screen where nothing moves sends no
// frames at all (a web page, 40 s; 2026-12-21), and the last one is how it looks.
func (c *Conn) uxplayLive() bool {
	c.mu.Lock()
	seen, at := c.frame != nil, c.updated
	c.mu.Unlock()
	return seen && (time.Since(at) < 5*time.Second || uxplayConnected())
}

func (c *Conn) watchUxPlay(configDir string) {
	StartUxPlay()
	dir := os.Getenv("ESP32AGENT_UXPLAY_DIR")
	if dir == "" {
		log.Print("uxplay: set ESP32AGENT_UXPLAY_DIR to the folder uxplay writes its frames to")
		return
	}
	k := keeper{dir: filepath.Join(configDir, "frames"), max: 2048 << 20}
	if mb, err := strconv.Atoi(os.Getenv("ESP32AGENT_KEEP_MB")); err == nil {
		k.max = int64(mb) << 20
	}
	traceTo(k.dir)
	rec.to(k)
	var last string
	var mod time.Time
	var sum uint64
	var img image.Image
	for ; ; time.Sleep(20 * time.Millisecond) {
		name, at := newestFrame(dir)
		if name == "" || name == last && at.Equal(mod) {
			continue
		}
		data, err := readShared(name)
		if err != nil {
			continue
		}
		h := fnv.New64a()
		h.Write(data)
		now := time.Now()
		if s := h.Sum64(); s != sum || img == nil {
			dec, err := jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				continue // half written: the next look gets it whole
			}
			rgba := image.NewRGBA(dec.Bounds()) // hashImage and the pointer's vision work on RGBA
			draw.Draw(rgba, rgba.Bounds(), dec, dec.Bounds().Min, draw.Src)
			img, sum = rgba, s
			rec.add(data, now, lookAt(rgba)) // round an action (clips.go)
		}
		last, mod = name, at
		c.setFrame(img, now)
	}
}

// newestFrame is the most recently finished frame in dir. GStreamer writes NAME.jpg.XXXXXX and renames it: those
// are skipped, as an open file would block the rename and end the mirroring.
func newestFrame(dir string) (string, time.Time) {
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

type keeper struct {
	dir   string
	max   int64
	saved int
}

func (k *keeper) save(data []byte, t time.Time) {
	hour := filepath.Join(k.dir, t.Format("20060102-15"))
	if os.MkdirAll(hour, 0o755) != nil {
		return
	}
	os.WriteFile(filepath.Join(hour, strconv.FormatInt(t.UnixMilli(), 10)+".jpg"), data, 0o644)
	if k.saved++; k.saved%200 == 1 {
		go k.prune()
	}
}

// prune drops the oldest hour folders while the kept frames take more than max.
func (k *keeper) prune() {
	hours, _ := filepath.Glob(filepath.Join(k.dir, "????????-??"))
	sort.Strings(hours)
	sizes, total := make([]int64, len(hours)), int64(0)
	for i, h := range hours {
		filepath.Walk(h, func(_ string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				sizes[i] += fi.Size()
			}
			return nil
		})
		total += sizes[i]
	}
	for i := 0; i < len(hours)-1 && total > k.max; i++ {
		if os.RemoveAll(hours[i]) == nil {
			total -= sizes[i]
		}
	}
}
