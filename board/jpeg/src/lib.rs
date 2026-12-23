//! A JPEG encoder for pictures as the h264 crate keeps them: macroblock by macroblock, 16 rows of 16
//! pixels Y, then 8 rows of 8 pixels U, then the same of V. A JPEG with 4:2:0 colour is made of the
//! same blocks, so nothing has to be rearranged.
#![cfg_attr(not(test), no_std)]

use core::ops::Range;

/// Part of a picture. `x` and `y` are multiples of 16.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Area {
    pub x: usize,
    pub y: usize,
    pub width: usize,
    pub height: usize,
}

#[rustfmt::skip]
static ZIGZAG: [u8; 64] = [
    0, 1, 8, 16, 9, 2, 3, 10, 17, 24, 32, 25, 18, 11, 4, 5, 12, 19, 26, 33, 40, 48, 41, 34, 27, 20, 13, 6, 7, 14, 21, 28,
    35, 42, 49, 56, 57, 50, 43, 36, 29, 22, 15, 23, 30, 37, 44, 51, 58, 59, 52, 45, 38, 31, 39, 46, 53, 60, 61, 54, 47, 55, 62, 63,
];
/// The example tables of the JPEG standard (annex K), row by row.
#[rustfmt::skip]
static QUANT: [[u8; 64]; 2] = [
    [16, 11, 10, 16, 24, 40, 51, 61, 12, 12, 14, 19, 26, 58, 60, 55, 14, 13, 16, 24, 40, 57, 69, 56, 14, 17, 22, 29, 51, 87, 80, 62,
     18, 22, 37, 56, 68, 109, 103, 77, 24, 35, 55, 64, 81, 104, 113, 92, 49, 64, 78, 87, 103, 121, 120, 101, 72, 92, 95, 98, 112, 100, 103, 99],
    [17, 18, 24, 47, 99, 99, 99, 99, 18, 21, 26, 66, 99, 99, 99, 99, 24, 26, 56, 99, 99, 99, 99, 99, 47, 66, 99, 99, 99, 99, 99, 99,
     99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99, 99],
];
static DC_COUNT: [[u8; 16]; 2] =
    [[0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0], [0, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0]];
static DC_VALUE: [u8; 12] = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11];
static AC_COUNT: [[u8; 16]; 2] =
    [[0, 2, 1, 3, 3, 2, 4, 3, 5, 5, 4, 4, 0, 0, 1, 125], [0, 2, 1, 2, 4, 4, 3, 4, 7, 5, 4, 4, 0, 1, 2, 119]];
#[rustfmt::skip]
static AC_VALUE: [[u8; 162]; 2] = [
    [0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12, 0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07, 0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xa1, 0x08,
     0x23, 0x42, 0xb1, 0xc1, 0x15, 0x52, 0xd1, 0xf0, 0x24, 0x33, 0x62, 0x72, 0x82, 0x09, 0x0a, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x25, 0x26, 0x27, 0x28,
     0x29, 0x2a, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59,
     0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
     0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4, 0xb5, 0xb6,
     0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda, 0xe1, 0xe2,
     0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf1, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0xfa],
    [0x00, 0x01, 0x02, 0x03, 0x11, 0x04, 0x05, 0x21, 0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71, 0x13, 0x22, 0x32, 0x81, 0x08, 0x14, 0x42, 0x91,
     0xa1, 0xb1, 0xc1, 0x09, 0x23, 0x33, 0x52, 0xf0, 0x15, 0x62, 0x72, 0xd1, 0x0a, 0x16, 0x24, 0x34, 0xe1, 0x25, 0xf1, 0x17, 0x18, 0x19, 0x1a, 0x26,
     0x27, 0x28, 0x29, 0x2a, 0x35, 0x36, 0x37, 0x38, 0x39, 0x3a, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49, 0x4a, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58,
     0x59, 0x5a, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69, 0x6a, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79, 0x7a, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87,
     0x88, 0x89, 0x8a, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98, 0x99, 0x9a, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xb2, 0xb3, 0xb4,
     0xb5, 0xb6, 0xb7, 0xb8, 0xb9, 0xba, 0xc2, 0xc3, 0xc4, 0xc5, 0xc6, 0xc7, 0xc8, 0xc9, 0xca, 0xd2, 0xd3, 0xd4, 0xd5, 0xd6, 0xd7, 0xd8, 0xd9, 0xda,
     0xe2, 0xe3, 0xe4, 0xe5, 0xe6, 0xe7, 0xe8, 0xe9, 0xea, 0xf2, 0xf3, 0xf4, 0xf5, 0xf6, 0xf7, 0xf8, 0xf9, 0xfa],
];

