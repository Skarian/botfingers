//! Coefficients of a block (CAVLC). No code has more than four bits from its first 1 on, so a
//! table is indexed by the number of leading zeros and the three bits after the first 1.

use crate::bits::Bits;

const fn table<const N: usize>(mut out: [u16; N], len: &[u8], code: &[u8]) -> [u16; N] {
    let mut s = 0;
    while s < len.len() {
        let (l, c) = (len[s] as u32, code[s] as u32);
        if l != 0 {
            let first = (c << (32 - l)) | if c == 0 { 1 << (31 - l) } else { 0 };
            // A code of only zeros is found by its length: every longer run of zeros is the same.
            if c == 0 {
                let mut i = l as usize * 8;
                while i < N {
                    out[i] = ((s as u16) << 5) | l as u16;
                    i += 1;
                }
            } else {
                let zeros = first.leading_zeros();
                let after = l - zeros - 1;
                let base = (((first << zeros) >> 28) & 7) as usize;
                let mut k = 0;
                while k < 1 << (3 - after) {
                    out[zeros as usize * 8 + base + k] = ((s as u16) << 5) | l as u16;
                    k += 1;
                }
            }
        }
        s += 1;
    }
    out
}

#[rustfmt::skip]
const TOKEN_LEN: [[u8; 68]; 3] = [
    [1,0,0,0, 6,2,0,0, 8,6,3,0, 9,8,7,5, 10,9,8,6, 11,10,9,7, 13,11,10,8, 13,13,11,9, 13,13,13,10,
     14,14,13,11, 14,14,14,13, 15,15,14,14, 15,15,15,14, 16,15,15,15, 16,16,16,15, 16,16,16,16, 16,16,16,16],
    [2,0,0,0, 6,2,0,0, 6,5,3,0, 7,6,6,4, 8,6,6,4, 8,7,7,5, 9,8,8,6, 11,9,9,6, 11,11,11,7,
     12,11,11,9, 12,12,12,11, 12,12,12,11, 13,13,13,12, 13,13,13,13, 13,14,13,13, 14,14,14,13, 14,14,14,14],
    [4,0,0,0, 6,4,0,0, 6,5,4,0, 6,5,5,4, 7,5,5,4, 7,5,5,4, 7,6,6,4, 7,6,6,4, 8,7,7,5,
     8,8,7,6, 9,8,8,7, 9,9,8,8, 9,9,9,8, 10,9,9,9, 10,10,10,10, 10,10,10,10, 10,10,10,10],
];
#[rustfmt::skip]
const TOKEN_CODE: [[u8; 68]; 3] = [
    [1,0,0,0, 5,1,0,0, 7,4,1,0, 7,6,5,3, 7,6,5,3, 7,6,5,4, 15,6,5,4, 11,14,5,4, 8,10,13,4,
     15,14,9,4, 11,10,13,12, 15,14,9,12, 11,10,13,8, 15,1,9,12, 11,14,13,8, 7,10,9,12, 4,6,5,8],
    [3,0,0,0, 11,2,0,0, 7,7,3,0, 7,10,9,5, 7,6,5,4, 4,6,5,6, 7,6,5,8, 15,6,5,4, 11,14,13,4,
     15,10,9,4, 11,14,13,12, 8,10,9,8, 15,14,13,12, 11,10,9,12, 7,11,6,8, 9,8,10,1, 7,6,5,4],
    [15,0,0,0, 15,14,0,0, 11,15,13,0, 8,12,14,12, 15,10,11,11, 11,8,9,10, 9,14,13,9, 8,10,9,8, 15,14,13,13,
     11,14,10,12, 15,10,13,12, 11,14,9,12, 8,10,13,8, 13,7,9,12, 9,12,11,10, 5,8,7,6, 1,4,3,2],
];
static TOKEN: [[u16; 128]; 3] = [
    table([0; 128], &TOKEN_LEN[0], &TOKEN_CODE[0]),
    table([0; 128], &TOKEN_LEN[1], &TOKEN_CODE[1]),
    table([0; 128], &TOKEN_LEN[2], &TOKEN_CODE[2]),
];
static TOKEN_DC: [u16; 72] = table(
    [0; 72],
    &[2, 0, 0, 0, 6, 1, 0, 0, 6, 6, 3, 0, 6, 7, 7, 6, 6, 8, 8, 7],
    &[1, 0, 0, 0, 7, 1, 0, 0, 4, 6, 1, 0, 3, 3, 2, 5, 2, 3, 2, 0],
);
static ZEROS: [[u16; 80]; 15] = [
    table([0; 80], &[1, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 9], &[1, 3, 2, 3, 2, 3, 2, 3, 2, 3, 2, 3, 2, 3, 2, 1]),
    table([0; 80], &[3, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 6, 6, 6, 6], &[7, 6, 5, 4, 3, 5, 4, 3, 2, 3, 2, 3, 2, 1, 0]),
    table([0; 80], &[4, 3, 3, 3, 4, 4, 3, 3, 4, 5, 5, 6, 5, 6], &[5, 7, 6, 5, 4, 3, 4, 3, 2, 3, 2, 1, 1, 0]),
    table([0; 80], &[5, 3, 4, 4, 3, 3, 3, 4, 3, 4, 5, 5, 5], &[3, 7, 5, 4, 6, 5, 4, 3, 3, 2, 2, 1, 0]),
    table([0; 80], &[4, 4, 4, 3, 3, 3, 3, 3, 4, 5, 4, 5], &[5, 4, 3, 7, 6, 5, 4, 3, 2, 1, 1, 0]),
    table([0; 80], &[6, 5, 3, 3, 3, 3, 3, 3, 4, 3, 6], &[1, 1, 7, 6, 5, 4, 3, 2, 1, 1, 0]),
    table([0; 80], &[6, 5, 3, 3, 3, 2, 3, 4, 3, 6], &[1, 1, 5, 4, 3, 3, 2, 1, 1, 0]),
    table([0; 80], &[6, 4, 5, 3, 2, 2, 3, 3, 6], &[1, 1, 1, 3, 3, 2, 2, 1, 0]),
    table([0; 80], &[6, 6, 4, 2, 2, 3, 2, 5], &[1, 0, 1, 3, 2, 1, 1, 1]),
    table([0; 80], &[5, 5, 3, 2, 2, 2, 4], &[1, 0, 1, 3, 2, 1, 1]),
    table([0; 80], &[4, 4, 3, 3, 1, 3], &[0, 1, 1, 2, 1, 3]),
    table([0; 80], &[4, 4, 2, 1, 3], &[0, 1, 1, 1, 1]),
    table([0; 80], &[3, 3, 1, 2], &[0, 1, 1, 1]),
    table([0; 80], &[2, 2, 1], &[0, 1, 1]),
    table([0; 80], &[1, 1], &[0, 1]),
];
static ZEROS_DC: [[u16; 32]; 3] = [
    table([0; 32], &[1, 2, 3, 3], &[1, 1, 1, 0]),
    table([0; 32], &[1, 2, 2], &[1, 1, 0]),
    table([0; 32], &[1, 1], &[1, 0]),
];
static RUN: [[u16; 96]; 7] = [
    table([0; 96], &[1, 1], &[1, 0]),
    table([0; 96], &[1, 2, 2], &[1, 1, 0]),
    table([0; 96], &[2, 2, 2, 2], &[3, 2, 1, 0]),
    table([0; 96], &[2, 2, 2, 3, 3], &[3, 2, 1, 1, 0]),
    table([0; 96], &[2, 2, 3, 3, 3, 3], &[3, 2, 3, 2, 1, 0]),
    table([0; 96], &[2, 3, 3, 3, 3, 3, 3], &[3, 0, 1, 3, 2, 5, 4]),
    table([0; 96], &[3, 3, 3, 3, 3, 3, 3, 4, 5, 6, 7, 8, 9, 10, 11], &[7, 6, 5, 4, 3, 2, 1, 1, 1, 1, 1, 1, 1, 1, 1]),
];

