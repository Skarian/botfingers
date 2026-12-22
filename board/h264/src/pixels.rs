//! Everything that makes pixels. A macroblock is built in a small buffer with a border: `S` bytes
//! per row, the picture's neighbouring pixels in the rows above and the columns to the left.

use crate::words::{self, get, put};

pub const S: usize = 32;

#[inline(always)]
pub fn clip(v: i32) -> u8 {
    if v & !255 == 0 { v as u8 } else { (!v >> 31) as u8 }
}

/// Checks once that `h` rows of `w` pixels from `p` on are inside, for the loops that then do not.
#[inline(always)]
fn inside(b: &[u8], p: usize, w: usize, h: usize) {
    assert!(p + (h - 1) * S + w <= b.len());
}

/// Adds a 4x4 block of coefficients to the pixels at `p` and clears it.
pub fn add4(c: &mut [i32; 16], b: &mut [u8], p: usize) {
    for i in 0..4 {
        let r = &mut c[i * 4..i * 4 + 4];
        let (e, f) = (r[0] + r[2], r[0] - r[2]);
        let (g, h) = ((r[1] >> 1) - r[3], r[1] + (r[3] >> 1));
        (r[0], r[1], r[2], r[3]) = (e + h, f + g, f - g, e - h);
    }
    inside(b, p, 4, 4);
    for i in 0..4 {
        let (e, f) = (c[i] + c[i + 8], c[i] - c[i + 8]);
        let (g, h) = ((c[i + 4] >> 1) - c[i + 12], c[i + 4] + (c[i + 12] >> 1));
        plus(b, p + i, e + h);
        plus(b, p + S + i, f + g);
        plus(b, p + 2 * S + i, f - g);
        plus(b, p + 3 * S + i, e - h);
    }
    *c = [0; 16];
}

/// Adds one result of a transform to a pixel that is known to be inside.
#[inline(always)]
fn plus(b: &mut [u8], at: usize, v: i32) {
    // SAFETY: the callers checked it.
    unsafe { put(b, at, clip(get(b, at) + ((v + 32) >> 6))) }
}

/// The same for a block that has only its first coefficient.
pub fn add_dc(dc: i32, b: &mut [u8], p: usize) {
    let d = (dc + 32) >> 6;
    if d == 0 {
        return;
    }
    inside(b, p, 4, 4);
    for y in 0..4 {
        for x in 0..4 {
            plus(b, p + y * S + x, d << 6);
        }
    }
}

#[inline(always)]
fn idct8(v: [i32; 8]) -> [i32; 8] {
    let (a, b) = (v[0] + v[4], v[0] - v[4]);
    let (c, d) = ((v[2] >> 1) - v[6], v[2] + (v[6] >> 1));
    let e = [a + d, b + c, b - c, a - d];
    let p = -v[3] + v[5] - v[7] - (v[7] >> 1);
    let q = v[1] + v[7] - v[3] - (v[3] >> 1);
    let r = -v[1] + v[7] + v[5] + (v[5] >> 1);
    let s = v[3] + v[5] + v[1] + (v[1] >> 1);
    let o = [p + (s >> 2), q + (r >> 2), (q >> 2) - r, s - (p >> 2)];
    // o is, in order, what is added to e[0..4] mirrored
    [e[0] + o[3], e[1] + o[2], e[2] + o[1], e[3] + o[0], e[3] - o[0], e[2] - o[1], e[1] - o[2], e[0] - o[3]]
}

pub fn add8(c: &mut [i32; 64], b: &mut [u8], p: usize) {
    for r in c.chunks_exact_mut(8) {
        if r.iter().any(|&v| v != 0) {
            r.copy_from_slice(&idct8([r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7]]));
        }
    }
    inside(b, p, 8, 8);
    for x in 0..8 {
        let v = idct8([c[x], c[x + 8], c[x + 16], c[x + 24], c[x + 32], c[x + 40], c[x + 48], c[x + 56]]);
        for (y, v) in v.into_iter().enumerate() {
            plus(b, p + y * S + x, v);
        }
    }
    *c = [0; 64];
}

