//! The work on pixels that is done for sixteen at once. The board's processor has instructions for that,
//! which no compiler uses, so there it is vector.S. Everywhere else it is what stands here, and
//! vector.S must do exactly the same.
//!
//! Every function works on rows of sixteen pixels. SAFETY, for all: the rows must be there, and rows
//! that are written must begin on a boundary of sixteen (eight for `edge_colour`).

/// Memory for rows of sixteen.
#[repr(C, align(16))]
pub struct Rows<const N: usize>(pub [u8; N]);

/// What decides how the sixteen places along an edge are smoothed, a byte for each.
#[derive(Clone, Copy)]
#[repr(C, align(16))]
pub struct Limits {
    pub beta: [u32; 4],       // the most two neighbours may differ, on one side of the edge
    pub alpha: [[u32; 4]; 2], // the same across it, as a sum
    pub off: [u32; 4],        // not 0: leave as it is
    /// The most a pixel may change. For a strong edge: the most the two at the edge may differ to
    /// change three pixels on each side.
    pub most: [u32; 4],
    pub minus: [u32; 4], // the same below zero
}
impl Limits {
    pub const NONE: Limits = Limits { beta: [0; 4], alpha: [[0; 4]; 2], off: [!0; 4], most: [0; 4], minus: [0; 4] };
}

#[cfg(target_arch = "xtensa")]
pub use fast::*;
#[cfg(not(target_arch = "xtensa"))]
pub use plain::*;

#[cfg(target_arch = "xtensa")]
mod fast {
    use super::Limits;
    core::arch::global_asm!(include_str!("vector.S"));

    /// Numbers for vector.S, in the order in which it reads them.
    #[repr(C, align(16))]
    pub struct Numbers<T, const N: usize>([T; N]);
    static EDGE: Numbers<i8, 9> = Numbers([-128, 4, -4, 1, -1, 2, -4, 1, -128]);
    static STRONG: Numbers<i8, 14> = Numbers([-128, 2, 3, 1, 4, -128, 1, 2, -128, 1, 2, 2, 1, -128]);
    static COLOUR: Numbers<i8, 6> = Numbers([-128, 4, -4, 1, -1, -128]);
    static COLOUR_STRONG: Numbers<i8, 4> = Numbers([-128, 1, 2, -128]);
    static HALF: Numbers<i8, 5> = Numbers([1, -5, 20, 16, -128]);
    static HALVES: Numbers<i16, 5> = Numbers([1, -5, 20, 16, 255]);

    extern "C" {
        fn v_turn(a: *const u8, b: *const u8, step: usize, c: *mut u8, d: *mut u8, step_to: usize);
        fn v_edge(at: *mut u8, step: usize, l: &Limits, n: *const i8) -> u32;
        fn v_edge_strong(at: *mut u8, step: usize, l: &Limits, n: *const i8) -> u32;
        fn v_edge_colour(u: *mut u8, v: *mut u8, step: usize, l: &Limits, n: *const i8) -> u32;
        fn v_edge_colour_strong(u: *mut u8, v: *mut u8, step: usize, l: &Limits, n: *const i8) -> u32;
        fn v_half_h(s: *const u8, d: *mut u8, h: usize, n: *const i8);
        fn v_half_v(s: *const u8, d: *mut u8, h: usize, n: *const i8);
        fn v_half_hv(s: *const u8, d: *mut u8, h: usize, n: *const i16);
        fn v_average(d: *mut u8, s: *const u8, h: usize);
        fn v_blend(s: *const u8, d: *mut u8, h: usize, n: *const i8);
    }