#[inline(always)]
fn look(b: &mut Bits, t: &[u16]) -> Option<u32> {
    let v = b.peek();
    let zeros = v.leading_zeros() as usize;
    let i = zeros * 8 + (((v << (zeros & 31)) >> 28) & 7) as usize;
    let e = *t.get(i).or(t.last())? as u32;
    if e == 0 {
        return None;
    }
    b.skip(e & 31);
    Some(e >> 5)
}

/// Reads one block and calls `put(position, level)` for each coefficient that is not zero, positions
/// counted from 0 in the block's own order. `nc` is the neighbours' count, or -1 for chroma DC.
/// Returns the number of coefficients, or None when the data is damaged.
#[inline(always)]
pub fn block(b: &mut Bits, nc: i32, max: usize, mut put: impl FnMut(usize, i32)) -> Option<usize> {
    let token = match nc {
        0..=1 => look(b, &TOKEN[0])?,
        2..=3 => look(b, &TOKEN[1])?,
        4..=7 => look(b, &TOKEN[2])?,
        -1 => look(b, &TOKEN_DC)?,
        _ => match b.u(6) {
            3 => 0,
            v => v + 4,
        },
    };
    let (total, ones) = ((token >> 2) as usize, (token & 3) as usize);
    if total == 0 {
        return Some(0);
    }
    if total > max || ones > total {
        return None;
    }
    let mut level = [0i32; 16];
    let signs = b.u(ones as u32);
    for (i, l) in level.iter_mut().enumerate().take(ones) {
        *l = 1 - 2 * ((signs >> (ones - 1 - i)) & 1) as i32;
    }
    let mut suffix = (total > 10 && ones < 3) as u32;
    for i in ones..total {
        let prefix = b.peek().leading_zeros();
        if prefix > 20 {
            return None;
        }
        b.skip(prefix + 1);
        let mut code = prefix.min(15) << suffix;
        let size = if prefix == 14 && suffix == 0 { 4 } else if prefix >= 15 { prefix - 3 } else { suffix };
        code += b.u(size);
        if prefix >= 15 && suffix == 0 {
            code += 15;
        }
        if prefix >= 16 {
            code += (1 << (prefix - 3)) - 4096;
        }
        if i == ones && ones < 3 {
            code += 2;
        }
        let size = (code as i32 + 2) >> 1;
        level[i] = if code & 1 == 0 { size } else { -((code as i32 + 1) >> 1) };
        if suffix == 0 {
            suffix = 1;
        }
        if size > (3 << (suffix - 1)) && suffix < 6 {
            suffix += 1;
        }
    }
    let mut zeros = if total == max {
        0
    } else if nc == -1 {
        look(b, &ZEROS_DC[total - 1])? as usize
    } else {
        look(b, &ZEROS[total - 1])? as usize
    };
    if zeros + total > max {
        return None;
    }
    let mut at = zeros + total - 1;
    for (i, &l) in level[..total].iter().enumerate() {
        put(at, l);
        if i + 1 == total {
            break;
        }
        let mut run = 0;
        if zeros > 0 {
            run = look(b, &RUN[zeros.min(7) - 1])? as usize;
            if run > zeros {
                return None;
            }
            zeros -= run;
        }
        at = at.checked_sub(1 + run)?;
    }
    Some(total)
}