/// Fills a row of `w` pixels, a multiple of 4 from a word boundary on.
#[inline(always)]
fn row(b: &mut [u8], p: usize, w: usize, v: u8) {
    let v = [v; 4];
    for o in b[p..p + w].chunks_exact_mut(4) {
        o.copy_from_slice(&v);
    }
}
fn fill(b: &mut [u8], p: usize, w: usize, h: usize, v: u8) {
    for y in 0..h {
        row(b, p + y * S, w, v);
    }
}
fn down(b: &mut [u8], p: usize, n: usize) {
    inside(b, p, n, n);
    let above: &[u8] = &b[p - S..p - S + n];
    let mut t = Area([0; S * 21]);
    t.0[..n].copy_from_slice(above);
    for y in 0..n {
        for x in (0..n).step_by(4) {
            // SAFETY: checked above; blocks begin on a word boundary.
            unsafe { words::copy::<1>(b, p + y * S + x, &t.0, x) }
        }
    }
}

/// Predicts an `n` x `n` block from its edges: `t` is above (2n pixels), `l` to the left, `q` the corner.
/// Shared by the 4x4 and 8x8 modes, which have the same directions. DC is the caller's.
fn directional(b: &mut [u8], p: usize, n: usize, mode: u8, t: &[u8; 16], l: &[u8; 8], q: u8) {
    // The edge as one line: left from the bottom up, corner, top.
    let mut e = [0i32; 25];
    for i in 0..n {
        e[n - 1 - i] = l[i] as i32;
    }
    e[n] = q as i32;
    for i in 0..2 * n {
        e[n + 1 + i] = t[i] as i32;
    }
    let c = n as i32; // index of the corner
    let e = |i: i32| e[(c + i) as usize]; // 0 corner, 1.. top, -1.. left
    let avg2 = |i: i32| ((e(i) + e(i + 1) + 1) >> 1) as u8;
    let avg3 = |i: i32| ((e(i - 1) + 2 * e(i) + e(i + 1) + 2) >> 2) as u8;
    match mode {
        0 => each(b, p, n, |x, _| t[x as usize]),
        1 => each(b, p, n, |_, y| l[y as usize]),
        3 => {
            let last = 2 * c;
            let mut v = [0; 16]; // the same along each diagonal
            for (i, v) in v[..2 * n - 2].iter_mut().enumerate() {
                *v = avg3(i as i32 + 2);
            }
            v[2 * n - 2] = ((e(last - 1) + 3 * e(last) + 2) >> 2) as u8;
            each(b, p, n, |x, y| v[(x + y) as usize & 15]);
        }
        4 => {
            let mut v = [0; 16];
            for (i, v) in v[..2 * n - 1].iter_mut().enumerate() {
                *v = avg3(i as i32 + 1 - c);
            }
            each(b, p, n, |x, y| v[(x - y + c - 1) as usize & 15]);
        }
        5 => each(b, p, n, |x, y| match 2 * x - y {
            z if z >= 0 && z & 1 == 0 => avg2(x - (y >> 1)),
            z if z >= 0 => avg3(x - (y >> 1)),
            -1 => avg3(0),
            _ => avg3(2 * x + 1 - y),
        }),
        6 => each(b, p, n, |x, y| match 2 * y - x {
            z if z >= 0 && z & 1 == 0 => avg2(-(y - (x >> 1)) - 1),
            z if z >= 0 => avg3(-(y - (x >> 1))),
            -1 => avg3(0),
            _ => avg3(x - 1 - 2 * y),
        }),
        7 => each(b, p, n, |x, y| if y & 1 == 0 { avg2(x + (y >> 1) + 1) } else { avg3(x + (y >> 1) + 2) }),
        _ => each(b, p, n, |x, y| match x + 2 * y - (2 * c - 3) {
            1.. => l[n - 1],
            0 => ((l[n - 2] as i32 + 3 * l[n - 1] as i32 + 2) >> 2) as u8,
            z if z & 1 != 0 => avg2(-(y + (x >> 1)) - 2),
            _ => avg3(-(y + (x >> 1)) - 2),
        }),
    }
}

