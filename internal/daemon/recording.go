package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// The screen is recorded only round the agent's actions. Each has a number; frames/actions.jsonl says
// what each was and when, and its frames (the ones that differ) are in frames/<yyyyMMdd-HH>/<unix ms>.jpg from
// clipBefore before it to clipAfter after its last picture.
const (
	clipBefore = 500 * time.Millisecond
	clipAfter  = time.Second
)

// Action is one line of actions.jsonl.
type Action struct {
	N           int    `json:"n"`
	Cmd         string `json:"cmd"`
	Args        string `json:"args,omitempty"` // never typed text, only its length
	Start       int64  `json:"start_ms"`       // unix ms
	End         int64  `json:"end_ms"`
	Picture     int64  `json:"picture_ms,omitempty"` // after Start: when the picture in the reply was taken
	Orientation string `json:"orientation,omitempty"`
	Changed     *bool  `json:"changed,omitempty"`
	Error       string `json:"error,omitempty"`
}

type clipFrame struct {
	data []byte
	at   time.Time
}

// keeper saves frames, and deletes the oldest hours once they take more than max.
type keeper struct {
	dir   string
	max   int64
	saved int
}

// newKeeper keeps up to BOTFINGERS_KEEP_MB (default 2048) in dir's frames folder.
func newKeeper(dir string) keeper {
	k := keeper{dir: filepath.Join(dir, "frames"), max: 2048 << 20}
	if mb, err := strconv.Atoi(os.Getenv("BOTFINGERS_KEEP_MB")); err == nil {
		k.max = int64(mb) << 20
	}
	return k
}

func (k *keeper) save(data []byte, t time.Time) {
	hour := filepath.Join(k.dir, t.Format("20060102-15"))
	if os.MkdirAll(hour, 0o755) != nil {
		return
	}
	os.WriteFile(filepath.Join(hour, strconv.FormatInt(t.UnixMilli(), 10)+".jpg"), data, 0o644)
	if k.saved++; k.saved%200 == 1 {
		go prune(k.dir, k.max)
	}
}

func prune(dir string, most int64) {
	hours, _ := filepath.Glob(filepath.Join(dir, "????????-??"))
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
	for i := 0; i < len(hours)-1 && total > most; i++ {
		if os.RemoveAll(hours[i]) == nil {
			total -= sizes[i]
		}
	}
}

type recorder struct {
	sync.Mutex
	k     keeper
	ring  []clipFrame // the last clipBefore, and the frame before it
	seen  look        // the last frame taken
	open  int         // actions running
	until time.Time   // goes on after the last one until then
	n     int         // the last action's number (0: not read yet)
}

var rec recorder

func (r *recorder) to(k keeper) {
	r.Lock()
	defer r.Unlock()
	r.k = k
}

// add takes a frame from the screen: kept on disk round an action, else in the short ring before the next.
func (r *recorder) add(data []byte, now time.Time, l look) {
	r.Lock()
	defer r.Unlock()
	if r.seen != nil && r.seen.diff(l) <= lookOther {
		return
	}
	r.seen = l
	if r.open > 0 || now.Before(r.until) {
		r.k.save(data, now)
		r.ring = append(r.ring[:0], clipFrame{data, now}) // what a next action starts from
		return
	}
	r.ring = append(r.ring, clipFrame{data, now})
	for len(r.ring) > 1 && now.Sub(r.ring[1].at) > clipBefore {
		r.ring = r.ring[1:]
	}
}

func (r *recorder) actionsFile() string { return filepath.Join(r.k.dir, "actions.jsonl") }

func (r *recorder) begin(cmd, args string) Action {
	r.Lock()
	defer r.Unlock()
	now := time.Now()
	if r.n == 0 {
		if as := r.actions(); len(as) > 0 {
			r.n = as[len(as)-1].N
		}
	}
	r.n++
	r.open++
	if r.k.dir != "" {
		first := now.Add(-clipBefore)
		for _, f := range r.ring {
			if f.at.Before(first) { // a still screen: this is how it looked when the clip starts
				f.at = first
			}
			r.k.save(f.data, f.at)
		}
	}
	return Action{N: r.n, Cmd: cmd, Args: args, Start: now.UnixMilli()}
}

