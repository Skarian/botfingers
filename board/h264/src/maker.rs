//! Makes the macroblocks of one slice.

use crate::bits::Bits;
use crate::pixels::*;
use crate::{cavlc, MAX_BLOCKS, MAX_WIDE};

pub struct Slice {
    pub p: bool,
    pub qp: i32,
    pub smooth: u32, // disable_deblocking_filter_idc
    pub alpha: i32,
    pub beta: i32,
    pub has8x8: bool,
    pub chroma_qp: [i32; 2],
}

type Mv = [i16; 2];

/// What a macroblock leaves for the ones to its right and below.
#[derive(Clone, Copy)]
struct Info {
    slice: u8,
    intra: bool,
    /// Exactly as in the last picture, before smoothing. Its edge pixels are read there when needed.
    still: bool,
    qp: u8,
    filled: u8, // which of the four 4x4 blocks at this edge have coefficients
}

/// One side of a macroblock: what neighbours need of its bottom row or right column.
#[derive(Clone, Copy)]
struct Side {
    info: Info,
    count: [u8; 4],
    count_c: [[u8; 2]; 2],
    mode: [i8; 4], // of the 4x4 blocks; 2 for every other kind of macroblock
    mv: [Mv; 4],
    y: [u8; 16],
    c: [[u8; 8]; 2],
}
const SIDE: Side = Side {
    info: Info { slice: 255, intra: false, still: false, qp: 0, filled: 0 },
    count: [0; 4],
    count_c: [[0; 2]; 2],
    mode: [2; 4],
    mv: [[0; 2]; 4],
    y: [0; 16],
    c: [[0; 8]; 2],
};

/// The decoder's working memory, about 17 KB: it belongs in the fastest memory.
pub struct Fast {
    above: [Side; MAX_WIDE],
    left: Side,
    corner: Side,
    y: [u8; S * 17],
    c: [u8; S * 9],
    block4: [i32; 16],
    block8: [i32; 64],
    pub stale: [u8; MAX_BLOCKS],
}
impl Fast {
    pub const fn new() -> Self {
        Fast {
            above: [SIDE; MAX_WIDE],
            left: SIDE,
            corner: SIDE,
            y: [0; S * 17],
            c: [0; S * 9],
            block4: [0; 16],
            block8: [0; 64],
            stale: [1; MAX_BLOCKS],
        }
    }
    pub fn reset(&mut self) {
        self.stale.fill(1);
        self.block4 = [0; 16];
        self.block8 = [0; 64];
    }
    pub fn new_picture(&mut self) {
        for a in &mut self.above {
            a.info.slice = 255;
        }
    }
}
impl Default for Fast {
    fn default() -> Self {
        Self::new()
    }
}

const Y0: usize = S + 8; // the macroblock's first pixel in Fast::y
const C0: [usize; 2] = [S + 8, S + 24]; // and in Fast::c, for U and V

/// Position of a 4x4 block in decoding order, and back.
const BLOCK_X: [usize; 16] = [0, 1, 0, 1, 2, 3, 2, 3, 0, 1, 0, 1, 2, 3, 2, 3];
const BLOCK_Y: [usize; 16] = [0, 0, 1, 1, 0, 0, 1, 1, 2, 2, 3, 3, 2, 2, 3, 3];
const ORDER: [[u8; 4]; 4] = [[0, 1, 4, 5], [2, 3, 6, 7], [8, 9, 12, 13], [10, 11, 14, 15]];
static ZIGZAG4: [u8; 16] = [0, 1, 4, 8, 5, 2, 3, 6, 9, 12, 13, 10, 7, 11, 14, 15];
#[rustfmt::skip]
static ZIGZAG8: [u8; 64] = [
    0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5, 12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
    35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51, 58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63,
];