#[inline(always)]
fn each(b: &mut [u8], p: usize, n: usize, f: impl Fn(i32, i32) -> u8) {
    inside(b, p, n, n);
    for y in 0..n {
        for x in 0..n {
            // SAFETY: just checked.
            unsafe { put(b, p + y * S + x, f(x as i32, y as i32)) }
        }
    }
}

fn dc(b: &[u8], p: usize, n: usize, top: bool, left: bool) -> u8 {
    let t: u32 = if top { b[p - S..p - S + n].iter().map(|&v| v as u32).sum() } else { 0 };
    let l: u32 = if left { (0..n).map(|y| b[p + y * S - 1] as u32).sum() } else { 0 };
    let n = n as u32;
    match (top, left) {
        (true, true) => ((t + l + n) / (2 * n)) as u8,
        (false, false) => 128,
        _ => ((t + l + n / 2) / n) as u8,
    }
}

/// `after` says whether the four pixels above and to the right exist. False when the mode needs missing pixels.
pub fn intra4(b: &mut [u8], p: usize, mode: u8, top: bool, left: bool, corner: bool, after: bool) -> bool {
    let need = match mode {
        2 => {
            let v = dc(b, p, 4, top, left);
            fill(b, p, 4, 4, v);
            return true;
        }
        0 | 3 | 7 => top,
        1 | 8 => left,
        _ => top && left && corner,
    };
    if !need {
        return false;
    }
    if mode == 0 {
        down(b, p, 4);
        return true;
    }
    let (mut t, mut l) = ([0; 16], [0; 8]);
    if top {
        t[..4].copy_from_slice(&b[p - S..p - S + 4]);
        if after {
            t[4..8].copy_from_slice(&b[p - S + 4..p - S + 8]);
        } else {
            let v = t[3];
            t[4..8].fill(v);
        }
    }
    if left {
        for y in 0..4 {
            l[y] = b[p + y * S - 1];
        }
    }
    directional(b, p, 4, mode, &t, &l, b[p - S - 1]);
    true
}

pub fn intra8(b: &mut [u8], p: usize, mode: u8, top: bool, left: bool, corner: bool, after: bool) -> bool {
    let need = match mode {
        2 => true,
        0 | 3 | 7 => top,
        1 | 8 => left,
        _ => top && left && corner,
    };
    if !need {
        return false;
    }
    let q = b[p - S - 1] as i32;
    let (mut t, mut l, mut c) = ([0u8; 16], [0u8; 8], q);
    if top {
        let mut r = [0i32; 18]; // r[0] before the first pixel, r[17] after the last
        for x in 0..16 {
            r[x + 1] = b[p - S + if x < 8 || after { x } else { 7 }] as i32;
        }
        r[0] = if corner { q } else { r[1] };
        r[17] = r[16];
        for x in 0..16 {
            t[x] = ((r[x] + 2 * r[x + 1] + r[x + 2] + 2) >> 2) as u8;
        }
    }
    if left {
        let mut r = [0i32; 10];
        for y in 0..8 {
            r[y + 1] = b[p + y * S - 1] as i32;
        }
        r[0] = if corner { q } else { r[1] };
        r[9] = r[8];
        for y in 0..8 {
            l[y] = ((r[y] + 2 * r[y + 1] + r[y + 2] + 2) >> 2) as u8;
        }
    }
    if corner {
        c = match (top, left) {
            (true, true) => (b[p - S] as i32 + 2 * q + b[p - 1] as i32 + 2) >> 2,
            (true, false) => (3 * q + b[p - S] as i32 + 2) >> 2,
            (false, true) => (3 * q + b[p - 1] as i32 + 2) >> 2,
            _ => q,
        };
    }
    if mode == 2 {
        let st: u32 = t[..8].iter().map(|&v| v as u32).sum();
        let sl: u32 = l.iter().map(|&v| v as u32).sum();
        let v = match (top, left) {
            (true, true) => (st + sl + 8) >> 4,
            (true, false) => (st + 4) >> 3,
            (false, true) => (sl + 4) >> 3,
            _ => 128,
        };
        fill(b, p, 8, 8, v as u8);
    } else {
        directional(b, p, 8, mode, &t, &l, c as u8);
    }
    true
}

