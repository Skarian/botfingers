//! The same as the parent, for a dense stream (CABAC, see ../dense.rs). What a number's context is depends on the neighbours.

use super::*;
use crate::dense::{Dense, LAST8, THERE8};

// What a macroblock leaves for its neighbours, besides the rest.
pub const SKIPPED: u8 = 1;
const SMALL: u8 = 2; // predicted in blocks of 4x4 or 8x8
const MODE_C: u8 = 4; // its colour is not predicted the usual way
const DC: u8 = 8; // it has first coefficients of its own; the next two bits: for the colours
pub const EIGHTS: u8 = 64;

/// Kinds of blocks: where their contexts begin, for "has it any coefficients", "is this one there", "is it the last" and
/// for the sizes. The last number: how many more contexts there are for sizes above 1 as these get more.
struct Block {
    any: usize,
    there: usize,
    last: usize,
    size: usize,
    grow: u32,
}
const fn block(any: usize, at: usize, size: usize, grow: u32) -> Block {
    Block { any: 85 + any, there: 105 + at, last: 166 + at, size: 227 + size, grow }
}
static LARGE_DC: Block = block(0, 0, 0, 4);
static LARGE_REST: Block = block(4, 15, 10, 4);
static FOUR: Block = block(8, 29, 20, 4);
static COLOUR_DC: Block = block(12, 44, 30, 3);
static COLOUR_REST: Block = block(16, 47, 39, 4);
static EIGHT: Block = Block { any: 0, there: 402, last: 417, size: 426, grow: 4 };

/// Reads the coefficients of a block that has some into `c.found`. How many there are.
#[inline(never)]
fn read(c: &mut Dense, kind: &Block, max: usize) -> Option<usize> {
    let (mut n, mut i) = (0, 0);
    loop {
        if i == max - 1 {
            c.found[n & 63].0 = i as u8;
            n += 1;
            break;
        }
        let (there, last) = if max == 64 { (THERE8[i] as usize, LAST8[i] as usize) } else { (i, i) };
        if c.ask_here(kind.there + there) {
            c.found[n & 63].0 = i as u8;
            n += 1;
            if c.ask_here(kind.last + last) {
                break;
            }
        }
        i += 1;
    }
    let (mut ones, mut more) = (1, 0);
    for i in (0..n.min(64)).rev() {
        let mut size = 1;
        if c.ask_here(kind.size + if more > 0 { 0 } else { ones }) {
            size = 2;
            let context = kind.size + 5 + more.min(kind.grow) as usize;
            while size < 15 && c.ask_here(context) {
                size += 1;
            }
            if size == 15 {
                size += c.number(0)?;
            }
            more += 1;
        } else if ones < 4 {
            ones += 1;
        }
        c.found[i].1 = if c.bit() { -(size as i32) } else { size as i32 };
    }
    Some(n)
}