/// Coefficient scale by qp % 6 and position.
static SCALE4: [[u8; 16]; 6] = scales4();
static SCALE8: [[u8; 64]; 6] = scales8();
const fn scales4() -> [[u8; 16]; 6] {
    // For positions with both coordinates even, both odd, and one of each.
    let v = [[10, 16, 13], [11, 18, 14], [13, 20, 16], [14, 23, 18], [16, 25, 20], [18, 29, 23]];
    let mut t = [[0; 16]; 6];
    let mut i = 0;
    while i < 96 {
        let (x, y) = (i & 1, i >> 2 & 1);
        t[i / 16][i % 16] = v[i / 16][if x != y { 2 } else { x }];
        i += 1;
    }
    t
}
const fn scales8() -> [[u8; 64]; 6] {
    let v = [
        [20, 18, 32, 19, 25, 24],
        [22, 19, 35, 21, 28, 26],
        [26, 23, 42, 24, 33, 31],
        [28, 25, 45, 26, 35, 33],
        [32, 28, 51, 30, 40, 38],
        [36, 32, 58, 34, 46, 43],
    ];
    let mut t = [[0; 64]; 6];
    let mut i = 0;
    while i < 384 {
        let (x, y) = (i & 3, i >> 3 & 3);
        let class = match (x & 1, y & 1) {
            (1, 1) => 1,
            (0, 0) if x != y => 4,
            (0, 0) => x, // 0 or 2
            (1, _) if y == 0 => 3,
            (0, _) if x == 0 => 3,
            _ => 5,
        };
        t[i / 64][i % 64] = v[i / 64][class];
        i += 1;
    }
    t
}
static CHROMA_QP: [u8; 22] = [29, 30, 31, 32, 32, 33, 34, 34, 35, 35, 36, 36, 37, 37, 37, 38, 38, 38, 39, 39, 39, 39];
#[rustfmt::skip]
static CBP_INTRA: [u8; 48] = [
    47, 31, 15, 0, 23, 27, 29, 30, 7, 11, 13, 14, 39, 43, 45, 46, 16, 3, 5, 10, 12, 19, 21, 26,
    28, 35, 37, 42, 44, 1, 2, 4, 8, 17, 18, 20, 24, 6, 9, 22, 25, 32, 33, 34, 36, 40, 38, 41,
];
#[rustfmt::skip]
static CBP_INTER: [u8; 48] = [
    0, 16, 1, 2, 4, 8, 32, 3, 5, 10, 12, 15, 47, 7, 11, 13, 14, 6, 9, 31, 35, 37, 42, 44,
    33, 34, 36, 40, 39, 43, 45, 46, 17, 18, 20, 24, 19, 21, 26, 28, 23, 27, 29, 30, 22, 25, 38, 41,
];

/// Scales with two bits less precision, as the 8x8 blocks and the DC of 16x16 blocks need.
#[inline(always)]
fn scaled(v: i32, qp: i32) -> i32 {
    match qp / 6 {
        0 => (v + 2) >> 2,
        1 => (v + 1) >> 1,
        q => v << (q - 2),
    }
}
fn chroma_qp(qp: i32, offset: i32) -> i32 {
    let q = (qp + offset).clamp(0, 51);
    if q < 30 { q } else { CHROMA_QP[q as usize - 30] as i32 }
}

pub struct Maker<'a> {
    f: &'a mut Fast,
    from: [Plane<'a>; 3],
    to: &'a mut [u8],
    wide: usize,
    x: usize,
    y: usize,
    s: Slice,
    slice: u8,
    // Which neighbours are in this slice: left, above, above right, above left.
    a: bool,
    b: bool,
    c: bool,
    d: bool,
    // The current macroblock, by 4x4 block from the top left.
    count: [u8; 16],
    count_c: [[u8; 4]; 2],
    mode: [i8; 16],
    mv: [Mv; 16],
    filled: u16,
    intra: bool,
    eights: bool,
}

