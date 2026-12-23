//! Makes the pixels of one slice's macroblocks, as the reader has noted.

use crate::line::*;
use crate::pixels::*;
use crate::reader::{chroma_qp, Slice, BLOCK_X, BLOCK_Y};
use crate::vector::{self, Rows};
use crate::{words, MAX_BLOCKS, MAX_WIDE};

/// The last pixels of a macroblock before smoothing: its bottom row or right column.
#[derive(Clone, Copy)]
#[repr(C, align(4))]
struct Rim {
    y: [u8; 16],
    c: [[u8; 8]; 2],
}
const RIM: Rim = Rim { y: [0; 16], c: [[0; 8]; 2] };

/// The painter's working memory. The rims are those of the last macroblocks that were not still.
#[repr(C, align(16))]
pub struct Canvas {
    above: [Rim; MAX_WIDE],
    left: Rim,
    /// The last pixels of the rim above `corner_at`, which that macroblock has overwritten.
    corner: [u8; 3],
    corner_at: usize,
    y: Rows<{ S * 20 }>,
    c: Rows<{ S * 10 }>,
    /// The macroblock on its side, with the last pixels of its left neighbour, to smooth its upright edges.
    y_turned: Rows<{ 16 * 32 }>,
    c_turned: Rows<{ 16 * 16 }>,
    block4: [i32; 16],
    block8: [i32; 64],
}
impl Canvas {
    pub const fn new() -> Self {
        Canvas {
            above: [RIM; MAX_WIDE],
            left: RIM,
            corner: [0; 3],
            corner_at: 0,
            y: Rows([0; S * 20]),
            c: Rows([0; S * 10]),
            y_turned: Rows([0; 16 * 32]),
            c_turned: Rows([0; 16 * 16]),
            block4: [0; 16],
            block8: [0; 64],
        }
    }
    pub fn reset(&mut self) {
        self.block4 = [0; 16];
        self.block8 = [0; 64];
    }
}

/// The macroblock's first pixel in Canvas::y, and in Canvas::c for U and V.
const Y0: usize = 4 * S + 16;
const C0: [usize; 2] = [2 * S + 8, 2 * S + 24];

pub struct Painter<'a> {
    f: &'a mut Canvas,
    stale: &'a Stale,
    from: Picture<'a>,
    to: &'a mut [u8],
    wide: usize,
    s: Slice,
    x: usize,
    y: usize,
    at: usize,
}

impl<'a> Painter<'a> {
    pub fn new(f: &'a mut Canvas, stale: &'a Stale, from: Picture<'a>, to: &'a mut [u8], s: Slice) -> Self {
        let wide = from.wide;
        // Everything that reads and writes whole macroblocks without checks relies on this.
        assert!(from.d.len() == wide * from.high * BLOCK && to.len() == from.d.len() && wide * from.high <= MAX_BLOCKS);
        f.corner_at = usize::MAX;
        Painter { f, stale, from, to, wide, s, x: 0, y: 0, at: 0 }
    }

    /// Makes one macroblock. None if the data makes no sense.
    #[inline(always)]
    pub fn paint(&mut self, h: &Head, mut d: &[u32]) -> Option<()> {
        self.at = h.at as usize;
        (self.x, self.y) = (self.at % self.wide, self.at / self.wide);
        let d = &mut d;
        match h.kind {
            Kind::Still => {
                self.still(h);
                return Some(());
            }
            Kind::Moved => {
                for &part in h.part.0.iter().take(h.parts as usize) {
                    self.motion(h, part as usize);
                }
                if h.filled != 0 {
                    self.luma(h, d)?;
                }
            }
            Kind::Small => {
                self.borders(h.near);
                self.luma(h, d)?;
                self.predict_chroma(h)?;
            }
            Kind::Large => {
                self.borders(h.near);
                self.large(h, d)?;
                self.predict_chroma(h)?;
            }
            Kind::Raw => self.raw(d)?,
        }
        self.chroma(h, d)?;
        self.leave();
        if h.edges.any() {
            self.smooth(h);
        }
        self.store();
        Some(())
    }