fn plane(b: &mut [u8], p: usize, n: usize) {
    let half = n / 2;
    let (mut h, mut v) = (0, 0);
    for i in 1..=half {
        h += i as i32 * (b[p - S + half - 1 + i] as i32 - b[p - S + half - 1 - i] as i32);
        v += i as i32 * (b[p + (half - 1 + i) * S - 1] as i32 - b[p + half * S - S - i * S - 1] as i32);
    }
    let (sx, sy) = if n == 16 { ((5 * h + 32) >> 6, (5 * v + 32) >> 6) } else { ((17 * h + 16) >> 5, (17 * v + 16) >> 5) };
    let a = 16 * (b[p + (n - 1) * S - 1] as i32 + b[p - S + n - 1] as i32);
    let mid = half as i32 - 1;
    for y in 0..n {
        let mut s = a - sx * mid + sy * (y as i32 - mid) + 16;
        for o in &mut b[p + y * S..p + y * S + n] {
            *o = clip(s >> 5);
            s += sx;
        }
    }
}

/// Whole-block prediction of `n` = 16 (luma) or 8 (chroma) pixels; `kind` 0 vertical, 1 horizontal, 2 DC, 3 plane.
pub fn intra_whole(b: &mut [u8], p: usize, n: usize, kind: u8, top: bool, left: bool, corner: bool) -> bool {
    match kind {
        0 if top => down(b, p, n),
        1 if left => {
            for y in 0..n {
                let v = b[p + y * S - 1];
                row(b, p + y * S, n, v);
            }
        }
        2 if n == 16 => {
            let v = dc(b, p, 16, top, left);
            fill(b, p, 16, 16, v);
        }
        2 => {
            // Each quarter of the chroma block has its own DC; the off-diagonal ones prefer one side.
            for (x, y) in [(0, 0), (4, 0), (0, 4), (4, 4)] {
                let (t, l) = match (x, y) {
                    (4, 0) if top => (true, false),
                    (0, 4) if left => (false, true),
                    _ => (top, left),
                };
                let mut sum = 0;
                if t {
                    sum += b[p - S + x..p - S + x + 4].iter().map(|&v| v as u32).sum::<u32>();
                }
                if l {
                    sum += (y..y + 4).map(|y| b[p + y * S - 1] as u32).sum::<u32>();
                }
                let v = match (t, l) {
                    (true, true) => (sum + 4) >> 3,
                    (false, false) => 128,
                    _ => (sum + 2) >> 2,
                };
                fill(b, p + y * S + x, 4, 4, v as u8);
            }
        }
        3 if top && left && corner => plane(b, p, n),
        _ => return false,
    }
    true
}

/// A picture stored macroblock by macroblock: for each 16x16 pixels of Y, 8x8 of U and 8x8 of V.
/// Its memory is slow, and this way a macroblock is one piece of it.
#[derive(Clone, Copy)]
pub struct Picture<'a> {
    pub d: &'a [u8],
    pub wide: usize,
    pub high: usize,
}
pub const BLOCK: usize = 384;
/// Where Y, U and V begin in a macroblock.
pub const PLANE: [usize; 3] = [0, 256, 320];

#[repr(align(4))]
struct Area([u8; S * 21]);

