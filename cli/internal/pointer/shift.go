package pointer

import "image"

// botfingers: how far the screen's content scrolled between two frames, for reading long lists and finding which
// way the iPad lies.

// VShift: how far the content between columns x0 and x1, below row y0 (a fixed header above), moved up from a to
// b, in pixels (negative: down), and how well the best shift matches (mean gray difference; 0 identical, under
// about 3 a match). ok is false when no shift leaves enough of both frames to compare.
func VShift(a, b image.Image, x0, x1, y0 int) (d int, diff float64, ok bool) {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return 0, 0, false
	}
	ga, gb := ToGray(a), ToGray(b)
	x0, x1 = max(x0, 0), min(x1, ga.W)
	h := ga.H
	least := (x1 - x0) / 4 * 60 // at least some 120 rows in common
	diff = 1e18
	for s := -(h - y0 - 120); s <= h-y0-120; s++ {
		sum, n := 0, 0
		for y := max(y0, y0+s); y < min(h, h+s); y += 2 {
			ra, rb := ga.Px[y*ga.W:], gb.Px[(y-s)*gb.W:]
			for x := x0; x < x1; x += 4 {
				v := int(ra[x]) - int(rb[x])
				if v < 0 {
					v = -v
				}
				sum += v
				n++
			}
		}
		if n < least {
			continue
		}
		if m := float64(sum) / float64(n); m < diff {
			d, diff, ok = s, m, true
		}
	}
	return d, diff, ok
}