func (r *recorder) end(a Action) {
	r.Lock()
	defer r.Unlock()
	now := time.Now()
	r.open--
	r.until = now.Add(clipAfter)
	a.End = now.UnixMilli()
	if r.k.dir == "" || os.MkdirAll(r.k.dir, 0o755) != nil {
		return
	}
	if f, err := os.OpenFile(r.actionsFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		b, _ := json.Marshal(a)
		f.Write(append(b, '\n'))
		f.Close()
	}
}

func (r *recorder) actions() []Action {
	if r.k.dir == "" {
		return nil
	}
	f, err := os.Open(r.actionsFile())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Action
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var a Action
		if json.Unmarshal(sc.Bytes(), &a) == nil && a.N > 0 {
			out = append(out, a)
		}
	}
	return out
}

type savedFrame struct {
	Path string `json:"path"`
	At   int64  `json:"at_ms"` // from the action's start; before it is negative
}

// frames are the kept ones from unix ms a to b, oldest first, timed from zero.
func (r *recorder) frames(a, b, zero int64) []savedFrame {
	var out []savedFrame
	last := ""
	for t := a; ; t += 60000 {
		t = min(t, b)
		hour := filepath.Join(r.k.dir, time.UnixMilli(t).Format("20060102-15"))
		if hour != last {
			es, _ := os.ReadDir(hour)
			for _, e := range es {
				at, err := strconv.ParseInt(strings.TrimSuffix(e.Name(), ".jpg"), 10, 64)
				if err == nil && at >= a && at <= b {
					out = append(out, savedFrame{filepath.Join(hour, e.Name()), at - zero})
				}
			}
		}
		if last = hour; t >= b {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

// spread picks up to n of fs, evenly over their times, first and last included.
func spread(fs []savedFrame, n int) []savedFrame {
	if len(fs) <= n || n < 2 {
		return fs
	}
	var out []savedFrame
	first, last, j := fs[0].At, fs[len(fs)-1].At, 0
	for i := range n {
		want := first + (last-first)*int64(i)/int64(n-1)
		for j < len(fs)-(n-i) && fs[j].At < want {
			j++
		}
		out = append(out, fs[j])
		j++
	}
	return out
}

// moving: whether the screen differs between any of fs.
func moving(fs []savedFrame) bool {
	var first look
	for _, f := range fs {
		im, err := readJPEG(f.Path)
		if err != nil {
			return false
		}
		if l := lookAt(im); first == nil {
			first = l
		} else if first.diff(l) > lookChanged {
			return true
		}
	}
	return false
}

// sheet lays frames out side by side, cols a row, each stamped with its time, width pixels wide.
func sheet(fs []savedFrame, cols, width int) (image.Image, error) {
	var ims []image.Image
	for _, f := range fs {
		im, err := readJPEG(f.Path)
		if err != nil {
			return nil, fmt.Errorf("reading a kept frame: %w", err)
		}
		ims = append(ims, im)
	}
	if len(ims) == 0 {
		return nil, errors.New("no frames to show")
	}
	cols = min(cols, len(ims))
	w, h := width/cols, 0
	for _, im := range ims {
		h = max(h, w*im.Bounds().Dy()/im.Bounds().Dx())
	}
	out := image.NewRGBA(image.Rect(0, 0, w*cols, h*((len(ims)+cols-1)/cols)))
	for i, im := range ims {
		at := image.Pt(i%cols*w, i/cols*h)
		r := image.Rect(0, 0, w-4, (w-4)*im.Bounds().Dy()/im.Bounds().Dx()).Add(at)
		xdraw.ApproxBiLinear.Scale(out, r, im, im.Bounds(), draw.Src, nil)
		label := fmt.Sprintf("%+d ms", fs[i].At)
		draw.Draw(out, image.Rect(0, 0, 7*len(label)+8, 17).Add(at), image.NewUniform(color.Black), image.Point{}, draw.Src)
		d := font.Drawer{Dst: out, Src: image.NewUniform(color.White), Face: basicfont.Face7x13, Dot: fixed.P(at.X+4, at.Y+13)}
		d.DrawString(label)
	}
	return out, nil
}

// recording is what was kept of one action (req.Count; 0: the last): its frames, and by req.Text a contact sheet
// ("sheet", the default), the screen at req.Ms after its start ("frame") or a video file ("video").
func (s *Server) recording(req Request) (map[string]any, error) {
	rec.Lock()
	as := rec.actions()
	rec.Unlock()
	if len(as) == 0 {
		return nil, &Problem{Code: "no_recordings", What: "Nothing is recorded yet.",
			Next: "Do an action first (or start_session, after a restart); each one is recorded under its number."}
	}
	a := as[len(as)-1]
	if req.Count > 0 {
		i := sort.Search(len(as), func(i int) bool { return as[i].N >= req.Count })
		if i == len(as) || as[i].N != req.Count {
			return nil, &Problem{Code: "no_such_action", What: fmt.Sprintf("There is no action #%d.", req.Count),
				Next: fmt.Sprintf("Use a number from an action's reply: #%d to #%d.", as[0].N, a.N)}
		}
		a = as[i]
	}
	end := time.UnixMilli(a.End).Add(clipAfter)
	time.Sleep(time.Until(end.Add(50 * time.Millisecond))) // the clip's tail is still coming in
	fs := rec.frames(a.Start-clipBefore.Milliseconds(), end.UnixMilli(), a.Start)
	if len(fs) == 0 {
		return nil, &Problem{Code: "recording_gone", What: fmt.Sprintf("No frames are kept for action #%d.", a.N),
			Next:   "The oldest recordings are deleted to save space, and nothing is recorded while the iPad isn't mirroring. Take a screenshot to see the screen now.",
			Detail: "folder " + rec.k.dir}
	}
	out := map[string]any{"action": a, "frames": fs}
	var img image.Image
	var err error
	size := 0
	switch req.Text {
	case "", "sheet":
		img, err = sheet(spread(fs, 6), 3, 1200)
	case "frame":
		best := fs[0]
		for _, f := range fs {
			if f.At <= int64(req.Ms) { // what the screen showed then
				best = f
			}
		}
		size, out["frames"] = shotMax, []savedFrame{best}
		img, err = readJPEG(best.Path)
	case "video":
		p, err := clipVideo(filepath.Join(s.Dir, "recordings"), a, fs, end.UnixMilli()-a.Start)
		if err != nil {
			return nil, err
		}
		out["video"] = p
		return out, nil
	default:
		return nil, &Problem{Code: "bad_request", What: "as must be sheet, frame or video.", Next: "Call it again with one of those."}
	}
	if err != nil {
		return nil, err
	}
	pic, r, err := jpeg64(img, shotQuality, size)
	if err != nil {
		return nil, err
	}
	out["picture"], out["width"], out["height"] = pic, r.Dx(), r.Dy()
	return out, nil
}

// clipVideo makes an MP4 of the frames at their own times.
func clipVideo(dir string, a Action, fs []savedFrame, end int64) (string, error) {
	out := filepath.Join(dir, fmt.Sprintf("%s-action-%d.mp4", time.UnixMilli(a.Start).Format("20060102-150405"), a.N))
	if fi, err := os.Stat(out); err == nil && fi.Size() > 0 {
		return out, nil
	}
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", &Problem{Code: "no_ffmpeg", What: "A video needs ffmpeg, which isn't on this computer's PATH.",
			Next:   "Use the sheet or single frames instead, or tell the user to run `winget install ffmpeg` and then `botfingers daemon stop`.",
			Detail: err.Error()}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var list bytes.Buffer
	list.WriteString("ffconcat version 1.0\n")
	entry := func(p string) {
		fmt.Fprintf(&list, "file '%s'\n", strings.ReplaceAll(filepath.ToSlash(p), "'", `'\''`))
	}
	for i, f := range fs {
		next := end
		if i+1 < len(fs) {
			next = fs[i+1].At
		}
		entry(f.Path)
		fmt.Fprintf(&list, "duration %.3f\n", float64(max(next-f.At, 1))/1000)
	}
	entry(fs[len(fs)-1].Path) // or the concat demuxer drops the last duration
	txt := out + ".txt"
	if err := os.WriteFile(txt, list.Bytes(), 0o644); err != nil {
		return "", err
	}
	defer os.Remove(txt)
	b, err := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y", "-f", "concat", "-safe", "0", "-i", txt,
		"-vf", "fps=30,scale=trunc(iw/2)*2:trunc(ih/2)*2", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-movflags", "+faststart", out).CombinedOutput()
	if err != nil {
		os.Remove(out)
		return "", &Problem{Code: "video_failed", What: "ffmpeg could not make the video.", Next: "Use the sheet or single frames instead.",
			Detail: fmt.Sprintf("%v: %s", err, bytes.TrimSpace(b))}
	}
	return out, nil
}