    #[inline(always)]
    pub unsafe fn turn(a: *const u8, b: *const u8, step: usize, c: *mut u8, d: *mut u8, step_to: usize) {
        v_turn(a, b, step, c, d, step_to)
    }
    #[inline(always)]
    pub unsafe fn edge(at: *mut u8, step: usize, l: &Limits, strong: bool) -> bool {
        0 != if strong { v_edge_strong(at, step, l, STRONG.0.as_ptr()) } else { v_edge(at, step, l, EDGE.0.as_ptr()) }
    }
    #[inline(always)]
    pub unsafe fn edge_colour(u: *mut u8, v: *mut u8, step: usize, l: &Limits, strong: bool) -> bool {
        0 != if strong { v_edge_colour_strong(u, v, step, l, COLOUR_STRONG.0.as_ptr()) } else { v_edge_colour(u, v, step, l, COLOUR.0.as_ptr()) }
    }
    #[inline(always)]
    pub unsafe fn half_h(s: *const u8, d: *mut u8, h: usize) {
        v_half_h(s, d, h, HALF.0.as_ptr())
    }
    #[inline(always)]
    pub unsafe fn half_v(s: *const u8, d: *mut u8, h: usize) {
        v_half_v(s, d, h, HALF.0.as_ptr())
    }
    #[inline(always)]
    pub unsafe fn half_hv(s: *const u8, d: *mut u8, h: usize) {
        v_half_hv(s, d, h, HALVES.0.as_ptr())
    }
    #[inline(always)]
    pub unsafe fn average(d: *mut u8, s: *const u8, h: usize) {
        v_average(d, s, h)
    }
    #[inline(always)]
    pub unsafe fn blend(s: *const u8, d: *mut u8, h: usize, k: [i32; 4]) {
        let n = [32, -128, k[0] as i8, k[1] as i8, k[2] as i8, k[3] as i8, 1];
        v_blend(s, d, h, n.as_ptr())
    }
}

#[cfg(not(target_arch = "xtensa"))]
mod plain {
    use super::Limits;
    use crate::pixels::{clip, S};

    /// Turns 16x16 pixels, so that rows become columns: eight rows from `a` and eight from `b` on, `step`
    /// apart, and the same for the result.
    pub unsafe fn turn(a: *const u8, b: *const u8, step: usize, c: *mut u8, d: *mut u8, step_to: usize) {
        let mut t = [[0; 16]; 16];
        for (y, t) in t.iter_mut().enumerate() {
            let row = if y < 8 { a } else { b }.add(y % 8 * step);
            t.copy_from_slice(core::slice::from_raw_parts(row, 16));
        }
        for y in 0..16 {
            let row = if y < 8 { c } else { d }.add(y % 8 * step_to);
            for (x, t) in t.iter().enumerate() {
                *row.add(x) = t[y];
            }
        }
    }

    /// Smooths across the edge above the row `at`. Whether pixels above it have changed.
    pub unsafe fn edge(at: *mut u8, step: usize, l: &Limits, strong: bool) -> bool {
        smooth([at, at.add(8)], step, l, strong, true)
    }
    /// The same for colour: the eight pixels from `u` and the eight from `v` on.
    pub unsafe fn edge_colour(u: *mut u8, v: *mut u8, step: usize, l: &Limits, strong: bool) -> bool {
        smooth([u, v], step, l, strong, false)
    }

    fn tap(p: impl Fn(usize) -> i32) -> i32 {
        p(0) + p(5) - 5 * (p(1) + p(4)) + 20 * (p(2) + p(3))
    }
    #[inline(always)]
    unsafe fn rows(d: *mut u8, h: usize, f: impl Fn(usize, usize) -> i32) {
        for y in 0..h {
            for x in 0..16 {
                *d.add(y * S + x) = clip(f(x, y));
            }
        }
    }
    /// Half a pixel to the right, for `h` rows. `s` is two pixels before the first one and at most six
    /// after a boundary of sixteen.
    pub unsafe fn half_h(s: *const u8, d: *mut u8, h: usize) {
        rows(d, h, |x, y| (tap(|i| *s.add(y * S + x + i) as i32) + 16) >> 5)
    }
    /// Half a pixel down. `s` is two rows above the first one.
    pub unsafe fn half_v(s: *const u8, d: *mut u8, h: usize) {
        rows(d, h, |x, y| (tap(|i| *s.add((y + i) * S + x) as i32) + 16) >> 5)
    }
    /// Half a pixel both ways. `s` is two pixels before and two rows above the first one.
    pub unsafe fn half_hv(s: *const u8, d: *mut u8, h: usize) {
        rows(d, h, |x, y| (tap(|j| tap(|i| *s.add((y + j) * S + x + i) as i32)) + 512) >> 10)
    }
    /// The average of `d` and `s`, which may begin anywhere.
    pub unsafe fn average(d: *mut u8, s: *const u8, h: usize) {
        rows(d, h, |x, y| (*d.add(y * S + x) as i32 + *s.add(y * S + x) as i32 + 1) >> 1)
    }
    /// Eight pixels, blended from the four around each: `k` parts of 64 from the left, the right, and
    /// the two below them. `s` is at most seven after a boundary of sixteen, `h` is even. The other
    /// eight pixels of a row of `d` may change too.
    pub unsafe fn blend(s: *const u8, d: *mut u8, h: usize, k: [i32; 4]) {
        for (y, x) in (0..h).flat_map(|y| (0..8).map(move |x| (y, x))) {
            let px = |i: usize| *s.add(y * S + x + i) as i32;
            *d.add(y * S + x) = ((k[0] * px(0) + k[1] * px(1) + k[2] * px(S) + k[3] * px(S + 1) + 32) >> 6) as u8;
        }
    }