/// Codes by symbol: the code in the low 16 bits, its length above.
const fn codes(count: &[u8; 16], value: &[u8]) -> [u32; 256] {
    let mut t = [0; 256];
    let (mut code, mut k, mut len) = (0, 0, 0);
    while len < 16 {
        let mut i = 0;
        while i < count[len] {
            t[value[k] as usize] = (len as u32 + 1) << 16 | code;
            code += 1;
            k += 1;
            i += 1;
        }
        code <<= 1;
        len += 1;
    }
    t
}
static DC: [[u32; 256]; 2] = [codes(&DC_COUNT[0], &DC_VALUE), codes(&DC_COUNT[1], &DC_VALUE)];
static AC: [[u32; 256]; 2] = [codes(&AC_COUNT[0], &AC_VALUE[0]), codes(&AC_COUNT[1], &AC_VALUE[1])];

struct Out<'a> {
    d: &'a mut [u8],
    len: usize,
    hold: u32, // bits not written yet, first one highest
    have: u32,
}
impl Out<'_> {
    fn bytes(&mut self, b: &[u8]) {
        for &b in b {
            self.byte(b);
        }
    }
    #[inline(always)]
    fn byte(&mut self, b: u8) {
        if let Some(o) = self.d.get_mut(self.len) {
            *o = b;
        }
        self.len += 1;
    }
    /// Up to 16 bits.
    #[inline(always)]
    fn bits(&mut self, v: u32, n: u32) {
        self.have += n;
        self.hold |= v << (32 - self.have);
        while self.have >= 8 {
            let b = (self.hold >> 24) as u8;
            self.byte(b);
            if b == 255 {
                self.byte(0);
            }
            self.hold <<= 8;
            self.have -= 8;
        }
    }
    /// The code of a symbol, then a number of the size the symbol's low four bits give.
    #[inline(always)]
    fn coded(&mut self, code: u32, v: i32, size: u32) {
        self.bits(code & 0xffff, code >> 16);
        if size > 0 {
            self.bits((if v < 0 { v - 1 } else { v }) as u32 & ((1 << size) - 1), size);
        }
    }
}

/// Divides by the quantiser with a multiplication, rounding to the nearest. The transform below leaves
/// its results larger by a factor for each row and column (Arai, Agui, Nakajima), which goes in here.
fn divisors(quant: &[u8; 64]) -> [i32; 64] {
    // cos(k pi / 16) * sqrt(2), the first one 1; times 2^14. The results are times 2^28.
    const F: [i64; 8] = [16384, 22725, 21407, 19266, 16384, 12873, 8867, 4520];
    core::array::from_fn(|i| {
        let d = quant[i] as i64 * F[i / 8] * F[i % 8] * 8;
        (((1i64 << 56) + d / 2) / d) as i32
    })
}

/// One pass of the transform over eight values.
#[inline(always)]
fn dct(v: [i32; 8]) -> [i32; 8] {
    let mul = |v: i32, c: i32| (v * c + 128) >> 8;
    let s: [i32; 4] = [v[0] + v[7], v[1] + v[6], v[2] + v[5], v[3] + v[4]];
    let d: [i32; 4] = [v[0] - v[7], v[1] - v[6], v[2] - v[5], v[3] - v[4]];
    let (a, b, c, e) = (s[0] + s[3], s[1] + s[2], s[1] - s[2], s[0] - s[3]);
    let z = mul(c + e, 181);
    let (p, q, r) = (d[3] + d[2], d[2] + d[1], d[1] + d[0]);
    let z5 = mul(p - r, 98);
    let (z2, z4, z3) = (mul(p, 139) + z5, mul(r, 334) + z5, mul(q, 181));
    let (z11, z13) = (d[0] + z3, d[0] - z3);
    [a + b, z11 + z4, e + z, z13 - z2, a - b, z13 + z2, e - z, z11 - z4]
}