impl Picture<'_> {
    /// Copies `w` x `h` pixels from (x, y) of a plane with `N` pixels per macroblock to `b` and returns
    /// where they begin: up to three pixels after `p`, because it copies whole words. Outside the
    /// picture its edge repeats.
    #[inline(always)]
    fn area<const N: usize>(&self, plane: usize, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) -> usize {
        let (right, bottom) = ((self.wide * N) as i32, (self.high * N) as i32);
        let place = |x: usize| x / N * BLOCK + x % N;
        let mut rows = [0; 21];
        for (j, r) in rows[..h].iter_mut().enumerate() {
            let y = (y + j as i32).clamp(0, bottom - 1) as usize;
            *r = y / N * self.wide * BLOCK + PLANE[plane] + y % N * N;
        }
        if x < 0 || x + w as i32 > right {
            for i in 0..w {
                let col = place((x + i as i32).clamp(0, right - 1) as usize);
                for (j, r) in rows[..h].iter().enumerate() {
                    b[p + j * S + i] = self.d[r + col];
                }
            }
            return p;
        }
        let odd = x as usize & 3;
        inside(b, p, (odd + w).next_multiple_of(4), h);
        assert!(self.d.len() == self.wide * self.high * BLOCK);
        for i in (0..odd + w).step_by(4) {
            let col = place(x as usize - odd + i);
            for (j, r) in rows[..h].iter().enumerate() {
                // SAFETY: rows and columns are inside the picture, and so is b, as just checked.
                unsafe { words::copy::<1>(b, p + j * S + i, self.d, r + col) }
            }
        }
        p + odd
    }
}

#[inline(always)]
fn tap(a: i32, b: i32, c: i32, d: i32, e: i32, f: i32) -> i32 {
    a + f - 5 * (b + e) + 20 * (c + d)
}

fn average(b: &mut [u8], p: usize, s: &[u8], ss: usize, w: usize, h: usize) {
    inside(b, p, w, h);
    assert!((h - 1) * ss + w <= s.len());
    for y in 0..h {
        for x in 0..w {
            // SAFETY: just checked.
            unsafe { put(b, p + y * S + x, ((get(b, p + y * S + x) + get(s, y * ss + x) + 1) >> 1) as u8) }
        }
    }
}
/// Half-pixel to the right of `s`, which starts two pixels early.
fn half_h(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize, bs: usize) {
    inside(s, 0, w + 5, h);
    assert!(p + (h - 1) * bs + w <= b.len());
    for y in 0..h {
        // SAFETY: just checked.
        unsafe {
            let px = |x| get(s, y * S + x);
            let mut v = (px(0), px(1), px(2), px(3), px(4));
            for x in 0..w {
                let next = px(x + 5);
                put(b, p + y * bs + x, clip((tap(v.0, v.1, v.2, v.3, v.4, next) + 16) >> 5));
                v = (v.1, v.2, v.3, v.4, next);
            }
        }
    }
}
/// Half-pixel below `s`, which starts two rows early.
fn half_v(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize, bs: usize) {
    inside(s, 0, w, h + 5);
    assert!(p + (h - 1) * bs + w <= b.len());
    for x in 0..w {
        // SAFETY: just checked.
        unsafe {
            let px = |y| get(s, y * S + x);
            let mut v = (px(0), px(1), px(2), px(3), px(4));
            for y in 0..h {
                let next = px(y + 5);
                put(b, p + y * bs + x, clip((tap(v.0, v.1, v.2, v.3, v.4, next) + 16) >> 5));
                v = (v.1, v.2, v.3, v.4, next);
            }
        }
    }
}
/// Half-pixel both ways; `s` starts two early both ways.
fn half_hv(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize) {
    let mut mid = [0i16; 16 * 21];
    inside(s, 0, w + 5, h + 5);
    inside(b, p, w, h);
    assert!(w <= 16 && h <= 16);
    for y in 0..h + 5 {
        // SAFETY: just checked.
        unsafe {
            let px = |x| get(s, y * S + x);
            let mut v = (px(0), px(1), px(2), px(3), px(4));
            for x in 0..w {
                let next = px(x + 5);
                *mid.get_unchecked_mut(y * 16 + x) = tap(v.0, v.1, v.2, v.3, v.4, next) as i16;
                v = (v.1, v.2, v.3, v.4, next);
            }
        }
    }
    for x in 0..w {
        // SAFETY: just checked.
        unsafe {
            let m = |y: usize| *mid.get_unchecked(y * 16 + x) as i32;
            let mut v = (m(0), m(1), m(2), m(3), m(4));
            for y in 0..h {
                let next = m(y + 5);
                put(b, p + y * S + x, clip((tap(v.0, v.1, v.2, v.3, v.4, next) + 512) >> 10));
                v = (v.1, v.2, v.3, v.4, next);
            }
        }
    }
}

