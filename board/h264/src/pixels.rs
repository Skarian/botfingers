//! Everything that makes pixels. A macroblock is built in a small buffer with a border: `S` bytes
//! per row, the picture's neighbouring pixels in the rows above and the columns to the left.

use crate::pictures::*;
use crate::vector::{self, Limits, Rows};
use crate::words::{self, get, put};
use core::mem::MaybeUninit;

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
    let mut t = Rows([0; 16]);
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

impl Pictures<'_> {
    /// Copies `w` x `h` pixels, at most 21 each way, from (x, y) of a plane of the last picture, which has
    /// `N` pixels per macroblock, to rows `S` apart from `b` on. Returns where they begin: up to three
    /// pixels after `b`, because it copies whole words. Outside the picture its edge repeats.
    /// SAFETY: `b` is on a word boundary and has room for `h` rows of w + 3 pixels, in whole words.
    #[inline(always)]
    unsafe fn area<const N: usize>(&self, plane: usize, x: i32, y: i32, w: usize, h: usize, b: *mut u8) -> *mut u8 {
        let (right, bottom) = ((self.wide * N) as i32, (self.high * N) as i32);
        let whole = x >= 0 && x + w as i32 <= right;
        let odd = if whole { x as usize & 3 } else { 0 };
        let mut j = 0;
        // Piece by piece: the rows that are in the same macroblocks, or the edge again and again.
        while j < h {
            let at = y + j as i32;
            let (from, rows, step) = match at {
                ..0 => (0, at.unsigned_abs() as usize, 0),
                _ if at >= bottom => (bottom as usize - 1, h, 0),
                _ => (at as usize, N - at as usize % N, N),
            };
            let rows = rows.min(h - j);
            let (first, from) = (from / N * self.wide, PLANE[plane] + from % N * N);
            let b = b.add(j * S);
            if whole {
                for i in (0..odd + w).step_by(4) {
                    let x = x as usize - odd + i;
                    // Rows and columns are inside the picture.
                    let from = self.last(first + x / N).as_ptr().add(from + x % N);
                    for j in 0..rows {
                        *(b.add(j * S + i) as *mut u32) = *(from.add(j * step) as *const u32);
                    }
                }
            } else {
                for i in 0..w {
                    let x = (x + i as i32).clamp(0, right - 1) as usize;
                    let from = &self.last(first + x / N)[from + x % N..];
                    for j in 0..rows {
                        *b.add(j * S + i) = from[j * step];
                    }
                }
            }
            j += rows;
        }
        b.add(odd)
    }
}

/// Room for `N` bytes of rows. Setting it to zero first would take longer than some of the work in it.
type Room<const N: usize> = MaybeUninit<Rows<N>>;

/// Where a block of `w` x `h` pixels goes. SAFETY: `from` must have as many, on a word boundary if `w` > 2.
#[inline(always)]
unsafe fn place(from: *const u8, w: usize, h: usize, b: &mut [u8], p: usize) {
    inside(b, p, w, h);
    let to = b.as_mut_ptr().add(p);
    for y in 0..h {
        let (from, to) = (from.add(y * S), to.add(y * S));
        if w > 2 {
            for x in (0..w).step_by(4) {
                *(to.add(x) as *mut u32) = *(from.add(x) as *const u32);
            }
        } else {
            *(to as *mut u16) = *(from as *const u16);
        }
    }
}

/// Copies whole pixels.
fn copy<const N: usize>(from: &Pictures, plane: usize, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    inside(b, p, w, h);
    assert!(w <= 16 && h <= 16);
    // SAFETY: just checked, and blocks of four pixels or more begin on a word boundary.
    unsafe {
        if x & 3 == 0 && w > 2 && x >= 0 && x as usize + w <= from.wide * N {
            from.area::<N>(plane, x, y, w, h, b.as_mut_ptr().add(p));
            return;
        }
        let mut a = Room::<{ S * 21 }>::uninit();
        let a = a.as_mut_ptr() as *mut u8;
        let s = from.area::<N>(plane, x, y, w, h, a);
        for y in 0..h {
            if w > 2 {
                let a = core::slice::from_raw_parts(a, S * 21);
                words::copy_any(b, p + y * S, a, s.offset_from(a.as_ptr()) as usize + y * S, w);
            } else {
                b[p + y * S..][..w].copy_from_slice(core::slice::from_raw_parts(s.add(y * S), w));
            }
        }
    }
}

