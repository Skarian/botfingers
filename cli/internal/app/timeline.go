package app

// botfingers: `botfingers timeline` lays the frames UxPlay's keeper saved around the latest touch commands out as a
// contact sheet, each frame stamped with its time and where the finger was, so an agent can watch what a gesture did
// frame by frame (debugging a gesture, not for every action: one sheet is one big image).

import (
	"bufio"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/onehumanbeing/esp32-iphone-agent/cli/internal/daemon"
)

type traced struct {
	at   int64
	line string
}

type stamped struct {
	at   int64
	path string
}

// fingerAt replays the commands up to t: where the finger is (natural fractions) and whether it is down.
func fingerAt(cmds []traced, t int64) (x, y float64, down, known bool) {
	var upAt int64 = -1
	for _, c := range cmds {
		if c.at > t {
			break
		}
		f := strings.Fields(c.line)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "abs":
			if len(f) >= 3 {
				ax, _ := strconv.Atoi(f[1])
				ay, _ := strconv.Atoi(f[2])
				x, y, known = float64(ax)/32767, float64(ay)/32767, true
			}
		case "press":
			down, upAt = true, -1
		case "press_for":
			ms, _ := strconv.Atoi(f[len(f)-1])
			down, upAt = true, c.at+int64(ms)
		case "release":
			down = false
		case "touch": // touch MS N x y ...: the first finger through its keyframes, then up
			if len(f) < 5 {
				continue
			}
			ms, _ := strconv.Atoi(f[1])
			n, _ := strconv.Atoi(f[2])
			pts := f[3:]
			k := len(pts) / (2 * max(n, 1))
			if k == 0 {
				continue
			}
			frac := float64(t-c.at) / float64(max(ms, 1))
			if frac >= 1 {
				frac, down = 1, false
			} else {
				down = true
			}
			i := min(int(frac*float64(k-1)+0.5), k-1)
			ax, _ := strconv.Atoi(pts[i*2*n])
			ay, _ := strconv.Atoi(pts[i*2*n+1])
			x, y, known = float64(ax)/32767, float64(ay)/32767, true
		}
		if upAt >= 0 && t >= upAt {
			down, upAt = false, -1
		}
	}
	if upAt >= 0 && t >= upAt {
		down = false
	}
	return
}

// onScreen turns a natural (portrait) fraction into one of the screen as it looks, turned by rot (pointer.natural
// backwards).
func onScreen(nx, ny float64, rot int) (float64, float64) {
	switch rot & 3 {
	case 1:
		return ny, 1 - nx
	case 2:
		return 1 - nx, 1 - ny
	case 3:
		return 1 - ny, nx
	}
	return nx, ny
}

func landscapeRot(dir string) int {
	switch os.Getenv("ESP32AGENT_IPAD_LANDSCAPE") {
	case "left":
		return 3
	case "right":
		return 1
	}
	if b, err := os.ReadFile(filepath.Join(dir, "ipad-landscape")); err == nil && strings.TrimSpace(string(b)) == "3" {
		return 3
	}
	return 1
}

func hoursBetween(from, to int64) []string {
	var hs []string
	for t := time.UnixMilli(from).Truncate(time.Hour); !t.After(time.UnixMilli(to)); t = t.Add(time.Hour) {
		hs = append(hs, t.Format("20060102-15"))
	}
	return hs
}

func readTrace(frames string, hours []string) []traced {
	var cmds []traced
	for _, h := range hours {
		f, err := os.Open(filepath.Join(frames, h, "touch.log"))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			ms, line, ok := strings.Cut(sc.Text(), " ")
			if at, err := strconv.ParseInt(ms, 10, 64); ok && err == nil {
				cmds = append(cmds, traced{at, line})
			}
		}
		f.Close()
	}
	sort.SliceStable(cmds, func(i, j int) bool { return cmds[i].at < cmds[j].at })
	return cmds
}