    fn motion(&mut self, h: &Head, part: usize) {
        let (x, y, w, tall) = (part & 3, part >> 2 & 3, (part >> 4 & 3) + 1, (part >> 6) + 1);
        let mv = h.mv.0[y * 4 + x];
        let px = ((self.x * 16 + x * 4) * 4) as i32 + mv[0] as i32;
        let py = ((self.y * 16 + y * 4) * 4) as i32 + mv[1] as i32;
        move_luma(self.from, px, py, w * 4, tall * 4, &mut self.f.y.0, Y0 + y * 4 * S + x * 4);
        for i in 0..2 {
            move_chroma(self.from, 1 + i, px, py, w * 2, tall * 2, &mut self.f.c.0, C0[i] + y * 2 * S + x * 2);
        }
    }

    /// The reader has already put the last picture's pixels there.
    fn still(&mut self, h: &Head) {
        let at = self.at * BLOCK;
        for y in 0..16 {
            unsafe { words::copy::<4>(&mut self.f.y.0, Y0 + y * S, self.to, at + y * 16) };
        }
        for y in 0..8 {
            unsafe { words::copy::<2>(&mut self.f.c.0, C0[0] + y * S, self.to, at + PLANE[1] + y * 8) };
            unsafe { words::copy::<2>(&mut self.f.c.0, C0[1] + y * S, self.to, at + PLANE[2] + y * 8) };
        }
        self.smooth(h);
        self.store();
    }

    fn store(&mut self) {
        let at = self.at * BLOCK;
        let rows = (0..16)
            .map(|y| (y * 16, true, Y0 + y * S))
            .chain((0..16).map(|y| (PLANE[1] + y * 8, false, C0[y / 8] + y % 8 * S)));
        // A key frame repeats what has not changed, such as the black beside a phone's screen.
        let same = !self.s.p
            && rows.clone().all(|(o, luma, p)| {
                let (d, n) = if luma { (&self.f.y.0[..], 16) } else { (&self.f.c.0[..], 8) };
                // SAFETY: a macroblock is inside the picture (see new), the rest inside Fast.
                (0..n).step_by(4).all(|x| unsafe { words::word(self.from.d, at + o + x) == words::word(d, p + x) })
            });
        let had = !self.stale.get(self.at);
        self.stale.set(self.at, !same);
        if same && had {
            return;
        }
        for (o, luma, p) in rows {
            // SAFETY: as above.
            unsafe {
                if luma {
                    words::copy::<4>(self.to, at + o, &self.f.y.0, p);
                } else {
                    words::copy::<2>(self.to, at + o, &self.f.c.0, p);
                }
            }
        }
    }

    /// Keeps the pixels the next macroblocks may be predicted from.
    fn leave(&mut self) {
        let f = &mut *self.f;
        let (l, t) = (&mut f.left, &mut f.above[self.x]);
        f.corner = [t.y[15], t.c[0][7], t.c[1][7]];
        f.corner_at = self.at;
        unsafe { words::copy::<4>(&mut t.y, 0, &f.y.0, Y0 + 15 * S) };
        for y in 0..16 {
            l.y[y] = f.y.0[Y0 + y * S + 15];
        }
        for i in 0..2 {
            unsafe { words::copy::<2>(&mut t.c[i], 0, &f.c.0, C0[i] + 7 * S) };
            for y in 0..8 {
                l.c[i][y] = f.c.0[C0[i] + y * S + 7];
            }
        }
    }