impl<'a> Maker<'a> {
    pub fn new(f: &'a mut Fast, from: [Plane<'a>; 3], to: &'a mut [u8], first: usize, s: Slice, slice: u8) -> Self {
        let wide = from[0].w / 16;
        Maker {
            f,
            from,
            to,
            wide,
            x: first % wide,
            y: first / wide,
            s,
            slice,
            a: false,
            b: false,
            c: false,
            d: false,
            count: [0; 16],
            count_c: [[0; 4]; 2],
            mode: [2; 16],
            mv: [[0; 2]; 16],
            filled: 0,
            intra: false,
            eights: false,
        }
    }
    fn begin(&mut self) {
        let (x, f) = (self.x, &*self.f);
        self.a = x > 0 && f.left.info.slice == self.slice;
        self.b = f.above[x].info.slice == self.slice;
        self.c = x + 1 < self.wide && f.above[x + 1].info.slice == self.slice;
        self.d = x > 0 && f.corner.info.slice == self.slice;
        self.filled = 0;
        self.intra = false;
        self.eights = false;
    }
    fn at(&self) -> usize {
        self.y * self.wide + self.x
    }
    /// Where this macroblock is in a plane of the new picture, and the plane's row length.
    #[inline(always)]
    fn place(&self, plane: usize) -> (usize, usize) {
        let luma = self.wide * self.from[0].h * 16;
        match plane {
            0 => ((self.y * self.wide * 16 + self.x) * 16, self.wide * 16),
            _ => (luma + luma / 4 * (plane - 1) + (self.y * self.wide * 8 + self.x) * 8, self.wide * 8),
        }
    }

    // ---- motion

    /// Vector of the 4x4 block at (x, y), which may be in a neighbour, and whether that one is intra.
    /// None if there is no such neighbour.
    #[inline(always)]
    fn neighbour(&self, x: i32, y: i32) -> Option<(bool, Mv)> {
        let (side, i, there) = match (x, y) {
            (-1, -1) => (&self.f.corner, 3, self.d),
            (-1, _) => (&self.f.left, y as usize, self.a),
            (4, -1) => (&self.f.above[(self.x + 1).min(MAX_WIDE - 1)], 0, self.c),
            (_, -1) => (&self.f.above[self.x], x as usize, self.b),
            _ => return Some((false, self.mv[(y * 4 + x) as usize])),
        };
        there.then(|| (side.info.intra, side.mv[i]))
    }
    /// Predicts the vector of a part of `w` 4x4 blocks at (x, y). `side`: 1 prefers the left, 2 the top,
    /// 3 the top right neighbour, as the halves of a macroblock do.
    fn predict(&self, x: i32, y: i32, w: i32, side: u8) -> Mv {
        let a = self.neighbour(x - 1, y);
        let b = self.neighbour(x, y - 1);
        let known = y == 0 || (x + w < 4 && ORDER[y as usize - 1][(x + w) as usize] < ORDER[y as usize][x as usize]);
        let c = if known { self.neighbour(x + w, y - 1) } else { None }.or_else(|| self.neighbour(x - 1, y - 1));
        let moves = |n: Option<(bool, Mv)>| matches!(n, Some((false, _)));
        let mv = |n: Option<(bool, Mv)>| n.map_or([0; 2], |n| n.1);
        let preferred = [None, a, b, c][side as usize];
        if moves(preferred) {
            return mv(preferred);
        }
        if b.is_none() && c.is_none() {
            return mv(a);
        }
        match (moves(a), moves(b), moves(c)) {
            (true, false, false) => mv(a),
            (false, true, false) => mv(b),
            (false, false, true) => mv(c),
            _ => core::array::from_fn(|i| {
                let (a, b, c) = (mv(a)[i], mv(b)[i], mv(c)[i]);
                a.min(b).max(a.max(b).min(c))
            }),
        }
    }
    fn read_mv(&mut self, b: &mut Bits, (x, y, w, h): Part, side: u8) {
        let p = self.predict(x as i32, y as i32, w as i32, side);
        let mv = [p[0].wrapping_add(b.se() as i16), p[1].wrapping_add(b.se() as i16)];
        for r in self.mv[y * 4..(y + h) * 4].chunks_exact_mut(4) {
            r[x..x + w].fill(mv);
        }
    }
    fn motion(&mut self, (x, y, w, h): Part) {
        let mv = self.mv[y * 4 + x];
        let px = ((self.x * 16 + x * 4) * 4) as i32 + mv[0] as i32;
        let py = ((self.y * 16 + y * 4) * 4) as i32 + mv[1] as i32;
        move_luma(self.from[0], px, py, w * 4, h * 4, &mut self.f.y, Y0 + y * 4 * S + x * 4);
        for i in 0..2 {
            move_chroma(self.from[1 + i], px, py, w * 2, h * 2, &mut self.f.c, C0[i] + y * 2 * S + x * 2);
        }
    }

    /// A macroblock the stream says nothing about: it moves with its neighbours.
    pub fn skipped(&mut self) {
        self.begin();
        let mv = match (self.neighbour(-1, 0), self.neighbour(0, -1)) {
            (Some(a), Some(b)) if a != (false, [0; 2]) && b != (false, [0; 2]) => self.predict(0, 0, 4, 0),
            _ => [0; 2],
        };
        self.mv = [mv; 16];
        self.mode = [2; 16];
        self.empty();
        if mv == [0; 2] {
            self.still();
        } else {
            self.motion((0, 0, 4, 4));
            self.finish();
        }
    }
    fn empty(&mut self) {
        self.count = [0; 16];
        self.count_c = [[0; 4]; 2];
    }

    /// The macroblock is the same as in the last picture.
    fn still(&mut self) {
        let at = self.at();
        if self.f.stale[at] != 0 {
            self.f.stale[at] = 0;
            for p in 0..3 {
                let (to, row) = self.place(p);
                let n = if p == 0 { 16 } else { 8 };
                let from = self.y * n * row + self.x * n;
                for y in 0..n {
                    self.to[to + y * row..][..n].copy_from_slice(&self.from[p].d[from + y * row..][..n]);
                }
            }
        }
        self.leave(true);
    }

    /// Writes the finished macroblock into the picture.
    fn finish(&mut self) {
        let at = self.at();
        self.f.stale[at] = 1;
        for p in 0..3 {
            let (to, row) = self.place(p);
            let (n, src, first) = if p == 0 { (16, &self.f.y[..], Y0) } else { (8, &self.f.c[..], C0[p - 1]) };
            for y in 0..n {
                self.to[to + y * row..][..n].copy_from_slice(&src[first + y * S..][..n]);
            }
        }
        self.leave(false);
    }

    /// Smooths the edges, leaves behind what the next macroblocks need, and moves on.
    fn leave(&mut self, still: bool) {
        self.smooth(still);
        let info = Info { slice: self.slice, intra: self.intra, still, qp: self.s.qp as u8, filled: 0 };
        let f = &mut *self.f;
        f.corner = f.above[self.x];
        let (l, t) = (&mut f.left, &mut f.above[self.x]);
        l.info = info;
        t.info = info;
        for i in 0..4 {
            let r = i * 4 + 3;
            l.info.filled |= ((self.filled >> r & 1) as u8) << i;
            (l.count[i], t.count[i]) = (self.count[r], self.count[12 + i]);
            (l.mode[i], t.mode[i]) = (self.mode[r], self.mode[12 + i]);
            (l.mv[i], t.mv[i]) = (self.mv[r], self.mv[12 + i]);
        }
        t.info.filled = (self.filled >> 12) as u8;
        for i in 0..2 {
            let c = &self.count_c[i];
            (l.count_c[i], t.count_c[i]) = ([c[1], c[3]], [c[2], c[3]]);
        }
        if !still {
            t.y.copy_from_slice(&f.y[Y0 + 15 * S..][..16]);
            for y in 0..16 {
                l.y[y] = f.y[Y0 + y * S + 15];
            }
            for i in 0..2 {
                t.c[i].copy_from_slice(&f.c[C0[i] + 7 * S..][..8]);
                for y in 0..8 {
                    l.c[i][y] = f.c[C0[i] + y * S + 7];
                }
            }
        }
        self.x += 1;
        if self.x == self.wide {
            self.x = 0;
            self.y += 1;
        }
    }

    fn smooth(&mut self, still: bool) {
        if self.s.smooth == 1 {
            return;
        }
        let at = self.at();
        let within = self.s.smooth == 2;
        for vertical in [true, false] {
            let there = if vertical { self.x > 0 && (!within || self.a) } else { self.y > 0 && (!within || self.b) };
            for edge in 0..4 {
                let mut bs = [0u8; 4];
                let mut qp = self.s.qp;
                if edge == 0 {
                    if !there {
                        continue;
                    }
                    let n = if vertical { &self.f.left } else { &self.f.above[self.x] };
                    if still && n.info.still {
                        continue;
                    }
                    qp = n.info.qp as i32;
                    if self.intra || n.info.intra {
                        bs = [4; 4];
                    } else {
                        for (i, s) in bs.iter_mut().enumerate() {
                            let me = if vertical { i * 4 } else { i };
                            *s = strength(self.filled >> me & 1 != 0 || n.info.filled >> i & 1 != 0, self.mv[me], n.mv[i]);
                        }
                    }
                } else if still {
                    break;
                } else if self.intra {
                    bs = [3; 4];
                } else {
                    let (along, across) = if vertical { (4, 1) } else { (1, 4) };
                    for (i, s) in bs.iter_mut().enumerate() {
                        let me = i * along + edge * across;
                        let filled = self.filled >> me & 1 != 0 || self.filled >> (me - across) & 1 != 0;
                        *s = strength(filled, self.mv[me], self.mv[me - across]);
                    }
                }
                if bs == [0; 4] {
                    continue;
                }
                let mut touched = false;
                for p in 0..3 {
                    // 8x8 blocks have no luma edge in their middle; chroma has only every other edge.
                    if edge & 1 != 0 && (p > 0 || self.eights) {
                        continue;
                    }
                    let q = |qp| if p == 0 { qp } else { chroma_qp(qp, self.s.chroma_qp[p - 1]) };
                    let e = Edge::new((q(self.s.qp) + q(qp) + 1) >> 1, self.s.alpha, self.s.beta);
                    if e.off() {
                        continue;
                    }
                    touched = true;
                    let (to, row) = self.place(p);
                    let n = if p == 0 { 4 } else { 2 };
                    let (across, along) = if vertical { (1, row) } else { (row, 1) };
                    smooth(self.to, to + edge * n * across, across, along, n, &bs, &e);
                }
                if touched && edge == 0 {
                    self.f.stale[at] = 1;
                    self.f.stale[if vertical { at - 1 } else { at - self.wide }] = 1;
                }
            }
        }
    }

    // ---- macroblocks with data

    pub fn coded(&mut self, b: &mut Bits) -> Option<()> {
        self.begin();
        let mut kind = b.ue();
        if self.s.p {
            if kind < 5 {
                return self.inter(b, kind);
            }
            kind -= 5;
        }
        self.intra = true;
        self.mv = [[0; 2]; 16];
        self.mode = [2; 16];
        match kind {
            0 => self.intra_small(b),
            1..=24 => self.intra_large(b, kind - 1),
            25 => self.raw(b),
            _ => None,
        }
    }

    fn inter(&mut self, b: &mut Bits, kind: u32) -> Option<()> {
        self.mode = [2; 16];
        let mut parts = [(0, 0, 4, 4); 16];
        let mut n = 0;
        let mut small = false; // parts smaller than 8x8 exclude the 8x8 transform
        if kind < 3 {
            let halves: &[(Part, u8)] = match kind {
                0 => &[((0, 0, 4, 4), 0)],
                1 => &[((0, 0, 4, 2), 2), ((0, 2, 4, 2), 1)],
                _ => &[((0, 0, 2, 4), 1), ((2, 0, 2, 4), 3)],
            };
            for &(part, side) in halves {
                self.read_mv(b, part, side);
                parts[n] = part;
                n += 1;
            }
        } else {
            let kinds: [u32; 4] = core::array::from_fn(|_| b.ue());
            for (i, kind) in kinds.into_iter().enumerate() {
                let (w, h) = *[(2, 2), (2, 1), (1, 2), (1, 1)].get(kind as usize)?;
                small |= kind != 0;
                for y in (0..2).step_by(h) {
                    for x in (0..2).step_by(w) {
                        parts[n] = (i % 2 * 2 + x, i / 2 * 2 + y, w, h);
                        self.read_mv(b, parts[n], 0);
                        n += 1;
                    }
                }
            }
        }
        let cbp = *CBP_INTER.get(b.ue() as usize)? as u32;
        if cbp == 0 && kind == 0 && self.mv[0] == [0; 2] {
            self.empty();
            self.still();
            return Some(());
        }
        self.eights = cbp & 15 != 0 && self.s.has8x8 && !small && b.flag();
        for &part in &parts[..n] {
            self.motion(part);
        }
        if cbp != 0 {
            self.read_qp(b)?;
        }
        self.luma(b, cbp)?;
        self.chroma(b, cbp >> 4)?;
        self.finish();
        Some(())
    }

    fn read_qp(&mut self, b: &mut Bits) -> Option<()> {
        let d = b.se();
        if !(-26..=25).contains(&d) {
            return None;
        }
        self.s.qp = (self.s.qp + d + 52) % 52;
        Some(())
    }

    /// Puts the neighbours' pixels around the empty macroblock.
    fn borders(&mut self) {
        let f = &mut *self.f;
        let (x, y) = (self.x, self.y);
        // Pixels left of or above the macroblock, from the last picture.
        let last = |p: usize, x: usize, y: usize, n: usize| &self.from[p].d[y * self.from[p].w + x..][..n];
        if self.b {
            let t = &f.above[x];
            if t.info.still {
                f.y[8..24].copy_from_slice(last(0, x * 16, y * 16 - 1, 16));
                f.c[8..16].copy_from_slice(last(1, x * 8, y * 8 - 1, 8));
                f.c[24..32].copy_from_slice(last(2, x * 8, y * 8 - 1, 8));
            } else {
                f.y[8..24].copy_from_slice(&t.y);
                f.c[8..16].copy_from_slice(&t.c[0]);
                f.c[24..32].copy_from_slice(&t.c[1]);
            }
        }
        if self.c {
            let t = &f.above[x + 1];
            f.y[24..32].copy_from_slice(if t.info.still { last(0, x * 16 + 16, y * 16 - 1, 8) } else { &t.y[..8] });
        }
        if self.d {
            let t = &f.corner;
            (f.y[7], f.c[7], f.c[23]) = if t.info.still {
                (last(0, x * 16 - 1, y * 16 - 1, 1)[0], last(1, x * 8 - 1, y * 8 - 1, 1)[0], last(2, x * 8 - 1, y * 8 - 1, 1)[0])
            } else {
                (t.y[15], t.c[0][7], t.c[1][7])
            };
        }
        if self.a {
            let l = &f.left;
            for i in 0..16 {
                f.y[Y0 + i * S - 1] = if l.info.still { last(0, x * 16 - 1, y * 16 + i, 1)[0] } else { l.y[i] };
            }
            for p in 0..2 {
                for i in 0..8 {
                    f.c[C0[p] + i * S - 1] = if l.info.still { last(1 + p, x * 8 - 1, y * 8 + i, 1)[0] } else { l.c[p][i] };
                }
            }
        }
    }

    /// A macroblock predicted in blocks of 4x4 or 8x8.
    fn intra_small(&mut self, b: &mut Bits) -> Option<()> {
        self.eights = self.s.has8x8 && b.flag();
        let n = if self.eights { 2 } else { 1 };
        for i in (0..16).step_by(n * n) {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let left = if x > 0 { self.mode[y * 4 + x - 1] } else if self.a { self.f.left.mode[y] } else { -1 };
            let top = if y > 0 { self.mode[y * 4 + x - 4] } else if self.b { self.f.above[self.x].mode[x] } else { -1 };
            let likely = if left < 0 || top < 0 { 2 } else { left.min(top) };
            let mode = if b.flag() {
                likely
            } else {
                let m = b.u(3) as i8;
                m + (m >= likely) as i8
            };
            for r in y..y + n {
                self.mode[r * 4 + x..r * 4 + x + n].fill(mode);
            }
        }
        let chroma_mode = b.ue();
        let cbp = *CBP_INTRA.get(b.ue() as usize)? as u32;
        if cbp != 0 {
            self.read_qp(b)?;
        }
        self.borders();
        self.luma(b, cbp)?;
        self.predict_chroma(chroma_mode)?;
        self.chroma(b, cbp >> 4)?;
        self.finish();
        Some(())
    }

    /// A macroblock predicted as a whole.
    fn intra_large(&mut self, b: &mut Bits, kind: u32) -> Option<()> {
        let chroma_mode = b.ue();
        self.read_qp(b)?;
        self.borders();
        intra_whole(&mut self.f.y, Y0, 16, (kind & 3) as u8, self.b, self.a, self.d).then_some(())?;
        self.count = [0; 16];
        // The sixteen DC coefficients come first, with a transform of their own.
        let mut dc = [0i32; 16];
        let nc = self.expect(0, 0);
        if cavlc::block(b, nc, 16, |i, v| dc[ZIGZAG4[i & 15] as usize] = v)? > 0 {
            for i in 0..4 {
                hadamard(&mut dc, i * 4, 1);
            }
            for i in 0..4 {
                hadamard(&mut dc, i, 4);
            }
            let k = SCALE4[self.s.qp as usize % 6][0] as i32;
            for v in &mut dc {
                *v = scaled(*v * k, self.s.qp);
            }
        }
        for i in 0..16 {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            if kind >= 12 {
                let nc = self.expect(x, y);
                self.count[y * 4 + x] = after_dc(b, nc, self.s.qp, &mut self.f.block4)?;
            }
            add(self.count[y * 4 + x], dc[y * 4 + x], &mut self.f.block4, &mut self.f.y, Y0 + y * 4 * S + x * 4);
        }
        self.predict_chroma(chroma_mode)?;
        self.chroma(b, kind / 4 % 3)?;
        self.finish();
        Some(())
    }

    /// A macroblock sent as plain pixels.
    fn raw(&mut self, b: &mut Bits) -> Option<()> {
        let mut d = [0; 384];
        b.bytes(&mut d);
        for y in 0..16 {
            self.f.y[Y0 + y * S..][..16].copy_from_slice(&d[y * 16..][..16]);
        }
        for p in 0..2 {
            for y in 0..8 {
                self.f.c[C0[p] + y * S..][..8].copy_from_slice(&d[256 + p * 64 + y * 8..][..8]);
            }
        }
        self.count = [16; 16];
        self.count_c = [[16; 4]; 2];
        // For smoothing these count as quality 0, but the running quality stays.
        let qp = core::mem::replace(&mut self.s.qp, 0);
        self.finish();
        self.s.qp = qp;
        Some(())
    }

    /// How many coefficients the neighbours suggest for a luma block.
    #[inline(always)]
    fn expect(&self, x: usize, y: usize) -> i32 {
        let a = if x > 0 { self.count[y * 4 + x - 1] as i32 } else if self.a { self.f.left.count[y] as i32 } else { -1 };
        let b = if y > 0 { self.count[y * 4 + x - 4] as i32 } else if self.b { self.f.above[self.x].count[x] as i32 } else { -1 };
        mean(a, b)
    }

    /// The luma blocks: coefficients, on top of a prediction that intra macroblocks make block by block.
    fn luma(&mut self, b: &mut Bits, cbp: u32) -> Option<()> {
        self.count = [0; 16];
        for i in 0..16 {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let (p, bit) = (Y0 + y * 4 * S + x * 4, y * 4 + x);
            if self.intra && (!self.eights || i & 3 == 0) {
                let (top, left) = (y > 0 || self.b, x > 0 || self.a);
                let corner = match (x, y) {
                    (0, 0) => self.d,
                    (0, _) => self.a,
                    (_, 0) => self.b,
                    _ => true,
                };
                let mode = self.mode[bit] as u8;
                let ok = if self.eights {
                    let after = [self.b, self.c, true, false][i / 4];
                    intra8(&mut self.f.y, p, mode, top, left, corner, after)
                } else {
                    let after = match (x, y) {
                        (3, 0) => self.c,
                        (_, 0) => self.b,
                        _ => 0b1010_1000_1010_0000 >> bit & 1 == 0,
                    };
                    intra4(&mut self.f.y, p, mode, top, left, corner, after)
                };
                if !ok {
                    return None;
                }
            }
            if cbp >> (i / 4) & 1 == 0 {
                continue;
            }
            let (nc, qp) = (self.expect(x, y), self.s.qp);
            if self.eights {
                // The four 4x4 blocks share out the coefficients of the 8x8 one.
                let (c, scale) = (&mut self.f.block8, &SCALE8[qp as usize % 6]);
                let n = cavlc::block(b, nc, 16, |k, v| {
                    let at = ZIGZAG8[(k * 4 + (i & 3)) & 63] as usize;
                    c[at] = scaled(v * scale[at] as i32, qp);
                })?;
                self.count[bit] = n as u8;
                if n > 0 {
                    self.filled |= 0x33 << ((y & 2) * 4 + (x & 2));
                }
                if i & 3 == 3 && self.filled >> bit & 1 != 0 {
                    add8(&mut self.f.block8, &mut self.f.y, p - 4 * S - 4);
                }
                continue;
            }
            let (c, scale) = (&mut self.f.block4, &SCALE4[qp as usize % 6]);
            let mut others = 0;
            let n = cavlc::block(b, nc, 16, |k, v| {
                let at = ZIGZAG4[k & 15] as usize;
                c[at] = (v * scale[at] as i32) << (qp / 6);
                others |= at;
            })?;
            self.count[bit] = n as u8;
            if n > 0 {
                self.filled |= 1 << bit;
                let dc = core::mem::take(&mut self.f.block4[0]);
                add(others as u8, dc, &mut self.f.block4, &mut self.f.y, p);
            }
        }
        Some(())
    }

    fn predict_chroma(&mut self, mode: u32) -> Option<()> {
        let kind = *[2, 1, 0, 3].get(mode as usize)?;
        let ok = C0.iter().all(|&p| intra_whole(&mut self.f.c, p, 8, kind, self.b, self.a, self.d));
        ok.then_some(())
    }

    /// `level`: 0 nothing, 1 only DC, 2 everything.
    fn chroma(&mut self, b: &mut Bits, level: u32) -> Option<()> {
        self.count_c = [[0; 4]; 2];
        if level == 0 {
            return Some(());
        }
        let qp: [i32; 2] = core::array::from_fn(|i| chroma_qp(self.s.qp, self.s.chroma_qp[i]));
        let mut dc = [[0i32; 4]; 2];
        for (dc, qp) in dc.iter_mut().zip(qp) {
            let mut v = [0i32; 4];
            if cavlc::block(b, -1, 4, |i, l| v[i & 3] = l)? > 0 {
                let k = (SCALE4[qp as usize % 6][0] as i32) << (qp / 6);
                let (s, d) = ((v[0] + v[1], v[0] - v[1]), (v[2] + v[3], v[2] - v[3]));
                *dc = [s.0 + d.0, s.1 + d.1, s.0 - d.0, s.1 - d.1].map(|v| (v * k) >> 1);
            }
        }
        for i in 0..2 {
            for k in 0..4 {
                let (x, y) = (k & 1, k >> 1);
                if level == 2 {
                    let a = if x > 0 { self.count_c[i][k - 1] as i32 } else if self.a { self.f.left.count_c[i][y] as i32 } else { -1 };
                    let t = if y > 0 { self.count_c[i][k - 2] as i32 } else if self.b { self.f.above[self.x].count_c[i][x] as i32 } else { -1 };
                    self.count_c[i][k] = after_dc(b, mean(a, t), qp[i], &mut self.f.block4)?;
                }
                add(self.count_c[i][k], dc[i][k], &mut self.f.block4, &mut self.f.c, C0[i] + y * 4 * S + x * 4);
            }
        }
        Some(())
    }
}

