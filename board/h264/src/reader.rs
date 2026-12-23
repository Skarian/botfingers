//! Reads the macroblocks of one slice and notes what the painter has to do.

use crate::bits::Bits;
use crate::line::*;
use crate::pixels::BLOCK;
use crate::{cavlc, words, MAX_WIDE};

mod dense;

#[derive(Clone, Copy)]
pub struct Slice {
    pub p: bool,
    pub qp: i32,
    pub smooth: u32, // disable_deblocking_filter_idc
    pub alpha: i32,
    pub beta: i32,
    pub has8x8: bool,
    pub chroma_qp: [i32; 2],
}

/// What a macroblock leaves for the ones to its right and below.
#[derive(Clone, Copy)]
struct Info {
    slice: u8,
    intra: bool,
    /// Exactly as in the last picture, before smoothing. Its edge pixels are read there when needed.
    still: bool,
    qp: u8,
    filled: u8, // which of the four 4x4 blocks at this edge have coefficients
    // Only for a dense stream, see reader/dense.rs.
    marks: u8,
    cbp: u8,
}

/// One side of a macroblock: what neighbours need of its bottom row or right column.
#[derive(Clone, Copy)]
#[repr(C, align(4))]
struct Side {
    mv: [Mv; 4],
    count: [u8; 4],
    mode: [i8; 4], // of the 4x4 blocks; 2 for every other kind of macroblock
    count_c: [[u8; 2]; 2],
    shift: [[u8; 2]; 4], // what was sent of the vectors: only for a dense stream
    info: Info,
}
const SIDE: Side = Side {
    mv: [[0; 2]; 4],
    count: [0; 4],
    mode: [2; 4],
    count_c: [[0; 2]; 2],
    shift: [[0; 2]; 4],
    info: Info { slice: 255, intra: false, still: false, qp: 0, filled: 0, marks: 0, cbp: 0 },
};

/// The macroblock above and to the left: only its last vector matters.
#[derive(Clone, Copy)]
struct Corner {
    info: Info,
    mv: Mv,
}

/// The reader's working memory.
pub struct Notes {
    above: [Side; MAX_WIDE],
    left: Side,
    corner: Corner,
}
impl Notes {
    pub const fn new() -> Self {
        Notes { above: [SIDE; MAX_WIDE], left: SIDE, corner: Corner { info: SIDE.info, mv: [0; 2] } }
    }
    pub fn new_picture(&mut self) {
        for a in &mut self.above {
            a.info.slice = 255;
        }
    }
}

/// Position of a 4x4 block in decoding order, and back.
pub const BLOCK_X: [usize; 16] = [0, 1, 0, 1, 2, 3, 2, 3, 0, 1, 0, 1, 2, 3, 2, 3];
pub const BLOCK_Y: [usize; 16] = [0, 0, 1, 1, 0, 0, 1, 1, 2, 2, 3, 3, 2, 2, 3, 3];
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
pub fn chroma_qp(qp: i32, offset: i32) -> i32 {
    let q = (qp + offset).clamp(0, 51);
    if q < 30 { q } else { CHROMA_QP[q as usize - 30] as i32 }
}


pub struct Reader<'a> {
    n: &'a mut Notes,
    stale: &'a Stale,
    from: &'a [u8],
    /// The picture in the making. It is the painter's up to the last job sent, and beyond that this reader's.
    to: *mut u8,
    out: Writer<'a>,
    job: *mut Job, // the current macroblock's
    len: usize,    // numbers in it so far
    wide: usize,
    x: usize,
    y: usize,
    at: usize,
    s: Slice,
    slice: u8,
    near: u8, // which neighbours are in this slice
    intra: bool,
    parts: bool, // more than one vector
    // Only for a dense stream.
    marks: u8,
    cbp: u8,      // which parts have coefficients
    new_qp: bool, // the last macroblock changed the quality
}
// SAFETY: `job` points into the line that `out` writes to, and `to` lives as long as `from`.
unsafe impl Send for Reader<'_> {}