func (a *App) timeline(rest []string) int {
	fs := newFS(new(string))
	last := fs.Duration("last", 0, "the window: this long before now (default: the latest burst of touch commands)")
	from := fs.Int64("from", 0, "window start, unix ms")
	to := fs.Int64("to", 0, "window end, unix ms")
	most := fs.Int("max", 24, "most frames on the sheet")
	cols := fs.Int("cols", 4, "frames per row")
	width := fs.Int("width", 400, "width of each frame on the sheet")
	out := fs.String("output", "", "sheet file (default: timeline-<time>.jpg in the frames folder)")
	if _, err := parse(fs, rest); err != nil {
		return a.fail(err)
	}
	frames := filepath.Join(a.Dir, "frames")
	now := time.Now().UnixMilli()
	cmds := readTrace(frames, hoursBetween(now-2*3600_000, now))
	switch {
	case *from > 0:
		if *to == 0 {
			*to = now
		}
	case *last > 0:
		*from, *to = now-last.Milliseconds(), now
	default: // the latest burst: commands less than 3 s apart
		if len(cmds) == 0 {
			return a.fail(errors.New("no touch commands logged in the last 2 hours (is ESP32AGENT_SCREEN=uxplay?)"))
		}
		i := len(cmds) - 1
		for i > 0 && cmds[i].at-cmds[i-1].at < 3000 {
			i--
		}
		*from, *to = cmds[i].at-300, min(cmds[len(cmds)-1].at+2000, now)
	}
	var shots []stamped
	for _, h := range hoursBetween(*from, *to) {
		names, _ := filepath.Glob(filepath.Join(frames, h, "*.jpg"))
		for _, n := range names {
			if at, err := strconv.ParseInt(strings.TrimSuffix(filepath.Base(n), ".jpg"), 10, 64); err == nil &&
				at >= *from && at <= *to {
				shots = append(shots, stamped{at, n})
			}
		}
	}
	// The screen as it was at `from`: the last frame saved before it (frames are kept only when they change).
	var before stamped
	for _, h := range hoursBetween(*from-3600_000, *from) {
		names, _ := filepath.Glob(filepath.Join(frames, h, "*.jpg"))
		for _, n := range names {
			if at, err := strconv.ParseInt(strings.TrimSuffix(filepath.Base(n), ".jpg"), 10, 64); err == nil &&
				at < *from && at > before.at {
				before = stamped{at, n}
			}
		}
	}
	sort.Slice(shots, func(i, j int) bool { return shots[i].at < shots[j].at })
	if before.path != "" {
		shots = append([]stamped{before}, shots...)
	}
	if len(shots) == 0 {
		return a.fail(errors.New("no frames saved in that window"))
	}
	shots = pickFrames(shots, *most)
	var window []traced
	for _, c := range cmds {
		if c.at >= *from && c.at <= *to {
			window = append(window, c)
		}
	}
	sheet, err := drawSheet(shots, cmds, *from, *cols, *width, landscapeRot(a.Dir))
	if err != nil {
		return a.fail(err)
	}
	path := *out
	if path == "" {
		path = filepath.Join(frames, fmt.Sprintf("timeline-%d.jpg", *from))
	}
	f, err := os.Create(path)
	if err != nil {
		return a.fail(err)
	}
	err = jpeg.Encode(f, sheet, &jpeg.Options{Quality: 80})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return a.fail(err)
	}
	lines := make([]string, len(window))
	for i, c := range window {
		lines[i] = fmt.Sprintf("+%dms %s", c.at-*from, short(c.line))
	}
	stamps := make([]string, len(shots))
	for i, s := range shots {
		stamps[i] = s.path
	}
	return a.print(daemon.Response{Status: "ok", Data: map[string]any{
		"filePath": path, "from": *from, "to": *to, "frames": stamps, "commands": lines}})
}

// pickFrames keeps at most n, spread evenly over time, the first and last always.
func pickFrames(s []stamped, n int) []stamped {
	if n < 2 || len(s) <= n {
		return s
	}
	t0, t1 := s[0].at, s[len(s)-1].at
	var out []stamped
	j := 0
	for i := 0; i < n; i++ {
		t := t0 + (t1-t0)*int64(i)/int64(n-1)
		for j < len(s)-1 && abs64(s[j+1].at-t) <= abs64(s[j].at-t) {
			j++
		}
		if len(out) == 0 || out[len(out)-1].at != s[j].at {
			out = append(out, s[j])
		}
	}
	return out
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func short(line string) string {
	if f := strings.Fields(line); len(f) > 6 && f[0] == "touch" {
		return strings.Join(f[:3], " ") + fmt.Sprintf(" (%d points)", (len(f)-3)/2)
	}
	return line
}

func drawSheet(shots []stamped, cmds []traced, from int64, cols, width, rot int) (image.Image, error) {
	var cells []image.Image
	var h int
	for _, s := range shots {
		f, err := os.Open(s.path)
		if err != nil {
			return nil, err
		}
		img, err := jpeg.Decode(f)
		f.Close()
		if err != nil {
			continue
		}
		b := img.Bounds()
		h = width * b.Dy() / b.Dx()
		cell := image.NewRGBA(image.Rect(0, 0, width, h+16))
		draw.Draw(cell, cell.Bounds(), image.Black, image.Point{}, draw.Src)
		xdraw.ApproxBiLinear.Scale(cell, image.Rect(0, 16, width, h+16), img, b, draw.Src, nil)
		r := rot
		if b.Dx() < b.Dy() {
			r = 0
		}
		label := fmt.Sprintf("%+dms", s.at-from)
		if nx, ny, down, known := fingerAt(cmds, s.at); known {
			x, y := onScreen(nx, ny, r)
			px, py := int(x*float64(width)), 16+int(y*float64(h))
			ring(cell, px, py, 9, color.RGBA{255, 255, 255, 255})
			if down {
				dot(cell, px, py, 7, color.RGBA{255, 30, 30, 255})
				label += " down"
			} else {
				ring(cell, px, py, 7, color.RGBA{255, 30, 30, 255})
				label += " up"
			}
			label += fmt.Sprintf(" %d,%d", int(x*float64(b.Dx())), int(y*float64(b.Dy())))
		}
		text(cell, 3, 12, label)
		cells = append(cells, cell)
	}
	if len(cells) == 0 {
		return nil, errors.New("no frame could be read")
	}
	cols = max(1, min(cols, len(cells)))
	rows := (len(cells) + cols - 1) / cols
	ch := cells[0].Bounds().Dy()
	sheet := image.NewRGBA(image.Rect(0, 0, cols*(width+4), rows*(ch+4)))
	draw.Draw(sheet, sheet.Bounds(), image.NewUniform(color.Gray{60}), image.Point{}, draw.Src)
	for i, c := range cells {
		at := image.Pt((i%cols)*(width+4)+2, (i/cols)*(ch+4)+2)
		draw.Draw(sheet, c.Bounds().Add(at), c, image.Point{}, draw.Src)
	}
	return sheet, nil
}

func dot(img *image.RGBA, cx, cy, r int, c color.Color) {
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			if x*x+y*y <= r*r {
				img.Set(cx+x, cy+y, c)
			}
		}
	}
}

func ring(img *image.RGBA, cx, cy, r int, c color.Color) {
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			if d := x*x + y*y; d <= r*r && d >= (r-2)*(r-2) {
				img.Set(cx+x, cy+y, c)
			}
		}
	}
}

func text(img *image.RGBA, x, y int, s string) {
	d := font.Drawer{Dst: img, Src: image.White, Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
	d.DrawString(s)
}