/// Moves a block of luma: (x, y) in quarter pixels of the picture.
pub fn move_luma(from: &Pictures, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    let (fx, fy, x, y) = (x & 3, y & 3, x >> 2, y >> 2);
    if fx == 0 && fy == 0 {
        return copy::<16>(from, 0, x, y, w, h, b, p);
    }
    assert!(w <= 16 && h <= 16);
    // SAFETY: with that everything fits: 21 rows of 24 pixels go in, 16 rows of 16 come out.
    unsafe {
        let (mut a, mut one, mut two) = (Room::<{ S * 21 }>::uninit(), Room::<{ S * 16 }>::uninit(), Room::<{ S * 17 }>::uninit());
        let s = from.area::<16>(0, x - 2, y - 2, w + 5, h + 5, a.as_mut_ptr() as *mut u8) as *const u8;
        let (one, two) = (one.as_mut_ptr() as *mut u8, two.as_mut_ptr() as *mut u8);
        let (row, col) = (2 * S, 2); // from the start of s to the block's own pixels
        let (right, below) = (s.add(row + (fy == 3) as usize * S), s.add(col + (fx == 3) as usize));
        match (fx, fy) {
            (_, 0) => {
                vector::half_h(s.add(row), one, h);
                if fx != 2 {
                    vector::average(one, below.add(row), h);
                }
            }
            (0, _) => {
                vector::half_v(s.add(col), one, h);
                if fy != 2 {
                    vector::average(one, right.add(col), h);
                }
            }
            (2, 2) => vector::half_hv(s, one, h),
            (2, _) => {
                vector::half_hv(s, one, h);
                vector::half_h(right, two, h);
                vector::average(one, two, h);
            }
            (_, 2) => {
                vector::half_hv(s, one, h);
                vector::half_v(below, two, h);
                vector::average(one, two, h);
            }
            _ => {
                vector::half_h(right, one, h);
                vector::half_v(below, two, h);
                vector::average(one, two, h);
            }
        }
        place(one, w, h, b, p);
    }
}

/// Moves a block of chroma: (x, y) in eighths of a pixel; `plane` is 1 for U, 2 for V.
pub fn move_chroma(from: &Pictures, plane: usize, x: i32, y: i32, w: usize, h: usize, b: &mut [u8], p: usize) {
    let (fx, fy, x, y) = (x & 7, y & 7, x >> 3, y >> 3);
    if fx == 0 && fy == 0 {
        return copy::<8>(from, plane, x, y, w, h, b, p);
    }
    assert!(w <= 8 && h <= 8 && h & 1 == 0);
    // SAFETY: with that everything fits.
    unsafe {
        let (mut a, mut one) = (Room::<{ S * 9 }>::uninit(), Room::<{ S * 8 }>::uninit());
        let s = from.area::<8>(plane, x, y, w + 1, h + 1, a.as_mut_ptr() as *mut u8);
        let one = one.as_mut_ptr() as *mut u8;
        vector::blend(s, one, h, [(8 - fx) * (8 - fy), fx * (8 - fy), (8 - fx) * fy, fx * fy]);
        place(one, w, h, b, p);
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

/// How strongly an edge is smoothed at a given quality. All as four equal bytes, for `limits`.
#[derive(Clone, Copy)]
pub struct Edge {
    beta: u32,
    alpha: [u32; 2],
    /// By strength: whether not to smooth, and how much a pixel may change (see Limits).
    off: [u32; 5],
    most: [u32; 5],
    minus: [u32; 5],
}
impl Edge {
    /// None if there is nothing to smooth. `extra`: 1 for colour, 0 for luma.
    pub fn new(qp: i32, a: i32, b: i32, extra: u8) -> Option<Self> {
        let i = (qp + a).clamp(0, 51) as usize;
        let (alpha, beta) = (ALPHA[i], BETA[(qp + b).clamp(0, 51) as usize]);
        if alpha == 0 || beta == 0 {
            return None;
        }
        let four = |v: u8| v as u32 * 0x0101_0101;
        let t = &TC0[i];
        let most = [0, t[0] + extra, t[1] + extra, t[2] + extra, (alpha >> 2) + 1];
        Some(Edge {
            beta: four(beta - 1),
            alpha: [four((alpha - 1) >> 1), four(alpha >> 1)],
            off: [!0, 0, 0, 0, 0],
            most: most.map(four),
            minus: most.map(|v| four(v.wrapping_neg())),
        })
    }
}
/// The limits for the sixteen places along an edge of luma. `bs` has a strength for each quarter of it;
/// 4 is for whole edges only.
pub fn limits(e: &Edge, bs: [u8; 4]) -> Limits {
    let bs = bs.map(|v| v.min(4) as usize);
    Limits { beta: [e.beta; 4], alpha: e.alpha.map(|a| [a; 4]), off: bs.map(|b| e.off[b]), most: bs.map(|b| e.most[b]), minus: bs.map(|b| e.minus[b]) }
}
/// The same for colour, U first: eight places each.
pub fn limits_colour(e: &[Option<Edge>; 2], bs: [u8; 4]) -> Limits {
    const NONE: Edge = Edge { beta: 0, alpha: [0; 2], off: [!0; 5], most: [0; 5], minus: [0; 5] };
    let [u, v] = [e[0].as_ref().unwrap_or(&NONE), e[1].as_ref().unwrap_or(&NONE)];
    let [a, b, c, d] = bs.map(|v| v.min(4) as usize);
    let half = |t: &[u32; 5], a: usize, b: usize| t[a] & 0xffff | t[b] & 0xffff_0000;
    let all = |u: &[u32; 5], v: &[u32; 5]| [half(u, a, b), half(u, c, d), half(v, a, b), half(v, c, d)];
    Limits {
        beta: [u.beta, u.beta, v.beta, v.beta],
        alpha: [0, 1].map(|i| [u.alpha[i], u.alpha[i], v.alpha[i], v.alpha[i]]),
        off: all(&u.off, &v.off),
        most: all(&u.most, &v.most),
        minus: all(&u.minus, &v.minus),
    }
}