impl Reader<'_> {
    pub fn dense_slice(&mut self, c: &mut Dense, total: usize) -> Option<usize> {
        loop {
            if self.at >= total {
                return None;
            }
            if self.s.p && c.ask(11 + self.not(LEFT, SKIPPED) + self.not(ABOVE, SKIPPED)) {
                self.new_qp = false;
                self.skip();
            } else {
                self.dense_coded(c)?;
            }
            if c.overrun() {
                return None;
            }
            if c.ends() {
                return Some(self.at);
            }
        }
    }

    /// The neighbour on the left or above, if it is in this slice.
    #[inline(always)]
    fn beside(&self, which: u8) -> Option<&Side> {
        let (there, s) = if which == LEFT { (self.x > 0, &self.n.left) } else { (true, &self.n.above[self.x]) };
        (there && s.info.slice == self.slice).then_some(s)
    }
    /// 1 if there is such a neighbour and it does not have the mark; `has`: if it has.
    #[inline(always)]
    fn not(&self, which: u8, mark: u8) -> usize {
        self.beside(which).is_some_and(|s| s.info.marks & mark == 0) as usize
    }
    #[inline(always)]
    fn has(&self, which: u8, mark: u8) -> usize {
        self.beside(which).is_some_and(|s| s.info.marks & mark != 0) as usize
    }

    fn dense_coded(&mut self, c: &mut Dense) -> Option<()> {
        self.begin();
        // Where the contexts begin for how a macroblock is predicted from its neighbours.
        let mut at = 17;
        let i = !self.s.p as usize;
        if self.s.p {
            if !c.ask(14) {
                let kind = if c.ask(15) { 2 - c.count(17) } else { 3 * c.count(16) };
                return self.dense_inter(c, kind);
            }
            self.start_intra();
            if !c.ask(at) {
                return self.dense_small(c);
            }
        } else {
            at = 3;
            self.start_intra();
            if !c.ask(at + self.not(LEFT, SMALL) + self.not(ABOVE, SMALL)) {
                return self.dense_small(c);
            }
            at += 2;
        }
        if c.ends() {
            let mut all = [0; 384];
            c.plain(&mut all);
            self.marks = DC * 7;
            self.cbp = 0x2f;
            self.new_qp = false;
            return self.pixels(&all);
        }
        let rest = c.ask(at + 1);
        let level = if c.ask(at + 2) { 1 + c.count(at + 2 + i) } else { 0 };
        let mode = 2 * c.count(at + 3 + i) + c.count(at + 3 + 2 * i);
        self.dense_large(c, mode as u8, rest, level as u8)
    }

    fn dense_inter(&mut self, c: &mut Dense, kind: u32) -> Option<()> {
        let mut kinds = [0; 4];
        if kind == 3 {
            kinds = core::array::from_fn(|_| if c.ask(21) { 0 } else if !c.ask(22) { 1 } else { 3 - c.count(23) });
        }
        let mut shifts = Words([[0u8; 2]; 16]);
        let small = self.vectors(kind, kinds, |me, (x, y, w, h)| {
            let beside = |which| me.beside(which).filter(|s| !s.info.intra && s.info.marks & SKIPPED == 0);
            let a = if x > 0 { shifts.0[y * 4 + x - 1] } else { beside(LEFT).map_or([0; 2], |s| s.shift[y]) };
            let b = if y > 0 { shifts.0[y * 4 + x - 4] } else { beside(ABOVE).map_or([0; 2], |s| s.shift[x]) };
            let v = [shift(c, 40, a[0] as u32 + b[0] as u32)?, shift(c, 47, a[1] as u32 + b[1] as u32)?];
            for r in shifts.0[y * 4..(y + h) * 4].chunks_exact_mut(4) {
                r[x..x + w].fill(v.map(|v| v.unsigned_abs().min(100) as u8));
            }
            Some(v)
        })?;
        for i in 0..4 {
            (self.n.left.shift[i], self.n.above[self.x].shift[i]) = (shifts.0[i * 4 + 3], shifts.0[12 + i]);
        }
        let cbp = self.dense_cbp(c);
        if cbp == 0 && kind == 0 && self.h().mv.0[0] == [0; 2] {
            self.new_qp = false;
            self.still();
            return Some(());
        }
        self.job().h.eights = cbp & 15 != 0 && self.s.has8x8 && !small && self.dense_eights(c);
        self.dense_rest(c, Kind::Moved)
    }

    fn dense_eights(&mut self, c: &mut Dense) -> bool {
        let yes = c.ask(399 + self.has(LEFT, EIGHTS) + self.has(ABOVE, EIGHTS));
        self.marks |= if yes { EIGHTS } else { 0 };
        yes
    }

    fn dense_small(&mut self, c: &mut Dense) -> Option<()> {
        self.marks = SMALL;
        let eights = self.s.has8x8 && self.dense_eights(c);
        self.modes(eights, || if c.ask(68) { None } else { Some((c.count(69) | c.count(69) << 1 | c.count(69) << 2) as i8) });
        self.dense_mode_c(c);
        self.dense_cbp(c);
        self.dense_rest(c, Kind::Small)
    }
    fn dense_mode_c(&mut self, c: &mut Dense) {
        let mut mode = 0;
        if c.ask(64 + self.has(LEFT, MODE_C) + self.has(ABOVE, MODE_C)) {
            self.marks |= MODE_C;
            mode = if !c.ask(67) { 1 } else { 2 + c.count(67) as usize };
        }
        self.job().h.mode_c = [2, 1, 0, 3][mode];
    }

    /// Which quarters have coefficients, and in the upper bits which ones the colours have.
    fn dense_cbp(&mut self, c: &mut Dense) -> u8 {
        let (a, b) = (self.beside(LEFT).map_or(15, |s| s.info.cbp), self.beside(ABOVE).map_or(15, |s| s.info.cbp));
        let mut cbp = 0;
        for i in 0..4 {
            let a = if i & 1 != 0 { cbp >> (i - 1) } else { a >> (i + 1) };
            let b = if i & 2 != 0 { cbp >> (i - 2) } else { b >> (i + 2) };
            cbp |= (c.ask(73 + (!a & 1) as usize + 2 * (!b & 1) as usize) as u8) << i;
        }
        let (a, b) = (a >> 4, b >> 4);
        if c.ask(77 + (a != 0) as usize + 2 * (b != 0) as usize) {
            cbp |= if c.ask(81 + (a == 2) as usize + 2 * (b == 2) as usize) { 32 } else { 16 };
        }
        self.cbp = cbp;
        cbp
    }
    fn dense_qp(&mut self, c: &mut Dense) -> Option<()> {
        let (mut context, mut n) = (60 + self.new_qp as usize, 0);
        while c.ask(context) {
            context = 62 + (n > 0) as usize;
            n += 1;
            if n > 52 {
                return None;
            }
        }
        self.new_qp = n > 0;
        self.change_qp(if n & 1 != 0 { (n + 1) >> 1 } else { -(n >> 1) })
    }

    fn dense_rest(&mut self, c: &mut Dense, kind: Kind) -> Option<()> {
        if self.cbp != 0 {
            self.dense_qp(c)?;
        } else {
            self.new_qp = false;
        }
        self.job().h.count.0 = [0; 16];
        let qp = self.s.qp;
        let (scale4, scale8) = (&SCALE4[qp as usize % 6], &SCALE8[qp as usize % 6]);
        let eights = self.h().eights;
        for i in (0..16).step_by(if eights { 4 } else { 1 }) {
            if self.cbp >> (i / 4) & 1 == 0 {
                continue;
            }
            let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
            let bit = y * 4 + x;
            let (n, mask) = if eights {
                let n = self.dense_block(c, &EIGHT, 64, |k, v| {
                    let at = ZIGZAG8[k & 63] as usize;
                    (at, scaled(v.wrapping_mul(scale8[at] as i32), qp))
                })?;
                (n, 0x33 << bit)
            } else if c.ask(FOUR.any + self.filled(x, y)) {
                let n = self.dense_block(c, &FOUR, 16, |k, v| {
                    let at = ZIGZAG4[k & 15] as usize;
                    (at, v.wrapping_mul(scale4[at] as i32) << (qp / 6))
                })?;
                (n, 1 << bit)
            } else {
                continue;
            };
            let h = &mut self.job().h;
            h.count.0[bit] = n;
            h.filled |= mask;
        }
        self.dense_chroma(c)?;
        self.finish(kind);
        Some(())
    }

    fn dense_large(&mut self, c: &mut Dense, mode: u8, rest: bool, level: u8) -> Option<()> {
        self.dense_mode_c(c);
        self.dense_qp(c)?;
        self.cbp = level << 4 | if rest { 15 } else { 0 };
        let h = &mut self.job().h;
        h.mode = mode;
        h.count.0 = [0; 16];
        if self.first(c, &LARGE_DC, DC) {
            let mut dc = [0; 16];
            let n = read(c, &LARGE_DC, 16)?;
            c.found[..n].iter().for_each(|&(i, v)| dc[ZIGZAG4[i as usize & 15] as usize] = v);
            self.large_dc(dc);
        }
        if rest {
            for i in 0..16 {
                let (x, y) = (BLOCK_X[i], BLOCK_Y[i]);
                if c.ask(LARGE_REST.any + self.filled(x, y)) {
                    self.job().h.count.0[y * 4 + x] = self.dense_after_dc(c, &LARGE_REST, self.s.qp)?;
                }
            }
        }
        self.dense_chroma(c)?;
        self.finish(Kind::Large);
        Some(())
    }

    /// Whether this macroblock has first coefficients of its own; `mark` says for which colour.
    fn first(&mut self, c: &mut Dense, kind: &Block, mark: u8) -> bool {
        // Where there is no neighbour, one is assumed that is like this macroblock.
        let look = |which| self.beside(which).map_or(self.intra, |s| s.info.marks & mark != 0) as usize;
        let yes = c.ask(kind.any + look(LEFT) + 2 * look(ABOVE));
        self.marks |= if yes { mark } else { 0 };
        yes
    }
    /// How the neighbours of a 4x4 block suggest that it has coefficients.
    #[inline(always)]
    fn filled(&self, x: usize, y: usize) -> usize {
        let (count, none) = (&self.h().count.0, self.intra as u8);
        let a = if x > 0 { count[y * 4 + x - 1] } else if self.near(LEFT) { self.n.left.count[y] } else { none };
        let b = if y > 0 { count[y * 4 + x - 4] } else if self.near(ABOVE) { self.n.above[self.x].count[x] } else { none };
        (a != 0) as usize + 2 * (b != 0) as usize
    }

    /// Reads a block's coefficients into the job; `place` gives the place and the scaled value of each.
    #[inline(always)]
    fn dense_block(&mut self, c: &mut Dense, kind: &Block, max: usize, place: impl Fn(usize, i32) -> (usize, i32)) -> Option<u8> {
        let n = read(c, kind, max)?;
        let len = self.len;
        for (d, &(k, v)) in self.job().d.get_mut(len..)?.iter_mut().zip(&c.found[..n]) {
            let (at, v) = place(k as usize, v);
            *d = (v << 8) as u32 | at as u32;
        }
        self.len = len + n;
        Some(n as u8)
    }
    fn dense_after_dc(&mut self, c: &mut Dense, kind: &Block, qp: i32) -> Option<u8> {
        let scale = &SCALE4[qp as usize % 6];
        self.dense_block(c, kind, 15, |k, v| {
            let at = ZIGZAG4[(k + 1) & 15] as usize;
            (at, v.wrapping_mul(scale[at] as i32) << (qp / 6))
        })
    }

    fn dense_chroma(&mut self, c: &mut Dense) -> Option<()> {
        let level = self.cbp >> 4;
        let h = &mut self.job().h;
        h.level = level;
        h.count_c.0 = [[0; 4]; 2];
        if level == 0 {
            return Some(());
        }
        let qp: [i32; 2] = core::array::from_fn(|i| chroma_qp(self.s.qp, self.s.chroma_qp[i]));
        for (i, qp) in qp.into_iter().enumerate() {
            let mut v = [0; 4];
            if self.first(c, &COLOUR_DC, DC << (i + 1)) {
                let n = read(c, &COLOUR_DC, 4)?;
                c.found[..n].iter().for_each(|&(i, l)| v[i as usize & 3] = l);
            }
            self.chroma_dc(v, qp);
        }
        if level == 1 {
            return Some(());
        }
        for i in 0..2 {
            for k in 0..4 {
                let (x, y) = (k & 1, k >> 1);
                let (count, none) = (&self.h().count_c.0[i], self.intra as u8);
                let a = if x > 0 { count[k - 1] } else if self.near(LEFT) { self.n.left.count_c[i][y] } else { none };
                let b = if y > 0 { count[k - 2] } else if self.near(ABOVE) { self.n.above[self.x].count_c[i][x] } else { none };
                if c.ask(COLOUR_REST.any + (a != 0) as usize + 2 * (b != 0) as usize) {
                    self.job().h.count_c.0[i][k] = self.dense_after_dc(c, &COLOUR_REST, qp[i])?;
                }
            }
        }
        Some(())
    }
}

/// One half of what is sent of a vector. `near`: how large it is in the neighbours together.
fn shift(c: &mut Dense, at: usize, near: u32) -> Option<i32> {
    if !c.ask(at + (near > 2) as usize + (near > 32) as usize) {
        return Some(0);
    }
    let mut v = 1;
    while v < 9 && c.ask(at + 2 + (v as usize).min(4)) {
        v += 1;
    }
    if v == 9 {
        v += c.number(3)?;
    }
    Some(if c.bit() { -(v as i32) } else { v as i32 })
}