/// Copies whole pixels.
fn copy<const N: usize>(from: Picture, plane: usize, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    if x & 3 == 0 && w > 2 && x >= 0 && x as usize + w <= from.wide * N {
        from.area::<N>(plane, x, y, w, h, b, p);
        return;
    }
    let mut a = Area([0; S * 21]);
    let s = from.area::<N>(plane, x, y, w, h, &mut a.0, 0);
    inside(b, p, w, h);
    for y in 0..h {
        if w > 2 {
            // SAFETY: b is checked; the source is less than a row of `a`, which has more after it.
            unsafe { words::copy_any(b, p + y * S, &a.0, s + y * S, w) }
        } else {
            b[p + y * S..][..w].copy_from_slice(&a.0[s + y * S..][..w]);
        }
    }
}

/// Moves a block of luma: (x, y) in quarter pixels of the picture.
pub fn move_luma(from: Picture, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    let (fx, fy, x, y) = (x & 3, y & 3, x >> 2, y >> 2);
    if fx == 0 && fy == 0 {
        return copy::<16>(from, 0, x, y, w, h, b, p);
    }
    let mut a = Area([0; S * 21]);
    let s = from.area::<16>(0, x - 2, y - 2, w + 5, h + 5, &mut a.0, 0);
    let s = &a.0[s..];
    let (row, col) = (2 * S, 2); // from the start of s to the block's own pixels
    let mut other = [0u8; 256];
    match (fx, fy) {
        (_, 0) => {
            half_h(&s[row..], w, h, b, p, S);
            if fx != 2 {
                average(b, p, &s[row + col + (fx == 3) as usize..], S, w, h);
            }
        }
        (0, _) => {
            half_v(&s[col..], w, h, b, p, S);
            if fy != 2 {
                average(b, p, &s[row + col + (fy == 3) as usize * S..], S, w, h);
            }
        }
        (2, 2) => half_hv(s, w, h, b, p),
        (2, _) => {
            half_hv(s, w, h, b, p);
            half_h(&s[row + (fy == 3) as usize * S..], w, h, &mut other, 0, 16);
            average(b, p, &other, 16, w, h);
        }
        (_, 2) => {
            half_hv(s, w, h, b, p);
            half_v(&s[col + (fx == 3) as usize..], w, h, &mut other, 0, 16);
            average(b, p, &other, 16, w, h);
        }
        _ => {
            half_h(&s[row + (fy == 3) as usize * S..], w, h, b, p, S);
            half_v(&s[col + (fx == 3) as usize..], w, h, &mut other, 0, 16);
            average(b, p, &other, 16, w, h);
        }
    }
}

/// Moves a block of chroma: (x, y) in eighths of a pixel; `plane` is 1 for U, 2 for V.
pub fn move_chroma(from: Picture, plane: usize, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    let (fx, fy, x, y) = (x & 7, y & 7, x >> 3, y >> 3);
    if fx == 0 && fy == 0 {
        return copy::<8>(from, plane, x, y, w, h, b, p);
    }
    let mut a = Area([0; S * 21]);
    let s = from.area::<8>(plane, x, y, w + 1, h + 1, &mut a.0, 0);
    let s = &a.0[s..];
    let k = [(8 - fx) * (8 - fy), fx * (8 - fy), (8 - fx) * fy, fx * fy];
    inside(s, 0, w + 1, h + 1);
    inside(b, p, w, h);
    for y in 0..h {
        // SAFETY: just checked.
        unsafe {
            let px = |x, y| (get(s, y * S + x), get(s, y * S + S + x));
            let mut l = px(0, y);
            for x in 0..w {
                let r = px(x + 1, y);
                put(b, p + y * S + x, ((k[0] * l.0 + k[1] * r.0 + k[2] * l.1 + k[3] * r.1 + 32) >> 6) as u8);
                l = r;
            }
        }
    }
}