struct Encoder<'a> {
    out: Out<'a>,
    divisors: &'a [[i32; 64]; 2],
    before: [i32; 3],
}
impl<'a> Encoder<'a> {
    /// Encodes the macroblocks in these rows and columns, up to a whole byte. The length, or None if it does not fit.
    fn rows(d: &'a mut [u8], divisors: &'a [[i32; 64]; 2], picture: Picture, wide: usize, y: Range<usize>, x: Range<usize>) -> Option<usize> {
        let mut e = Encoder { out: Out { d, len: 0, hold: 0, have: 0 }, divisors, before: [0; 3] };
        for (y, x) in y.flat_map(|y| x.clone().map(move |x| (y, x))) {
            let block = picture(y * wide + x);
            // To fast memory first, and to the range of values a JPEG has: 0 to 255.
            let mut b = [0u8; 384];
            for (i, (b, &v)) in b.iter_mut().zip(block).enumerate() {
                *b = if i < 256 { FULL[v as usize].0 } else { FULL[v as usize].1 };
            }
            for at in [0, 8, 128, 136] {
                e.block(&b, at, 16, 0);
            }
            e.block(&b, 256, 8, 1);
            e.block(&b, 320, 8, 2);
        }
        e.out.bits(127, 7);
        (e.out.len <= e.out.d.len()).then_some(e.out.len)
    }
    /// Encodes the 8x8 pixels at `at` in rows of `row`.
    fn block(&mut self, d: &[u8], at: usize, row: usize, part: usize) {
        let kind = (part > 0) as usize;
        let mut c = [0i32; 64];
        let d = &d[at..at + 7 * row + 8];
        let first = d[0];
        let mut flat = true;
        for y in 0..8 {
            let r: &[u8; 8] = d[y * row..y * row + 8].try_into().unwrap();
            // Rows of one value are common on screens, and their transform is trivial.
            if *r == [r[0]; 8] {
                flat &= r[0] == first;
                c[y * 8] = (r[0] as i32 - 128) * 8;
            } else {
                flat = false;
                c[y * 8..y * 8 + 8].copy_from_slice(&dct(r.map(|v| v as i32 - 128)));
            }
        }
        let k = &self.divisors[kind];
        let quant = |v: i32, i: usize| {
            let q = (v.unsigned_abs() as i64 * k[i] as i64 + (1 << 27)) >> 28;
            if v < 0 { -(q as i32) } else { q as i32 }
        };
        if flat {
            c[0] *= 8;
        } else {
            for x in 0..8 {
                let v = dct([c[x], c[x + 8], c[x + 16], c[x + 24], c[x + 32], c[x + 40], c[x + 48], c[x + 56]]);
                for (y, v) in v.into_iter().enumerate() {
                    c[y * 8 + x] = v;
                }
            }
        }
        let dc = quant(c[0], 0);
        let v = dc - core::mem::replace(&mut self.before[part], dc);
        let size = 32 - v.unsigned_abs().leading_zeros();
        self.out.coded(DC[kind][size as usize], v, size);
        let mut zeros = 0;
        if !flat {
            for &i in &ZIGZAG[1..] {
                let v = quant(c[i as usize & 63], i as usize & 63);
                if v == 0 {
                    zeros += 1;
                    continue;
                }
                while zeros > 15 {
                    self.out.coded(AC[kind][0xf0], 0, 0);
                    zeros -= 16;
                }
                let size = 32 - v.unsigned_abs().leading_zeros();
                self.out.coded(AC[kind][(zeros << 4 | size as usize) & 255], v, size);
                zeros = 0;
            }
        }
        if flat || zeros > 0 {
            self.out.coded(AC[kind][0], 0, 0);
        }
    }
}

/// Something to do, for another thread as well.
pub type Work<'a> = &'a mut (dyn FnMut() + Send);