/// Column, row, width and height in 4x4 blocks.
type Part = (usize, usize, usize, usize);

/// Reads the fifteen coefficients of a block whose first one came before.
fn after_dc(b: &mut Bits, nc: i32, qp: i32, c: &mut [i32; 16]) -> Option<u8> {
    let scale = &SCALE4[qp as usize % 6];
    let n = cavlc::block(b, nc, 15, |i, v| {
        let at = ZIGZAG4[(i + 1) & 15] as usize;
        c[at] = (v * scale[at] as i32) << (qp / 6);
    })?;
    Some(n as u8)
}

/// Adds a 4x4 block to the pixels; `others` says whether it has more than its first coefficient.
fn add(others: u8, dc: i32, c: &mut [i32; 16], pixels: &mut [u8], p: usize) {
    if others != 0 {
        c[0] = dc;
        add4(c, pixels, p);
    } else {
        add_dc(dc, pixels, p);
    }
}

/// The mean of two neighbours' counts, of which either may be missing (-1).
#[inline(always)]
fn mean(a: i32, b: i32) -> i32 {
    if a >= 0 && b >= 0 { (a + b + 1) >> 1 } else { a.max(b).max(0) }
}

fn hadamard(d: &mut [i32; 16], at: usize, step: usize) {
    let v: [i32; 4] = core::array::from_fn(|i| d[at + i * step]);
    let (a, b, c, e) = (v[0] + v[1], v[0] - v[1], v[2] + v[3], v[2] - v[3]);
    for (i, v) in [a + c, a - c, b - e, b + e].into_iter().enumerate() {
        d[at + i * step] = v;
    }
}

#[inline(always)]
fn strength(filled: bool, a: Mv, b: Mv) -> u8 {
    if filled {
        2
    } else {
        (a[0].abs_diff(b[0]) >= 4 || a[1].abs_diff(b[1]) >= 4) as u8
    }
}
