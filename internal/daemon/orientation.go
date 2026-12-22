package daemon

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Skarian/botfingers/internal/touch"
)

// Which way round the iPad is. The touch screen's axes stay on the iPad's portrait whichever way it lies, and the
// picture shows only portrait or landscape, not which of the two.

// orientations by the quarter turns from the iPad's natural portrait.
var orientations = []string{"portrait", "landscape", "portrait_reversed", "landscape_reversed"}

// padState is what the session knows of the iPad (under Conn.mu).
type padState struct {
	upright   int  // the turn of an iPad held upright: 0 or 2
	lying     int  // and of one that lies: 1 or 3
	checked   bool // tested or set, for this shape:
	landscape bool
	misses    int     // touches in a row that changed nothing
	shape     float64 // the screen's longer side by its shorter, seen on the Home Screen; 0: not seen
}

func (p *padState) turn(wide bool) int {
	if wide {
		return p.lying
	}
	return p.upright
}

func (p *padState) set(turn int) {
	if p.landscape = turn%2 == 1; p.landscape {
		p.lying = turn
	} else {
		p.upright = turn
	}
	p.checked, p.misses = true, 0
}

// turnFile keeps a turn across restarts.
func turnFile(dir string, wide bool) string { return filepath.Join(dir, "ipad-"+shapeName(wide)) }

func (p *padState) load(dir string) {
	p.upright, p.lying = 0, 1
	says := func(wide bool, turn int) bool {
		b, _ := os.ReadFile(turnFile(dir, wide))
		return strings.TrimSpace(string(b)) == strconv.Itoa(turn)
	}
	if says(false, 2) {
		p.upright = 2
	}
	if says(true, 3) {
		p.lying = 3
	}
}

func landscape(img image.Image) bool { return img != nil && img.Bounds().Dx() > img.Bounds().Dy() }

func shapeName(wide bool) string {
	if wide {
		return "landscape"
	}
	return "portrait"
}

// turn is the screen's, for the hand.
func (c *Conn) turn() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.android() {
		return 0
	}
	return c.pad.turn(landscape(c.frame))
}

// fit turns a place on an Android screen into one on the touch screen. While it mirrors, Android lays the touch screen over
// the whole 16:9 picture it sends, black bars included, whichever way round the device is (Galaxy S23+, 2026-12-22). The
// device's screen is in the middle of that picture.
func (c *Conn) fit(p touch.Point) touch.Point {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.android() || c.frame == nil {
		return p
	}
	b := c.frame.Bounds()
	if k := float64(b.Dx()) / float64(b.Dy()) / (16. / 9); k < 1 {
		p.X = 0.5 + (p.X-0.5)*k
	} else {
		p.Y = 0.5 + (p.Y-0.5)/k
	}
	return p
}

func (c *Conn) orientation() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	wide := landscape(c.frame)
	if c.android() {
		return shapeName(wide)
	}
	name := orientations[c.pad.turn(wide)]
	if !c.pad.checked || c.pad.landscape != wide {
		name += " (not checked)"
	}
	return name
}

func (c *Conn) setTurn(turn int) error {
	c.mu.Lock()
	c.pad.set(turn)
	c.mu.Unlock()
	return os.WriteFile(turnFile(c.dir, turn%2 == 1), []byte(strconv.Itoa(turn)+"\n"), 0o644)
}

// setOrientation takes one of orientations; the picture's shape must agree.
func (c *Conn) setOrientation(name string) error {
	if c.isAndroid() {
		return &Problem{Code: "not_needed", What: "An Android device needs no orientation: touches land where they should whichever way round it is.", Next: "Go on with the last picture."}
	}
	turn := slices.Index(orientations, name)
	if turn < 0 {
		return &Problem{Code: "bad_request", What: fmt.Sprintf("There is no orientation %q.", name), Next: "Use one of: " + strings.Join(orientations, ", ") + "."}
	}
	f := c.Frame()
	if f == nil {
		return c.noScreen()
	}
	if wide := landscape(f); wide != (turn%2 == 1) {
		return &Problem{Code: "orientation_mismatch", What: fmt.Sprintf("The iPad's picture is %s now, so it can't be %s.", shapeName(wide), name),
			Next: "Set the one that matches the picture, or ask the user to turn the iPad first (Rotation Lock off in Control Center). connect finds it by itself."}
	}
	return c.setTurn(turn)
}