    /// Smooths the macroblock in the small buffer, and the last pixels of its neighbours with it.
    fn smooth(&mut self, h: &Head) {
        let (at, e) = (self.at * BLOCK, &h.edges);
        if e.strength[0][0] != [0; 4] {
            let n = at - BLOCK;
            for y in 0..16 {
                unsafe { words::copy::<1>(&mut self.f.y.0, Y0 + y * S - 4, self.to, n + y * 16 + 12) };
            }
            for y in 0..8 {
                unsafe { words::copy::<1>(&mut self.f.c.0, C0[0] + y * S - 4, self.to, n + PLANE[1] + y * 8 + 4) };
                unsafe { words::copy::<1>(&mut self.f.c.0, C0[1] + y * S - 4, self.to, n + PLANE[2] + y * 8 + 4) };
            }
        }
        if self.smooth_way::<true>(h, &e.strength[0], e.qp[0]) {
            let n = at - BLOCK;
            self.stale.set(self.at - 1, true);
            for y in 0..16 {
                unsafe { words::copy::<1>(self.to, n + y * 16 + 12, &self.f.y.0, Y0 + y * S - 4) };
            }
            for y in 0..8 {
                unsafe { words::copy::<1>(self.to, n + PLANE[1] + y * 8 + 4, &self.f.c.0, C0[0] + y * S - 4) };
                unsafe { words::copy::<1>(self.to, n + PLANE[2] + y * 8 + 4, &self.f.c.0, C0[1] + y * S - 4) };
            }
        }
        if e.strength[1][0] != [0; 4] {
            let n = at - self.wide * BLOCK;
            for y in 0..4 {
                unsafe { words::copy::<4>(&mut self.f.y.0, Y0 + y * S - 4 * S, self.to, n + (12 + y) * 16) };
            }
            for y in 0..2 {
                unsafe { words::copy::<2>(&mut self.f.c.0, C0[0] + y * S - 2 * S, self.to, n + PLANE[1] + (6 + y) * 8) };
                unsafe { words::copy::<2>(&mut self.f.c.0, C0[1] + y * S - 2 * S, self.to, n + PLANE[2] + (6 + y) * 8) };
            }
        }
        if self.smooth_way::<false>(h, &e.strength[1], e.qp[1]) {
            let n = at - self.wide * BLOCK;
            self.stale.set(self.at - self.wide, true);
            for y in 0..4 {
                unsafe { words::copy::<4>(self.to, n + (12 + y) * 16, &self.f.y.0, Y0 + y * S - 4 * S) };
            }
            for y in 0..2 {
                unsafe { words::copy::<2>(self.to, n + PLANE[1] + (6 + y) * 8, &self.f.c.0, C0[0] + y * S - 2 * S) };
                unsafe { words::copy::<2>(self.to, n + PLANE[2] + (6 + y) * 8, &self.f.c.0, C0[1] + y * S - 2 * S) };
            }
        }
    }
    /// The upright or the level edges. True if pixels of the neighbour changed.
    fn smooth_way<const UPRIGHT: bool>(&mut self, h: &Head, strength: &[[u8; 4]; 4], next_qp: i32) -> bool {
        if *strength == [[0; 4]; 4] {
            return false;
        }
        let (mut touched, mine) = (false, h.qp as i32);
        let new = |a: i32, b: i32| Edge::new((a + b + 1) >> 1, self.s.alpha, self.s.beta);
        let f = &mut *self.f;
        let colours = strength[0] != [0; 4] || strength[2] != [0; 4];
        let (y, c) = (f.y.0.as_mut_ptr(), f.c.0.as_mut_ptr());
        let (yt, ct) = (f.y_turned.0.as_mut_ptr(), f.c_turned.0.as_mut_ptr());
        // SAFETY: all rows are inside these four; turned, the macroblock begins at row 16 or 8.
        unsafe {
            let turn = |back: bool| {
                let both = |a: *mut u8, b: *mut u8, t: *mut u8| {
                    if back {
                        vector::turn(t, t.add(8 * 16), 16, a, b, S);
                    } else {
                        vector::turn(a, b, S, t, t.add(8 * 16), 16);
                    }
                };
                both(y.add(Y0), y.add(Y0 + 8 * S), yt.add(16 * 16));
                if strength[0] != [0; 4] {
                    both(y.add(Y0 - 16), y.add(Y0 - 16 + 8 * S), yt);
                }
                if colours {
                    both(c.add(C0[0] - 8), c.add(C0[1] - 8), ct);
                }
            };
            if UPRIGHT {
                turn(false);
            }
            let (y, u, v, step) =
                if UPRIGHT { (yt.add(16 * 16), ct.add(8 * 16), ct.add(8 * 16 + 8), 16) } else { (y.add(Y0), c.add(C0[0]), c.add(C0[1]), S) };
            for (edge, &bs) in strength.iter().enumerate() {
                if bs == [0; 4] {
                    continue;
                }
                let qp = if edge == 0 { next_qp } else { mine };
                let strong = bs[0] == 4;
                // 8x8 blocks have no luma edge in their middle; chroma has only every other edge.
                if edge & 1 == 0 || !h.eights {
                    let e = new(mine, qp);
                    if !e.off() {
                        touched |= vector::edge(y.add(edge * 4 * step), step, &limits([&e; 2], bs, true), strong) && edge == 0;
                    }
                }
                if edge & 1 == 0 {
                    let e = self.s.chroma_qp.map(|offset| new(chroma_qp(mine, offset), chroma_qp(qp, offset)));
                    if !(e[0].off() && e[1].off()) {
                        let at = edge * 2 * step;
                        touched |= vector::edge_colour(u.add(at), v.add(at), step, &limits([&e[0], &e[1]], bs, false), strong) && edge == 0;
                    }
                }
            }
            if UPRIGHT {
                turn(true);
            }
        }
        touched
    }