impl<'a> Reader<'a> {
    /// SAFETY: `to` must be as large as `from`, both whole macroblocks, and stay as long.
    #[allow(clippy::too_many_arguments)]
    pub unsafe fn new(n: &'a mut Notes, stale: &'a Stale, from: &'a [u8], to: *mut u8, mut out: Writer<'a>, wide: usize, first: usize, s: Slice, slice: u8) -> Self {
        let job = out.room();
        Reader { n, stale, from, to, out, job, len: 0, wide, x: first % wide, y: first / wide, at: first, s, slice, near: 0, intra: false, parts: false, marks: 0, cbp: 0, new_qp: false }
    }
    #[inline(always)]
    fn h(&self) -> &Head {
        // SAFETY: it is this reader's until it is sent, and then `job` is a new one.
        unsafe { &(*self.job).h }
    }
    #[inline(always)]
    fn job(&mut self) -> &mut Job {
        // SAFETY: as above.
        unsafe { &mut *self.job }
    }

    /// Reads the slice up to its end or to the `total`th macroblock. Where it stopped, or None when the
    /// data is damaged.
    pub fn slice(&mut self, b: &mut Bits, total: usize) -> Option<usize> {
        while b.more() {
            if self.s.p {
                let skip = b.ue() as usize;
                if skip > total - self.at {
                    return None;
                }
                (0..skip).for_each(|_| self.skip());
                if !b.more() {
                    break;
                }
            }
            if self.at >= total {
                return None;
            }
            self.coded(b)?;
            if b.overrun() {
                return None;
            }
        }
        Some(self.at)
    }

    fn begin(&mut self) {
        let (x, n) = (self.x, &*self.n);
        let mut near = 0;
        let mut look = |bit: u8, there: bool, i: &Info| {
            if there && i.slice == self.slice {
                near |= if i.still { bit * 17 } else { bit };
            }
        };
        look(LEFT, x > 0, &n.left.info);
        look(ABOVE, true, &n.above[x].info);
        look(RIGHT, x + 1 < self.wide, &n.above[(x + 1).min(MAX_WIDE - 1)].info);
        look(CORNER, x > 0, &n.corner.info);
        self.near = near;
        self.intra = false;
        self.parts = false;
        self.marks = 0;
        self.cbp = 0;
        self.len = 0;
        let at = self.at as u16;
        let h = &mut self.job().h;
        (h.near, h.at, h.filled, h.eights, h.level, h.dc, h.parts) = (near, at, 0, false, 0, false, 0);
    }
    #[inline(always)]
    fn near(&self, bit: u8) -> bool {
        self.near & bit != 0
    }
    fn send(&mut self, kind: Kind, edges: &Edges) {
        let (len, qp) = (self.len, self.s.qp as u8);
        let h = &mut self.job().h;
        h.edges = *edges;
        (h.kind, h.len, h.qp) = (kind, len as u16, qp);
        self.out.send(len);
        self.job = self.out.room();
    }
    fn finish(&mut self, kind: Kind) {
        let edges = self.edges(false);
        self.leave(false);
        self.send(kind, &edges);
        self.advance();
    }
    fn advance(&mut self) {
        self.at += 1;
        self.x += 1;
        if self.x == self.wide {
            self.x = 0;
            self.y += 1;
        }
    }

    // ---- motion