    unsafe fn smooth(at: [*mut u8; 2], step: usize, l: &Limits, strong: bool, luma: bool) -> bool {
        let lane = |v: &[u32; 4], i: usize| v[i / 4].to_le_bytes()[i % 4] as i32;
        let mut changed = false;
        for i in 0..16 {
            let row = |n: isize| at[i / 8].offset(n * step as isize).add(i % 8);
            let px = |n: isize| *row(n) as i32;
            let (p1, p0, q0, q1) = (px(-2), px(-1), px(0), px(1));
            let (beta, most) = (lane(&l.beta, i), lane(&l.most, i));
            if lane(&l.off, i) != 0
                || (p0 - q0).abs() > lane(&l.alpha[0], i) + lane(&l.alpha[1], i)
                || (p1 - p0).abs() > beta
                || (q1 - q0).abs() > beta
            {
                continue;
            }
            // Both sides are the same, seen from the edge. True if it has changed.
            let strongly = |side: isize, p1: i32, p0: i32, q0: i32, q1: i32| {
                let at = |n: isize| if side < 0 { -1 - n } else { n };
                let mut new = [(2 * p1 + p0 + q1 + 2) >> 2, p1, 0];
                let mut n = 2;
                if luma {
                    let (p2, p3) = (px(at(2)), px(at(3)));
                    new[2] = p2;
                    n = 3;
                    if (p0 - q0).abs() <= most && (p2 - p0).abs() <= beta {
                        new = [
                            (p2 + 2 * p1 + 2 * p0 + 2 * q0 + q1 + 4) >> 3,
                            (p2 + p1 + p0 + q0 + 2) >> 2,
                            (2 * p3 + 3 * p2 + p1 + p0 + q0 + 4) >> 3,
                        ];
                    }
                }
                (0..n).fold(false, |c, i| {
                    let (to, v) = (row(at(i as isize)), new[i] as u8);
                    c | (core::ptr::replace(to, v) != v)
                })
            };
            if strong {
                // The first call changes pixels that the second one takes from its arguments.
                changed |= strongly(-1, p1, p0, q0, q1);
                strongly(1, q1, q0, p0, p1);
                continue;
            }
            let (mut p, mut q, mut most_all) = (0, 0, most);
            if luma {
                let (p2, q2) = (px(-3), px(2));
                let mid = (p0 + q0 + 1) >> 1;
                if (p2 - p0).abs() <= beta {
                    p = ((p2 + mid - 2 * p1) >> 1).clamp(-most, most);
                    most_all += 1;
                }
                if (q2 - q0).abs() <= beta {
                    q = ((q2 + mid - 2 * q1) >> 1).clamp(-most, most);
                    most_all += 1;
                }
                *row(-2) = (p1 + p) as u8;
                *row(1) = (q1 + q) as u8;
            }
            let v = ((((q0 - p0) << 2) + (p1 - q1) + 4) >> 3).clamp(-most_all, most_all);
            *row(-1) = clip(p0 + v);
            *row(0) = clip(q0 - v);
            changed |= p != 0 || v != 0;
        }
        changed
    }
}