    /// Puts the neighbours' pixels around the empty macroblock.
    fn borders(&mut self, near: u8) {
        let f = &mut *self.f;
        // `n` pixels of a plane of another macroblock, from the last picture.
        let last = |at: usize, p: usize, x: usize, y: usize, n: usize| {
            &self.from.d[at * BLOCK + PLANE[p] + y * if p == 0 { 16 } else { 8 } + x..][..n]
        };
        let still = |bit: u8| near >> 4 & bit != 0;
        let (at, up) = (self.at, self.at.wrapping_sub(self.wide));
        let (y1, c1) = (Y0 - S, C0.map(|c| c - S)); // the row above
        if near & ABOVE != 0 {
            let (t, still) = (&f.above[self.x], still(ABOVE));
            f.y.0[y1..][..16].copy_from_slice(if still { last(up, 0, 0, 15, 16) } else { &t.y });
            for i in 0..2 {
                f.c.0[c1[i]..][..8].copy_from_slice(if still { last(up, 1 + i, 0, 7, 8) } else { &t.c[i] });
            }
        }
        if near & RIGHT != 0 {
            let t = &f.above[self.x + 1];
            f.y.0[y1 + 16..][..8].copy_from_slice(if still(RIGHT) { last(up + 1, 0, 0, 15, 8) } else { &t.y[..8] });
        }
        if near & CORNER != 0 {
            let t = &f.above[self.x - 1];
            let c = if still(CORNER) {
                [last(up - 1, 0, 15, 15, 1)[0], last(up - 1, 1, 7, 7, 1)[0], last(up - 1, 2, 7, 7, 1)[0]]
            } else if f.corner_at == at - 1 {
                f.corner
            } else {
                [t.y[15], t.c[0][7], t.c[1][7]] // the left one was still and has left it there
            };
            f.y.0[y1 - 1] = c[0];
            f.c.0[c1[0] - 1] = c[1];
            f.c.0[c1[1] - 1] = c[2];
        }
        if near & LEFT != 0 {
            let (l, still) = (&f.left, still(LEFT));
            for y in 0..16 {
                f.y.0[Y0 + y * S - 1] = if still { last(at - 1, 0, 15, y, 1)[0] } else { l.y[y] };
            }
            for i in 0..2 {
                for y in 0..8 {
                    f.c.0[C0[i] + y * S - 1] = if still { last(at - 1, 1 + i, 7, y, 1)[0] } else { l.c[i][y] };
                }
            }
        }
    }

