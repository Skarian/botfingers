//! Everything that makes pixels. A macroblock is built in a small buffer with a border: `S` bytes
//! per row, the picture's neighbouring pixels in the rows above and the columns to the left.

use crate::words;

pub const S: usize = 32;

#[inline(always)]
pub fn clip(v: i32) -> u8 {
    if v & !255 == 0 { v as u8 } else { (!v >> 31) as u8 }
}

/// Adds a 4x4 block of coefficients to the pixels at `p` and clears it.
pub fn add4(c: &mut [i32; 16], b: &mut [u8], p: usize) {
    for i in 0..4 {
        let r = &mut c[i * 4..i * 4 + 4];
        let (e, f) = (r[0] + r[2], r[0] - r[2]);
        let (g, h) = ((r[1] >> 1) - r[3], r[1] + (r[3] >> 1));
        (r[0], r[1], r[2], r[3]) = (e + h, f + g, f - g, e - h);
    }
    for i in 0..4 {
        let (e, f) = (c[i] + c[i + 8], c[i] - c[i + 8]);
        let (g, h) = ((c[i + 4] >> 1) - c[i + 12], c[i + 4] + (c[i + 12] >> 1));
        for (y, v) in [e + h, f + g, f - g, e - h].into_iter().enumerate() {
            let o = &mut b[p + y * S + i];
            *o = clip(*o as i32 + ((v + 32) >> 6));
        }
    }
    *c = [0; 16];
}