#[rustfmt::skip]
static ALPHA: [u8; 52] = [0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,4,4,5,6,7,8,9,10,12,13,15,17,20,22,25,28,32,36,40,45,50,56,63,71,80,90,101,113,127,144,162,182,203,226,255,255];
#[rustfmt::skip]
static BETA: [u8; 52] = [0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,0,2,2,2,3,3,3,3,4,4,4,6,6,7,7,8,8,9,9,10,10,11,11,12,12,13,13,14,14,15,15,16,16,17,17,18,18];
#[rustfmt::skip]
static TC0: [[u8; 3]; 52] = [
    [0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],[0,0,0],
    [0,0,0],[0,0,0],[0,0,0],[0,0,1],[0,0,1],[0,0,1],[0,0,1],[0,1,1],[0,1,1],[1,1,1],[1,1,1],[1,1,1],[1,1,1],[1,1,2],
    [1,1,2],[1,1,2],[1,1,2],[1,2,3],[1,2,3],[2,2,3],[2,2,4],[2,3,4],[2,3,4],[3,3,5],[3,4,6],[3,4,6],[4,5,7],[4,5,8],
    [4,6,9],[5,7,10],[6,8,11],[6,8,13],[7,10,14],[8,11,16],[9,12,18],[10,13,20],[11,15,23],[13,17,25],
];

/// How strongly an edge is smoothed at a given quality.
pub struct Edge {
    alpha: i32,
    beta: i32,
    tc0: [u8; 3],
}
impl Edge {
    pub fn new(qp: i32, a: i32, b: i32) -> Self {
        let i = (qp + a).clamp(0, 51) as usize;
        Edge { alpha: ALPHA[i] as i32, beta: BETA[(qp + b).clamp(0, 51) as usize] as i32, tc0: TC0[i] }
    }
    pub fn off(&self) -> bool {
        self.alpha == 0 || self.beta == 0
    }
}

/// Whether four rows of pixels do not change across the edge: smoothing would leave them as they are.
/// Most of a screen is like that. SAFETY: four rows or columns on each side must be inside.
#[inline(always)]
unsafe fn flat<const UPRIGHT: bool>(d: &[u8], at: usize) -> bool {
    if UPRIGHT {
        (0..4).all(|i| {
            let w = words::word(d, at + i * S);
            w == words::word(d, at + i * S - 4) && w == w.rotate_left(8)
        })
    } else {
        let w = words::word(d, at - 4 * S);
        (1..8).all(|i| w == words::word(d, at - 4 * S + i * S))
    }
}

/// The same for a whole edge of chroma, eight pixels long.
#[inline(always)]
unsafe fn flat_chroma<const UPRIGHT: bool>(d: &[u8], at: usize) -> bool {
    if UPRIGHT {
        (0..8).all(|i| {
            let w = words::word(d, at + i * S);
            w == words::word(d, at + i * S - 4) && w == w.rotate_left(8)
        })
    } else {
        (0..8).step_by(4).all(|x| {
            let w = words::word(d, at + x - 2 * S);
            (1..4).all(|i| w == words::word(d, at + x - 2 * S + i * S))
        })
    }
}

