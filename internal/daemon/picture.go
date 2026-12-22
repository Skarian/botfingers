package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/jpeg"
	"math"
	"os"
	"time"

	"golang.org/x/image/draw"
)

// The pictures an agent gets: small enough for a model, taken once the screen is at rest.

const (
	shotMax     = 1024 // a picture's longer side: readable, and under half the tokens of the full 1554
	shotQuality = 75
)

// settledFrame is the screen, at rest after the last action.
func (c *Conn) settledFrame(ctx context.Context) (image.Image, error) {
	if err := c.screenUp(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	wait := c.ended.After(c.shot)
	c.mu.Unlock()
	if wait {
		c.settle(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shot = time.Now()
	return c.frame, nil
}

// picture puts the settled screen into out.
func (c *Conn) picture(ctx context.Context, out map[string]any) error {
	img, err := c.settledFrame(ctx)
	if err != nil {
		return err
	}
	pic, r, err := jpeg64(img, shotQuality, shotMax)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.shown, c.acting, c.restless = img, false, time.Since(c.changed) < answerQuiet
	if c.restless {
		out["moving"] = true
	}
	if c.pad.contentOnly(img) {
		out["note"] = "CONTENT ONLY: this app shows the mirror just its content (such as an open photo), not the iPad's screen: its buttons are there but not in this picture. " +
			"A touch lands at the same fraction of the iPad's screen as of this picture, so a button at the top right is still at the top right. " +
			"get_recording of the action that opened this often shows the buttons."
	}
	c.mu.Unlock()
	out["picture"], out["width"], out["height"], out["orientation"] = pic, r.Dx(), r.Dy(), c.orientation()
	return nil
}

// screenshot is a picture, or just the word that nothing changed: agents ask again for the one they just got. Asked
// twice, they get it: they may have lost it.
func (c *Conn) screenshot(ctx context.Context, req Request) (map[string]any, error) {
	c.mu.Lock()
	last, told := c.shown, c.toldSame
	c.mu.Unlock()
	out := map[string]any{}
	err := c.picture(ctx, out)
	same := err == nil && len(req.Of) == 2 && !told && out["moving"] == nil && sameScreen(last, c.Frame())
	c.mu.Lock()
	c.toldSame = same
	c.mu.Unlock()
	if same {
		delete(out, "picture")
		out["same"] = true
	}
	return out, err
}

// zoom is part of the last picture in full detail, not of the screen now: what it shows is where the picture has it.
func (c *Conn) zoom(req Request) (map[string]any, error) {
	c.mu.Lock()
	img := c.shown
	c.mu.Unlock()
	if img == nil {
		return nil, &Problem{Code: "no_picture", What: "There is no picture to zoom into yet.", Next: "Take a screenshot first, then use its pixels."}
	}
	pts, err := onScreen(req.Pts, req.Of, img.Bounds())
	if err != nil {
		return nil, err
	}
	var r image.Rectangle
	if len(pts) == 4 {
		r = image.Rect(int(pts[0]), int(pts[1]), int(pts[2]), int(pts[3])).Intersect(img.Bounds()) // Rect puts the corners in order
	}
	if r.Dx() < 8 || r.Dy() < 8 {
		return nil, &Problem{Code: "bad_request", What: "zoom needs a rectangle inside the picture.", Next: "Give two opposite corners, x1, y1, x2, y2, in pixels of your last picture."}
	}
	part := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(part, part.Bounds(), img, r.Min, draw.Src)
	pic, size, err := jpeg64(part, 90, shotMax)
	return map[string]any{"picture": pic, "width": size.Dx(), "height": size.Dy()}, err
}

// shapeOf a picture: its longer side by its shorter.
func shapeOf(img image.Image) float64 {
	w, h := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	return max(w, h) / min(w, h)
}

// contentOnly: an app sends the mirror something other than the iPad's screen. Photos does with an open photo: a
// 16:9 picture without its buttons (iPadOS 27.3, 2026-12-21).
func (p padState) contentOnly(img image.Image) bool {
	return p.shape > 0 && math.Abs(shapeOf(img)-p.shape) > 0.03
}

// jpeg64 makes a JPEG in base64, its longer side at most maxSize (0: as it is).
func jpeg64(img image.Image, quality, maxSize int) (string, image.Rectangle, error) {
	b := img.Bounds()
	if long := max(b.Dx(), b.Dy()); maxSize > 0 && long > maxSize {
		k := float64(maxSize) / float64(long)
		dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(b.Dx())*k+0.5)), max(1, int(float64(b.Dy())*k+0.5))))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	return base64.StdEncoding.EncodeToString(buf.Bytes()), img.Bounds(), err
}

func readJPEG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return jpeg.Decode(f)
}