/// Gives a macroblock of the picture, counted from the top left.
pub type Picture<'a> = &'a (dyn Fn(usize) -> &'a [u8; 384] + Sync);

/// Encodes `area` of a picture that is `wide` macroblocks wide, at a quality from 1 to 100. The colours
/// are those of video: Y from 16 to 235. `both` must do two things, best at the same time: they are the
/// upper and the lower half, which a restart marker keeps independent of each other.
/// Returns the length, or None if `out` is too small: each half needs to fit into one half of it.
#[inline(never)]
#[cfg_attr(target_os = "none", link_section = ".cold")]
pub fn encode(picture: Picture, wide: usize, area: Area, quality: i32, out: &mut [u8], both: impl FnOnce(Work, Work)) -> Option<usize> {
    let scale = if quality < 50 { 5000 / quality.max(1) } else { 200 - 2 * quality.min(100) };
    let quant = QUANT.each_ref().map(|t| t.map(|q| ((q as i32 * scale + 50) / 100).clamp(1, 255) as u8));
    let divisors = [divisors(&quant[0]), divisors(&quant[1])];
    let x = area.x / 16..(area.x + area.width).div_ceil(16);
    let y = area.y / 16..(area.y + area.height).div_ceil(16);
    let middle = y.start + y.len().div_ceil(2);

    let mut o = Out { d: out, len: 0, hold: 0, have: 0 };
    o.bytes(&[0xff, 0xd8]);
    for (i, q) in quant.iter().enumerate() {
        o.bytes(&[0xff, 0xdb, 0, 67, i as u8]);
        for &z in &ZIGZAG {
            o.byte(q[z as usize]);
        }
    }
    let (w, h) = (area.width as u16, area.height as u16);
    let [w, h] = [w.to_be_bytes(), h.to_be_bytes()];
    o.bytes(&[0xff, 0xc0, 0, 17, 8, h[0], h[1], w[0], w[1], 3, 1, 0x22, 0, 2, 0x11, 1, 3, 0x11, 1]);
    for i in 0..2 {
        for (class, count, value) in [(0, &DC_COUNT[i], &DC_VALUE[..]), (0x10, &AC_COUNT[i], &AC_VALUE[i][..])] {
            o.bytes(&[0xff, 0xc4, 0, 19 + value.len() as u8, class | i as u8]);
            o.bytes(count);
            o.bytes(value);
        }
    }
    let restart = ((middle - y.start) * x.len()) as u16;
    o.bytes(&[0xff, 0xdd, 0, 4, (restart >> 8) as u8, restart as u8]);
    o.bytes(&[0xff, 0xda, 0, 12, 3, 1, 0, 2, 0x11, 3, 0x11, 0, 63, 0]);

    let (head, half) = (o.len, out.len() / 2);
    let (one, two) = out.split_at_mut(half);
    let one = one.get_mut(head..)?;
    let (mut top, mut bottom) = (None, None);
    both(
        &mut || top = Encoder::rows(one, &divisors, picture, wide, y.start..middle, x.clone()),
        &mut || bottom = Encoder::rows(two, &divisors, picture, wide, middle..y.end, x.clone()),
    );
    let (mut at, bottom) = (head + top?, bottom?);
    if middle < y.end {
        out.get_mut(at..at + 2)?.copy_from_slice(&[0xff, 0xd0]);
        at += 2;
        if at > half {
            return None;
        }
        out.copy_within(half..half + bottom, at);
        at += bottom;
    }
    out.get_mut(at..at + 2)?.copy_from_slice(&[0xff, 0xd9]);
    Some(at + 2)
}

/// Brightness and colour stretched from the range of video to 0..255.
static FULL: [(u8, u8); 256] = {
    const fn fit(v: i32, zero: i32, range: i32, to: i32) -> u8 {
        let t = (v - zero) * 255 * 2;
        let r = (if t < 0 { t - range } else { t + range }) / (2 * range) + to;
        if r < 0 { 0 } else if r > 255 { 255 } else { r as u8 }
    }
    let mut t = [(0, 0); 256];
    let mut i = 0;
    while i < 256 {
        t[i] = (fit(i as i32, 16, 219, 0), fit(i as i32, 128, 224, 128));
        i += 1;
    }
    t
};