    /// The luma blocks: coefficients, on top of a prediction that intra macroblocks make block by block.
    fn luma(&mut self, h: &Head, d: &mut &[u32]) -> Option<()> {
        let small = h.kind == Kind::Small;
        let near = |bit| h.near & bit != 0;
        for i in 0..16 {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let (p, bit) = (Y0 + y * 4 * S + x * 4, y * 4 + x);
            if small && (!h.eights || i & 3 == 0) {
                let (top, left) = (y > 0 || near(ABOVE), x > 0 || near(LEFT));
                let corner = match (x, y) {
                    (0, 0) => near(CORNER),
                    (0, _) => near(LEFT),
                    (_, 0) => near(ABOVE),
                    _ => true,
                };
                let mode = h.modes.0[bit] as u8;
                let ok = if h.eights {
                    let after = [near(ABOVE), near(RIGHT), true, false][i / 4];
                    intra8(&mut self.f.y.0, p, mode, top, left, corner, after)
                } else {
                    let after = match (x, y) {
                        (3, 0) => near(RIGHT),
                        (_, 0) => near(ABOVE),
                        _ => 0b1010_1000_1010_0000 >> bit & 1 == 0,
                    };
                    intra4(&mut self.f.y.0, p, mode, top, left, corner, after)
                };
                if !ok {
                    return None;
                }
            }
            let n = h.count.0[bit];
            if h.eights {
                if n > 0 {
                    take(d, n, &mut self.f.block8)?;
                }
                if i & 3 == 3 && h.filled >> bit & 1 != 0 {
                    add8(&mut self.f.block8, &mut self.f.y.0, p - 4 * S - 4);
                }
            } else if n > 0 {
                let others = take(d, n, &mut self.f.block4)?;
                let dc = core::mem::take(&mut self.f.block4[0]);
                add(others, dc, &mut self.f.block4, &mut self.f.y.0, p);
            }
        }
        Some(())
    }

    fn large(&mut self, h: &Head, d: &mut &[u32]) -> Option<()> {
        let near = |bit| h.near & bit != 0;
        intra_whole(&mut self.f.y.0, Y0, 16, h.mode, near(ABOVE), near(LEFT), near(CORNER)).then_some(())?;
        let mut dc: &[u32] = &[0; 16];
        if h.dc {
            (dc, *d) = d.split_at_checked(16)?;
        }
        for i in 0..16 {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let others = take(d, h.count.0[y * 4 + x], &mut self.f.block4)?;
            add(others, dc[y * 4 + x] as i32, &mut self.f.block4, &mut self.f.y.0, Y0 + y * 4 * S + x * 4);
        }
        Some(())
    }

    fn raw(&mut self, d: &mut &[u32]) -> Option<()> {
        let mut words = d.iter().map(|w| w.to_ne_bytes());
        let mut rows = |b: &mut [u8], p: usize, n: usize| {
            for at in (0..n).flat_map(|y| (0..n).step_by(4).map(move |x| p + y * S + x)) {
                b[at..at + 4].copy_from_slice(&words.next()?);
            }
            Some(())
        };
        rows(&mut self.f.y.0, Y0, 16)?;
        rows(&mut self.f.c.0, C0[0], 8)?;
        rows(&mut self.f.c.0, C0[1], 8)
    }

    fn predict_chroma(&mut self, h: &Head) -> Option<()> {
        let near = |bit| h.near & bit != 0;
        let ok = C0.iter().all(|&p| intra_whole(&mut self.f.c.0, p, 8, h.mode_c, near(ABOVE), near(LEFT), near(CORNER)));
        ok.then_some(())
    }

    fn chroma(&mut self, h: &Head, d: &mut &[u32]) -> Option<()> {
        if h.level == 0 {
            return Some(());
        }
        let (dc, rest) = d.split_at_checked(8)?;
        *d = rest;
        for i in 0..8 {
            let others = take(d, h.count_c.0[i / 4][i % 4], &mut self.f.block4)?;
            let p = C0[i / 4] + (i % 4 / 2 * S + i % 2) * 4;
            add(others, dc[i] as i32, &mut self.f.block4, &mut self.f.c.0, p);
        }
        Some(())
    }
}

/// Puts the next block's `n` coefficients into `c`. Not 0 if any is at another place than the first.
#[inline(always)]
fn take(d: &mut &[u32], n: u8, c: &mut [i32]) -> Option<usize> {
    let (mine, rest) = d.split_at_checked(n as usize)?;
    *d = rest;
    let mut others = 0;
    for &v in mine {
        let at = v as usize & 63;
        *c.get_mut(at)? = v as i32 >> 8;
        others |= at;
    }
    Some(others)
}

/// Adds a 4x4 block to the pixels; `others` says whether it has more than its first coefficient.
fn add(others: usize, dc: i32, c: &mut [i32; 16], pixels: &mut [u8], p: usize) {
    if others != 0 {
        c[0] = dc;
        add4(c, pixels, p);
    } else {
        add_dc(dc, pixels, p);
    }
}