/// Smooths one edge, upright or level, whose far side begins at `at`. `bs` has a strength for each
/// quarter of the edge. False if nothing changed.
pub fn smooth<const UPRIGHT: bool, const LUMA: bool>(d: &mut [u8], at: usize, bs: [u8; 4], e: &Edge) -> bool {
    let mut touched = false;
    let (across, along) = if UPRIGHT { (1, S) } else { (S, 1) };
    let n = if LUMA { 4 } else { 2 };
    let reach = if LUMA { 4 } else { 2 };
    assert!(at >= reach * across && at + (4 * n - 1) * along + (reach - 1) * across < d.len());
    // SAFETY: this and all pixels below are inside, as just checked.
    if !LUMA && unsafe { flat_chroma::<UPRIGHT>(d, at) } {
        return false;
    }
    for (k, bs) in bs.into_iter().enumerate() {
        if bs == 0 || (LUMA && unsafe { flat::<UPRIGHT>(d, at + k * 4 * along) }) {
            continue;
        }
        for i in 0..n {
            let q = at + (k * n + i) * along;
            let px = |i: usize| unsafe { get(d, i) };
            let (p1, p0, q0, q1) = (px(q - 2 * across), px(q - across), px(q), px(q + across));
            if (p0 - q0).abs() >= e.alpha || (p1 - p0).abs() >= e.beta || (q1 - q0).abs() >= e.beta {
                continue;
            }
            touched = true;
            let (p2, q2, p3, q3) = if LUMA {
                (px(q - 3 * across), px(q + 2 * across), px(q - 4 * across), px(q + 3 * across))
            } else {
                (0, 0, 0, 0)
            };
            let mut set = |i: usize, v: u8| unsafe { put(d, i, v) };
            if !LUMA {
                if bs == 4 {
                    set(q - across, ((2 * p1 + p0 + q1 + 2) >> 2) as u8);
                    set(q, ((2 * q1 + q0 + p1 + 2) >> 2) as u8);
                } else {
                    let tc = e.tc0[bs as usize - 1] as i32 + 1;
                    let v = ((((q0 - p0) << 2) + (p1 - q1) + 4) >> 3).clamp(-tc, tc);
                    set(q - across, clip(p0 + v));
                    set(q, clip(q0 - v));
                }
                continue;
            }
            let (ap, aq) = ((p2 - p0).abs() < e.beta, (q2 - q0).abs() < e.beta);
            if bs == 4 {
                let close = (p0 - q0).abs() < (e.alpha >> 2) + 2;
                if close && ap {
                    set(q - across, ((p2 + 2 * p1 + 2 * p0 + 2 * q0 + q1 + 4) >> 3) as u8);
                    set(q - 2 * across, ((p2 + p1 + p0 + q0 + 2) >> 2) as u8);
                    set(q - 3 * across, ((2 * p3 + 3 * p2 + p1 + p0 + q0 + 4) >> 3) as u8);
                } else {
                    set(q - across, ((2 * p1 + p0 + q1 + 2) >> 2) as u8);
                }
                if close && aq {
                    set(q, ((p1 + 2 * p0 + 2 * q0 + 2 * q1 + q2 + 4) >> 3) as u8);
                    set(q + across, ((p0 + q0 + q1 + q2 + 2) >> 2) as u8);
                    set(q + 2 * across, ((2 * q3 + 3 * q2 + q1 + q0 + p0 + 4) >> 3) as u8);
                } else {
                    set(q, ((2 * q1 + q0 + p1 + 2) >> 2) as u8);
                }
            } else {
                let tc0 = e.tc0[bs as usize - 1] as i32;
                let tc = tc0 + ap as i32 + aq as i32;
                let v = ((((q0 - p0) << 2) + (p1 - q1) + 4) >> 3).clamp(-tc, tc);
                set(q - across, clip(p0 + v));
                set(q, clip(q0 - v));
                if ap {
                    set(q - 2 * across, (p1 + ((p2 + ((p0 + q0 + 1) >> 1) - 2 * p1) >> 1).clamp(-tc0, tc0)) as u8);
                }
                if aq {
                    set(q + across, (q1 + ((q2 + ((p0 + q0 + 1) >> 1) - 2 * q1) >> 1).clamp(-tc0, tc0)) as u8);
                }
            }
        }
    }
    touched
}