    /// Vector of the 4x4 block at (x, y), which may be in a neighbour, and whether that one is intra.
    /// None if there is no such neighbour.
    #[inline(always)]
    fn neighbour(&self, x: i32, y: i32) -> Option<(bool, Mv)> {
        let (side, i, there) = match (x, y) {
            (-1, -1) => return self.near(CORNER).then_some((self.n.corner.info.intra, self.n.corner.mv)),
            (-1, _) => (&self.n.left, y as usize, self.near(LEFT)),
            (4, -1) => (&self.n.above[(self.x + 1).min(MAX_WIDE - 1)], 0, self.near(RIGHT)),
            (_, -1) => (&self.n.above[self.x], x as usize, self.near(ABOVE)),
            _ => return Some((false, self.h().mv.0[(y * 4 + x) as usize])),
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
    /// Its vector is what its neighbours suggest and `shift`.
    #[inline(always)]
    fn part(&mut self, (x, y, w, h): Part, side: u8, shift: [i32; 2]) {
        let p = self.predict(x as i32, y as i32, w as i32, side);
        let mv = [p[0].wrapping_add(shift[0] as i16), p[1].wrapping_add(shift[1] as i16)];
        for r in self.job().h.mv.0[y * 4..(y + h) * 4].chunks_exact_mut(4) {
            r[x..x + w].fill(mv);
        }
        self.note((x, y, w, h));
    }
    #[inline(always)]
    fn note(&mut self, (x, y, w, h): Part) {
        let head = &mut self.job().h;
        head.part.0[head.parts as usize & 15] = (x | y << 2 | (w - 1) << 4 | (h - 1) << 6) as u8;
        head.parts += 1;
    }

    /// A macroblock the stream says nothing about.
    #[inline(always)]
    fn skip(&mut self) {
        // Between neighbours that stand still it stands still too. Nothing is left to do for it
        // when the picture already has it.
        let (l, t) = (&mut self.n.left.info, &mut self.n.above[self.x].info);
        let rests = |i: &Info| i.still && i.slice == self.slice;
        if self.x > 0 && rests(l) && rests(t) && !self.stale.get(self.at) {
            self.n.corner = Corner { info: *t, mv: [0; 2] };
            for i in [l, t] {
                (i.qp, i.marks, i.cbp) = (self.s.qp as u8, dense::SKIPPED, 0);
            }
            self.advance();
        } else {
            self.skipped();
        }
    }
    /// It moves with its neighbours.
    fn skipped(&mut self) {
        self.begin();
        self.marks = dense::SKIPPED;
        let mv = match (self.neighbour(-1, 0), self.neighbour(0, -1)) {
            (Some(a), Some(b)) if a != (false, [0; 2]) && b != (false, [0; 2]) => self.predict(0, 0, 4, 0),
            _ => [0; 2],
        };
        let h = &mut self.job().h;
        h.mv.0 = [mv; 16];
        h.modes.0 = [2; 16];
        h.count.0 = [0; 16];
        h.count_c.0 = [[0; 4]; 2];
        if mv == [0; 2] {
            self.still();
        } else {
            self.note((0, 0, 4, 4));
            self.finish(Kind::Moved);
        }
    }
    /// The macroblock is the same as in the last picture.
    fn still(&mut self) {
        let edges = self.edges(true);
        self.leave(true);
        if self.stale.get(self.at) {
            self.stale.set(self.at, false);
            let at = self.at * BLOCK;
            let from = &self.from[at..at + BLOCK];
            // SAFETY: the painter does not touch this macroblock before a job for it or a later one.
            let to = unsafe { core::slice::from_raw_parts_mut(self.to.add(at), BLOCK) };
            for i in (0..BLOCK).step_by(16) {
                unsafe { words::copy::<4>(to, i, from, i) };
            }
        }
        if edges.any() {
            self.send(Kind::Still, &edges);
        }
        self.advance();
    }

    /// Leaves behind what the next macroblocks need.
    fn leave(&mut self, still: bool) {
        let info = Info { slice: self.slice, intra: self.intra, still, qp: self.s.qp as u8, filled: 0, marks: self.marks, cbp: self.cbp };
        // SAFETY: as in `h`.
        let h = unsafe { &(*self.job).h };
        let (l, t) = (&mut self.n.left, &mut self.n.above[self.x]);
        self.n.corner = Corner { info: t.info, mv: t.mv[3] };
        l.info = info;
        t.info = info;
        if still {
            for s in [l, t] {
                (s.count, s.mode, s.mv, s.count_c) = (SIDE.count, SIDE.mode, SIDE.mv, SIDE.count_c);
            }
            return;
        }
        for i in 0..4 {
            let r = i * 4 + 3;
            l.info.filled |= ((h.filled >> r & 1) as u8) << i;
            (l.count[i], t.count[i]) = (h.count.0[r], h.count.0[12 + i]);
            (l.mode[i], t.mode[i]) = (h.modes.0[r], h.modes.0[12 + i]);
            (l.mv[i], t.mv[i]) = (h.mv.0[r], h.mv.0[12 + i]);
        }
        t.info.filled = (h.filled >> 12) as u8;
        for i in 0..2 {
            let c = &h.count_c.0[i];
            (l.count_c[i], t.count_c[i]) = ([c[1], c[3]], [c[2], c[3]]);
        }
        if self.marks & dense::EIGHTS != 0 {
            let has = |i: usize| self.cbp >> i & 1;
            (l.count, t.count) = ([has(1), has(1), has(3), has(3)], [has(2), has(2), has(3), has(3)]);
        }
    }

    /// Finds which edges to smooth, and how strongly.
    fn edges(&self, still: bool) -> Edges {
        let mut e = Edges::NONE;
        if self.s.smooth == 1 {
            return e;
        }
        let all = self.s.smooth == 0; // otherwise only inside the slice
        let (filled, mv) = (self.h().filled, &self.h().mv.0);
        for (dir, (there, n)) in [
            (self.x > 0 && (all || self.near(LEFT)), &self.n.left),
            (self.y > 0 && (all || self.near(ABOVE)), &self.n.above[self.x]),
        ]
        .into_iter()
        .enumerate()
        {
            let (along, across) = if dir == 0 { (4, 1) } else { (1, 4) };
            let bs = &mut e.strength[dir];
            e.qp[dir] = n.info.qp as i32;
            if there && !(still && n.info.still) {
                if self.intra || n.info.intra {
                    bs[0] = [4; 4];
                } else {
                    for (i, s) in bs[0].iter_mut().enumerate() {
                        let me = i * along;
                        *s = strength(filled >> me & 1 != 0 || n.info.filled >> i & 1 != 0, mv[me], n.mv[i]);
                    }
                }
            }
            if self.intra {
                bs[1..].fill([3; 4]);
            } else if filled != 0 || self.parts {
                for edge in 1..4 {
                    for (i, s) in bs[edge].iter_mut().enumerate() {
                        let me = i * along + edge * across;
                        let filled = filled >> me & 1 != 0 || filled >> (me - across) & 1 != 0;
                        *s = strength(filled, mv[me], mv[me - across]);
                    }
                }
            }
        }
        e
    }

    // ---- macroblocks with data

    fn coded(&mut self, b: &mut Bits) -> Option<()> {
        self.begin();
        let mut kind = b.ue();
        if self.s.p {
            if kind < 5 {
                return self.inter(b, kind);
            }
            kind -= 5;
        }
        self.start_intra();
        match kind {
            0 => self.intra_small(b),
            1..=24 => self.intra_large(b, kind - 1),
            25 => self.raw(b),
            _ => None,
        }
    }

    fn start_intra(&mut self) {
        self.intra = true;
        let h = &mut self.job().h;
        h.mv.0 = [[0; 2]; 16];
        h.modes.0 = [2; 16];
    }

    fn inter(&mut self, b: &mut Bits, kind: u32) -> Option<()> {
        let kinds = if kind < 3 { [0; 4] } else { core::array::from_fn(|_| b.ue()) };
        let small = self.vectors(kind, kinds, |_, _| Some([b.se(), b.se()]))?;
        let cbp = *CBP_INTER.get(b.ue() as usize)?;
        if cbp == 0 && kind == 0 && self.h().mv.0[0] == [0; 2] {
            self.still();
            return Some(());
        }
        self.job().h.eights = cbp & 15 != 0 && self.s.has8x8 && !small && b.flag();
        self.rest(b, cbp, Kind::Moved)
    }

    /// Reads the vectors of a macroblock, and says whether one is for a part smaller than 8x8: those exclude the 8x8
    /// transform. `kinds` are those of its quarters.
    #[inline(always)]
    fn vectors(&mut self, kind: u32, kinds: [u32; 4], mut shift: impl FnMut(&mut Self, Part) -> Option<[i32; 2]>) -> Option<bool> {
        self.job().h.modes.0 = [2; 16];
        self.parts = kind != 0;
        if kind < 3 {
            let halves: &[(Part, u8)] = match kind {
                0 => &[((0, 0, 4, 4), 0)],
                1 => &[((0, 0, 4, 2), 2), ((0, 2, 4, 2), 1)],
                _ => &[((0, 0, 2, 4), 1), ((2, 0, 2, 4), 3)],
            };
            for &(part, side) in halves {
                let s = shift(self, part)?;
                self.part(part, side, s);
            }
            return Some(false);
        }
        for (i, kind) in kinds.into_iter().enumerate() {
            let (w, h) = *[(2, 2), (2, 1), (1, 2), (1, 1)].get(kind as usize)?;
            for y in (0..2).step_by(h) {
                for x in (0..2).step_by(w) {
                    let part = (i % 2 * 2 + x, i / 2 * 2 + y, w, h);
                    let s = shift(self, part)?;
                    self.part(part, 0, s);
                }
            }
        }
        Some(kinds != [0; 4])
    }

    /// The quality, all coefficients, and what remains to be done.
    fn rest(&mut self, b: &mut Bits, cbp: u8, kind: Kind) -> Option<()> {
        if cbp != 0 {
            self.read_qp(b)?;
        }
        self.luma(b, cbp)?;
        self.chroma(b, cbp >> 4)?;
        self.finish(kind);
        Some(())
    }
    fn read_qp(&mut self, b: &mut Bits) -> Option<()> {
        self.change_qp(b.se())
    }
    fn change_qp(&mut self, d: i32) -> Option<()> {
        if !(-26..=25).contains(&d) {
            return None;
        }
        self.s.qp = (self.s.qp + d + 52) % 52;
        Some(())
    }

    /// A macroblock predicted in blocks of 4x4 or 8x8.
    fn intra_small(&mut self, b: &mut Bits) -> Option<()> {
        let eights = self.s.has8x8 && b.flag();
        self.modes(eights, || if b.flag() { None } else { Some(b.u(3) as i8) });
        self.mode_c(b)?;
        let cbp = *CBP_INTRA.get(b.ue() as usize)?;
        self.rest(b, cbp, Kind::Small)
    }
    /// How each block is predicted. `other` reads the way if it is not the likely one.
    #[inline(always)]
    fn modes(&mut self, eights: bool, mut other: impl FnMut() -> Option<i8>) {
        self.job().h.eights = eights;
        let n = if eights { 2 } else { 1 };
        for i in (0..16).step_by(n * n) {
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let modes = &self.h().modes.0;
            let left = if x > 0 { modes[y * 4 + x - 1] } else if self.near(LEFT) { self.n.left.mode[y] } else { -1 };
            let top = if y > 0 { modes[y * 4 + x - 4] } else if self.near(ABOVE) { self.n.above[self.x].mode[x] } else { -1 };
            let likely = if left < 0 || top < 0 { 2 } else { left.min(top) };
            let mode = other().map_or(likely, |m| m + (m >= likely) as i8);
            for r in y..y + n {
                self.job().h.modes.0[r * 4 + x..r * 4 + x + n].fill(mode);
            }
        }
    }
    fn mode_c(&mut self, b: &mut Bits) -> Option<()> {
        self.job().h.mode_c = *[2, 1, 0, 3].get(b.ue() as usize)?;
        Some(())
    }

    /// A macroblock predicted as a whole.
    fn intra_large(&mut self, b: &mut Bits, kind: u32) -> Option<()> {
        self.mode_c(b)?;
        self.read_qp(b)?;
        let h = &mut self.job().h;
        h.mode = (kind & 3) as u8;
        h.count.0 = [0; 16];
        // The sixteen DC coefficients come first, with a transform of their own.
        let mut dc = [0i32; 16];
        let nc = self.expect(0, 0);
        if cavlc::block(b, nc, 16, |i, v| dc[ZIGZAG4[i & 15] as usize] = v)? > 0 {
            self.large_dc(dc);
        }
        if kind >= 12 {
            for i in 0..16 {
                let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
                let nc = self.expect(x, y);
                self.job().h.count.0[y * 4 + x] = self.after_dc(b, nc, self.s.qp)?;
            }
        }
        self.chroma(b, (kind / 4 % 3) as u8)?;
        self.finish(Kind::Large);
        Some(())
    }

    fn large_dc(&mut self, mut dc: [i32; 16]) {
        for i in 0..4 {
            hadamard(&mut dc, i * 4, 1);
        }
        for i in 0..4 {
            hadamard(&mut dc, i, 4);
        }
        let k = SCALE4[self.s.qp as usize % 6][0] as i32;
        self.job().h.dc = true;
        for v in dc {
            self.number(scaled(v * k, self.s.qp));
        }
    }
    fn chroma_dc(&mut self, v: [i32; 4], qp: i32) {
        let k = (SCALE4[qp as usize % 6][0] as i32) << (qp / 6);
        let (s, d) = ((v[0] + v[1], v[0] - v[1]), (v[2] + v[3], v[2] - v[3]));
        for v in [s.0 + d.0, s.1 + d.1, s.0 - d.0, s.1 - d.1] {
            self.number((v * k) >> 1);
        }
    }

    /// A macroblock sent as plain pixels.
    fn raw(&mut self, b: &mut Bits) -> Option<()> {
        let mut all = [0; 384];
        b.to_byte();
        b.bytes(&mut all);
        self.pixels(&all)
    }
    fn pixels(&mut self, all: &[u8; 384]) -> Option<()> {
        for w in all.chunks_exact(4) {
            self.number(i32::from_ne_bytes([w[0], w[1], w[2], w[3]]));
        }
        let h = &mut self.job().h;
        h.count.0 = [16; 16];
        h.count_c.0 = [[16; 4]; 2];
        // For smoothing these count as quality 0, but the running quality stays.
        let qp = core::mem::replace(&mut self.s.qp, 0);
        self.finish(Kind::Raw);
        self.s.qp = qp;
        Some(())
    }
    fn number(&mut self, v: i32) {
        let len = self.len;
        self.job().d[len] = v as u32;
        self.len += 1;
    }

    /// How many coefficients the neighbours suggest for a luma block.
    #[inline(always)]
    fn expect(&self, x: usize, y: usize) -> i32 {
        let count = &self.h().count.0;
        let a = if x > 0 { count[y * 4 + x - 1] as i32 } else if self.near(LEFT) { self.n.left.count[y] as i32 } else { -1 };
        let b = if y > 0 { count[y * 4 + x - 4] as i32 } else if self.near(ABOVE) { self.n.above[self.x].count[x] as i32 } else { -1 };
        mean(a, b)
    }

    fn luma(&mut self, b: &mut Bits, cbp: u8) -> Option<()> {
        self.job().h.count.0 = [0; 16];
        let (qp, eights) = (self.s.qp, self.h().eights);
        let (scale4, scale8) = (&SCALE4[qp as usize % 6], &SCALE8[qp as usize % 6]);
        for i in 0..16 {
            if cbp >> (i / 4) & 1 == 0 {
                continue;
            }
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let (nc, bit) = (self.expect(x, y), y * 4 + x);
            let n = if eights {
                // The four 4x4 blocks share out the coefficients of the 8x8 one.
                self.block(b, nc, 16, |k, v| {
                    let at = ZIGZAG8[(k * 4 + (i & 3)) & 63] as usize;
                    (at, scaled(v * scale8[at] as i32, qp))
                })?
            } else {
                self.block(b, nc, 16, |k, v| {
                    let at = ZIGZAG4[k & 15] as usize;
                    (at, (v * scale4[at] as i32) << (qp / 6))
                })?
            };
            let h = &mut self.job().h;
            h.count.0[bit] = n;
            if n > 0 {
                h.filled |= if eights { 0x33 << ((y & 2) * 4 + (x & 2)) } else { 1 << bit };
            }
        }
        Some(())
    }
    /// Reads the coefficients of a block into the job; `put` gives the place and the scaled value of each.
    #[inline(always)]
    fn block(&mut self, b: &mut Bits, nc: i32, max: usize, put: impl Fn(usize, i32) -> (usize, i32)) -> Option<u8> {
        let mut len = self.len;
        let d = &mut self.job().d;
        let n = cavlc::block(b, nc, max, |k, v| {
            let (at, v) = put(k, v);
            if let Some(d) = d.get_mut(len) {
                *d = (v << 8) as u32 | at as u32;
            }
            len += 1;
        })?;
        self.len = len;
        Some(n as u8)
    }
    /// Reads the fifteen coefficients of a block whose first one came before.
    fn after_dc(&mut self, b: &mut Bits, nc: i32, qp: i32) -> Option<u8> {
        let scale = &SCALE4[qp as usize % 6];
        self.block(b, nc, 15, |i, v| {
            let at = ZIGZAG4[(i + 1) & 15] as usize;
            (at, (v * scale[at] as i32) << (qp / 6))
        })
    }

    /// `level`: 0 nothing, 1 only DC, 2 everything.
    fn chroma(&mut self, b: &mut Bits, level: u8) -> Option<()> {
        let h = &mut self.job().h;
        h.level = level;
        h.count_c.0 = [[0; 4]; 2];
        if level == 0 {
            return Some(());
        }
        let qp: [i32; 2] = core::array::from_fn(|i| chroma_qp(self.s.qp, self.s.chroma_qp[i]));
        for qp in qp {
            let mut v = [0i32; 4];
            cavlc::block(b, -1, 4, |i, l| v[i & 3] = l)?;
            self.chroma_dc(v, qp);
        }
        if level == 1 {
            return Some(());
        }
        for i in 0..2 {
            for k in 0..4 {
                let (x, y) = (k & 1, k >> 1);
                let count = &self.h().count_c.0[i];
                let a = if x > 0 { count[k - 1] as i32 } else if self.near(LEFT) { self.n.left.count_c[i][y] as i32 } else { -1 };
                let t = if y > 0 { count[k - 2] as i32 } else if self.near(ABOVE) { self.n.above[self.x].count_c[i][x] as i32 } else { -1 };
                self.job().h.count_c.0[i][k] = self.after_dc(b, mean(a, t), qp[i])?;
            }
        }
        Some(())
    }
}

/// Column, row, width and height in 4x4 blocks.
type Part = (usize, usize, usize, usize);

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
