//! Copies of a few bytes, a word at a time. The processor has no fast way to copy bytes, and calling
//! the general copy routine for sixteen of them costs more than the copy.

/// Copies `N` words between places that are both on a word boundary.
#[inline(always)]
pub fn copy<const N: usize>(to: &mut [u8], t: usize, from: &[u8], f: usize) {
    let (to, from) = (&mut to[t..t + N * 4], &from[f..f + N * 4]);
    let (d, s) = (to.as_mut_ptr() as *mut [u32; N], from.as_ptr() as *const [u32; N]);
    assert!(d as usize & 3 == 0 && s as usize & 3 == 0);
    // SAFETY: both slices are N words long, aligned, and cannot overlap.
    unsafe { *d = *s }
}

/// The word at `at`, which is on a word boundary.
#[inline(always)]
pub fn word(d: &[u8], at: usize) -> u32 {
    let s = d[at..at + 4].as_ptr() as *const u32;
    assert!(s as usize & 3 == 0);
    // SAFETY: four bytes, aligned.
    unsafe { *s }
}

/// Copies `n` bytes, a multiple of 4, from anywhere in `from` to a word boundary.
#[inline(always)]
pub fn copy_any(to: &mut [u8], t: usize, from: &[u8], f: usize, n: usize) {
    let (to, src) = (&mut to[t..t + n], &from[f..f + n]);
    let (d, s) = (to.as_mut_ptr() as *mut u32, src.as_ptr());
    let odd = s as usize & 3;
    assert!(d as usize & 3 == 0 && n & 3 == 0);
    if odd == 0 {
        let s = s as *const u32;
        for i in 0..n / 4 {
            // SAFETY: within both slices, aligned.
            unsafe { *d.add(i) = *s.add(i) }
        }
    } else if f >= odd && f + n + 4 <= from.len() && cfg!(target_endian = "little") {
        let shift = odd as u32 * 8;
        // SAFETY: the whole words around the source are inside `from`, as just checked.
        unsafe {
            let s = s.sub(odd) as *const u32;
            let mut have = *s;
            for i in 0..n / 4 {
                let next = *s.add(i + 1);
                *d.add(i) = have >> shift | next << (32 - shift);
                have = next;
            }
        }
    } else {
        to.copy_from_slice(src);
    }
}