/// The same for a block that has only its first coefficient.
pub fn add_dc(dc: i32, b: &mut [u8], p: usize) {
    let d = (dc + 32) >> 6;
    if d == 0 {
        return;
    }
    for y in 0..4 {
        for o in &mut b[p + y * S..p + y * S + 4] {
            *o = clip(*o as i32 + d);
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
    for x in 0..8 {
        let v = idct8([c[x], c[x + 8], c[x + 16], c[x + 24], c[x + 32], c[x + 40], c[x + 48], c[x + 56]]);
        for (y, v) in v.into_iter().enumerate() {
            let o = &mut b[p + y * S + x];
            *o = clip(*o as i32 + ((v + 32) >> 6));
        }
    }
    *c = [0; 64];
}

fn fill(b: &mut [u8], p: usize, w: usize, h: usize, v: u8) {
    for y in 0..h {
        b[p + y * S..p + y * S + w].fill(v);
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
    let last = 2 * n as i32;
    for y in 0..n as i32 {
        for x in 0..n as i32 {
            let v = match mode {
                0 => t[x as usize],
                1 => l[y as usize],
                3 => {
                    if x + y == last - 2 {
                        ((e(last - 1) + 3 * e(last) + 2) >> 2) as u8
                    } else {
                        avg3(x + y + 2)
                    }
                }
                4 => avg3(x - y),
                5 => match 2 * x - y {
                    z if z >= 0 && z & 1 == 0 => avg2(x - (y >> 1)),
                    z if z >= 0 => avg3(x - (y >> 1)),
                    -1 => avg3(0),
                    _ => avg3(2 * x + 1 - y),
                },
                6 => match 2 * y - x {
                    z if z >= 0 && z & 1 == 0 => avg2(-(y - (x >> 1)) - 1),
                    z if z >= 0 => avg3(-(y - (x >> 1))),
                    -1 => avg3(0),
                    _ => avg3(x - 1 - 2 * y),
                },
                7 if y & 1 == 0 => avg2(x + (y >> 1) + 1),
                7 => avg3(x + (y >> 1) + 2),
                _ => {
                    let (z, end) = (x + 2 * y, 2 * n as i32 - 3);
                    if z > end {
                        l[n - 1]
                    } else if z == end {
                        ((l[n - 2] as i32 + 3 * l[n - 1] as i32 + 2) >> 2) as u8
                    } else if z & 1 == 0 {
                        avg2(-(y + (x >> 1)) - 2)
                    } else {
                        avg3(-(y + (x >> 1)) - 2)
                    }
                }
            };
            b[p + y as usize * S + x as usize] = v;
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
        for y in 0..4 {
            b.copy_within(p - S..p - S + 4, p + y * S);
        }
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
        0 if top => {
            for y in 0..n {
                b.copy_within(p - S..p - S + n, p + y * S);
            }
        }
        1 if left => {
            for y in 0..n {
                let v = b[p + y * S - 1];
                b[p + y * S..p + y * S + n].fill(v);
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
        for i in (0..odd + w).step_by(4) {
            let col = place(x as usize - odd + i);
            for (j, r) in rows[..h].iter().enumerate() {
                words::copy::<1>(b, p + j * S + i, self.d, r + col);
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
    for y in 0..h {
        for (o, &v) in b[p + y * S..p + y * S + w].iter_mut().zip(&s[y * ss..y * ss + w]) {
            *o = ((*o as u32 + v as u32 + 1) >> 1) as u8;
        }
    }
}
/// Half-pixel to the right of `s`, which starts two pixels early.
fn half_h(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize, bs: usize) {
    for y in 0..h {
        let r = &s[y * S..y * S + w + 5];
        for (o, r) in b[p + y * bs..p + y * bs + w].iter_mut().zip(r.windows(6)) {
            *o = clip((tap(r[0] as i32, r[1] as i32, r[2] as i32, r[3] as i32, r[4] as i32, r[5] as i32) + 16) >> 5);
        }
    }
}
/// Half-pixel below `s`, which starts two rows early.
fn half_v(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize, bs: usize) {
    for y in 0..h {
        let r: [&[u8]; 6] = core::array::from_fn(|i| &s[(y + i) * S..(y + i) * S + w]);
        for (x, o) in b[p + y * bs..p + y * bs + w].iter_mut().enumerate() {
            *o = clip((tap(r[0][x] as i32, r[1][x] as i32, r[2][x] as i32, r[3][x] as i32, r[4][x] as i32, r[5][x] as i32) + 16) >> 5);
        }
    }
}
/// Half-pixel both ways; `s` starts two early both ways.
fn half_hv(s: &[u8], w: usize, h: usize, b: &mut [u8], p: usize) {
    let mut mid = [0i16; 16 * 21];
    for y in 0..h + 5 {
        let r = &s[y * S..y * S + w + 5];
        for (o, r) in mid[y * 16..y * 16 + w].iter_mut().zip(r.windows(6)) {
            *o = tap(r[0] as i32, r[1] as i32, r[2] as i32, r[3] as i32, r[4] as i32, r[5] as i32) as i16;
        }
    }
    for y in 0..h {
        for x in 0..w {
            let m = |i: usize| mid[(y + i) * 16 + x] as i32;
            b[p + y * S + x] = clip((tap(m(0), m(1), m(2), m(3), m(4), m(5)) + 512) >> 10);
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
    for y in 0..h {
        if w > 2 {
            words::copy_any(b, p + y * S, &a.0, s + y * S, w);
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
    let (fx, fy, x, y) = ((x & 7) as u32, (y & 7) as u32, x >> 3, y >> 3);
    if fx == 0 && fy == 0 {
        return copy::<8>(from, plane, x, y, w, h, b, p);
    }
    let mut a = Area([0; S * 21]);
    let s = from.area::<8>(plane, x, y, w + 1, h + 1, &mut a.0, 0);
    let s = &a.0[s..];
    let k = [(8 - fx) * (8 - fy), fx * (8 - fy), (8 - fx) * fy, fx * fy];
    for j in 0..h {
        let (r, n) = (&s[j * S..][..w + 1], &s[(j + 1) * S..][..w + 1]);
        for (i, o) in b[p + j * S..][..w].iter_mut().enumerate() {
            *o = ((k[0] * r[i] as u32 + k[1] * r[i + 1] as u32 + k[2] * n[i] as u32 + k[3] * n[i + 1] as u32 + 32) >> 6) as u8;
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
/// Most of a screen is like that.
#[inline(always)]
fn flat<const UPRIGHT: bool>(d: &[u8], at: usize) -> bool {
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

/// Smooths one edge, upright or level, whose far side begins at `at`. `bs` has a strength for each
/// quarter of the edge.
pub fn smooth<const UPRIGHT: bool, const LUMA: bool>(d: &mut [u8], at: usize, bs: [u8; 4], e: &Edge) {
    let (across, along) = if UPRIGHT { (1, S) } else { (S, 1) };
    let n = if LUMA { 4 } else { 2 };
    for (k, bs) in bs.into_iter().enumerate() {
        if bs == 0 || (LUMA && flat::<UPRIGHT>(d, at + k * 4 * along)) {
            continue;
        }
        for i in 0..n {
            let q = at + (k * n + i) * along;
            let px = |i: usize| d[i] as i32;
            let (p1, p0, q0, q1) = (px(q - 2 * across), px(q - across), px(q), px(q + across));
            if (p0 - q0).abs() >= e.alpha || (p1 - p0).abs() >= e.beta || (q1 - q0).abs() >= e.beta {
                continue;
            }
            if !LUMA {
                if bs == 4 {
                    d[q - across] = ((2 * p1 + p0 + q1 + 2) >> 2) as u8;
                    d[q] = ((2 * q1 + q0 + p1 + 2) >> 2) as u8;
                } else {
                    let tc = e.tc0[bs as usize - 1] as i32 + 1;
                    let v = ((((q0 - p0) << 2) + (p1 - q1) + 4) >> 3).clamp(-tc, tc);
                    d[q - across] = clip(p0 + v);
                    d[q] = clip(q0 - v);
                }
                continue;
            }
            let (p2, q2) = (px(q - 3 * across), px(q + 2 * across));
            let (ap, aq) = ((p2 - p0).abs() < e.beta, (q2 - q0).abs() < e.beta);
            if bs == 4 {
                let close = (p0 - q0).abs() < (e.alpha >> 2) + 2;
                if close && ap {
                    let p3 = px(q - 4 * across);
                    d[q - across] = ((p2 + 2 * p1 + 2 * p0 + 2 * q0 + q1 + 4) >> 3) as u8;
                    d[q - 2 * across] = ((p2 + p1 + p0 + q0 + 2) >> 2) as u8;
                    d[q - 3 * across] = ((2 * p3 + 3 * p2 + p1 + p0 + q0 + 4) >> 3) as u8;
                } else {
                    d[q - across] = ((2 * p1 + p0 + q1 + 2) >> 2) as u8;
                }
                if close && aq {
                    let q3 = d[q + 3 * across] as i32;
                    d[q] = ((p1 + 2 * p0 + 2 * q0 + 2 * q1 + q2 + 4) >> 3) as u8;
                    d[q + across] = ((p0 + q0 + q1 + q2 + 2) >> 2) as u8;
                    d[q + 2 * across] = ((2 * q3 + 3 * q2 + q1 + q0 + p0 + 4) >> 3) as u8;
                } else {
                    d[q] = ((2 * q1 + q0 + p1 + 2) >> 2) as u8;
                }
            } else {
                let tc0 = e.tc0[bs as usize - 1] as i32;
                let tc = tc0 + ap as i32 + aq as i32;
                let v = ((((q0 - p0) << 2) + (p1 - q1) + 4) >> 3).clamp(-tc, tc);
                d[q - across] = clip(p0 + v);
                d[q] = clip(q0 - v);
                if ap {
                    d[q - 2 * across] = (p1 + ((p2 + ((p0 + q0 + 1) >> 1) - 2 * p1) >> 1).clamp(-tc0, tc0)) as u8;
                }
                if aq {
                    d[q + across] = (q1 + ((q2 + ((p0 + q0 + 1) >> 1) - 2 * q1) >> 1).clamp(-tc0, tc0)) as u8;
                }
            }
        }
    }
}
