//! Memory access for the inner loops, without a check for every access: the processor spends more time
//! on those than on the pixels. The callers check their limits once per block instead. Whole words,
//! because the processor has no fast way to copy bytes, and calling the general copy routine for
//! sixteen of them costs more than the copy. All checks are there in a debug build.

/// Copies `N` words between places that are both on a word boundary.
/// SAFETY: N * 4 bytes from `t` and `f` must be inside, and `to` and `from` must begin on a boundary.
#[inline(always)]
pub unsafe fn copy<const N: usize>(to: &mut [u8], t: usize, from: &[u8], f: usize) {
    debug_assert!(t + N * 4 <= to.len() && f + N * 4 <= from.len());
    let (d, s) = (to.as_mut_ptr().add(t) as *mut u32, from.as_ptr().add(f) as *const u32);
    debug_assert!(d as usize & 3 == 0 && s as usize & 3 == 0);
    for i in 0..N {
        *d.add(i) = *s.add(i);
    }
}

/// The word at `at`. SAFETY: as for `copy`.
#[inline(always)]
pub unsafe fn word(d: &[u8], at: usize) -> u32 {
    debug_assert!(at + 4 <= d.len() && (d.as_ptr() as usize + at) & 3 == 0);
    *(d.as_ptr().add(at) as *const u32)
}

/// The byte at `at`, as a number. SAFETY: it must be inside.
#[inline(always)]
pub unsafe fn get(d: &[u8], at: usize) -> i32 {
    debug_assert!(at < d.len());
    *d.as_ptr().add(at) as i32
}
/// SAFETY: `at` must be inside.
#[inline(always)]
pub unsafe fn put(d: &mut [u8], at: usize, v: u8) {
    debug_assert!(at < d.len());
    *d.as_mut_ptr().add(at) = v;
}

/// Copies `n` bytes, a multiple of 4, from anywhere in `from` to a word boundary.
/// SAFETY: as for `copy`, and the whole words around the source must be inside too.
#[inline(always)]
pub unsafe fn copy_any(to: &mut [u8], t: usize, from: &[u8], f: usize, n: usize) {
    let odd = f & 3;
    if odd == 0 {
        for i in (0..n).step_by(4) {
            copy::<1>(to, t + i, from, f + i);
        }
        return;
    }
    let shift = odd as u32 * 8;
    let d = to.as_mut_ptr().add(t) as *mut u32;
    let mut have = u32::from_le(word(from, f - odd));
    debug_assert!(t + n <= to.len() && d as usize & 3 == 0 && n & 3 == 0);
    for i in 0..n / 4 {
        let next = u32::from_le(word(from, f - odd + i * 4 + 4));
        *d.add(i) = (have >> shift | next << (32 - shift)).to_le();
        have = next;
    }
}
