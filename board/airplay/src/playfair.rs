//! Unwraps the key of a mirroring session. An iPad sends it wrapped with FairPlay, and this is the only way it offers to an
//! AirPlay receiver of this kind. Ported from playfair by EstebanKubata, as it is in UxPlay (lib/playfair). tables.bin holds its tables.

use crate::garble::{garble, W};

static TABLES: &[u8; 101560] = include_bytes!("tables.bin");
// Where each one begins.
const KEY_BOX: usize = 0;
const MESSAGE_BOX: usize = 10240;
const LAST_BOX: usize = 47104;
const ROUND_BOX: usize = 51200;
const MESSAGE_LAST: usize = 88064;
const MESSAGE_KEY: usize = 92160;
const MESSAGE_IV: usize = 92736;
const MIX: [usize; 4] = [95872, 94848, 93824, 92800];
const MESSAGE_MIX: usize = 96896;
const REPLY: usize = 100992;

type Block = [u8; 16];
const Z: Block = [0x1a, 0x64, 0xf9, 0x60, 0x6c, 0xe3, 0x01, 0xa9, 0x54, 0x48, 0x1b, 0xd4, 0xab, 0x81, 0xfc, 0xc6];
const X: Block = [0x8e, 0xba, 0x07, 0xcc, 0xb6, 0x5a, 0xf6, 0x20, 0x33, 0xcf, 0xf8, 0x42, 0xe5, 0xd5, 0x5a, 0x7d];
const T: Block = [0xd0, 0x04, 0xa9, 0x61, 0x6b, 0xa4, 0x00, 0x87, 0x68, 0x8b, 0x5f, 0x15, 0x15, 0x35, 0xd9, 0xa9];
const FIRST_KEY: Block = [0xdc, 0xdc, 0xf3, 0xb9, 0x0b, 0x74, 0xdc, 0xfb, 0x86, 0x7f, 0xf7, 0x60, 0x16, 0x72, 0x90, 0x51];

fn byte(at: usize) -> u8 {
    TABLES[at]
}
fn word(table: usize, i: usize) -> u32 {
    let at = table + i * 4;
    u32::from_le_bytes([byte(at), byte(at + 1), byte(at + 2), byte(at + 3)])
}
fn xor(a: &[u8], b: &[u8]) -> Block {
    core::array::from_fn(|i| a[i] ^ b[i])
}
/// Every byte of a block goes to another place, through a table of its own.
fn shuffle(b: &Block, table: impl Fn(usize) -> usize) -> Block {
    const FROM: [usize; 16] = [0, 13, 10, 7, 4, 1, 14, 11, 8, 5, 2, 15, 12, 9, 6, 3];
    core::array::from_fn(|i| byte(table(i) + b[FROM[i]] as usize))
}
fn words(b: &Block) -> [u32; 4] {
    core::array::from_fn(|i| u32::from_le_bytes([b[i * 4], b[i * 4 + 1], b[i * 4 + 2], b[i * 4 + 3]]))
}
fn bytes(w: [u32; 4]) -> Block {
    core::array::from_fn(|i| w[i / 4].to_le_bytes()[i % 4])
}

type Schedule = [Block; 11];
fn schedule(key: &Block) -> Schedule {
    const ROUND: [u8; 11] = [0x01, 0x02, 0x04, 0x08, 0x10, 0x20, 0x40, 0x80, 0x1b, 0x36, 0x6c];
    let mut k = xor(key, &T);
    let mut n = 0;
    ROUND.map(|round| {
        let mut out = words(&k);
        for (i, from) in [13, 14, 15, 12].into_iter().enumerate() {
            k[i] ^= byte(KEY_BOX + (31 * n % 40) * 256 + k[from] as usize);
            n += 1;
        }
        k[0] ^= round;
        let mut w = words(&k);
        for i in 1..4 {
            out[i] = w[i];
            w[i] ^= w[i - 1];
        }
        k = bytes(w);
        bytes(out)
    })
}

/// Decrypts a block.
fn cycle(block: &Block, keys: &Schedule) -> Block {
    let mut b = shuffle(&xor(block, &keys[10]), |i| LAST_BOX + i * 5 % 16 * 256);
    for round in (0..9).rev() {
        b = xor(&b, &keys[round + 1]);
        let mixed = core::array::from_fn(|w| (0..4).fold(0, |v, i| v ^ word(MIX[i], b[w * 4 + i] as usize)));
        b = shuffle(&bytes(mixed), |i| ROUND_BOX + 71 * (round * 16 + i) % 144 * 256);
    }
    xor(&b, &keys[0])
}

/// The sender's 128 bytes in its last handshake message.
fn open_message(message: &[u8; 164]) -> [u8; 128] {
    let mode = message[12] as usize & 3;
    let mut out = [0; 128];
    for (i, out) in out.chunks_exact_mut(16).enumerate() {
        let mut b: Block = core::array::from_fn(|j| message[16 + i * 16 + j]);
        for round in (0..9).rev() {
            b = shuffle(&b, |i| MESSAGE_BOX + 97 * (round * 16 + i) % 144 * 256);
            b = core::array::from_fn(|i| b[i] ^ byte(MESSAGE_KEY + mode * 144 + round * 16 + i));
            b = bytes(core::array::from_fn(|w| (0..4).fold(0, |v, i| v ^ word(MESSAGE_MIX, i * 256 + b[w * 4 + i] as usize))));
        }
        b = shuffle(&b, |i| MESSAGE_LAST + i * 256);
        let before: Block = if i > 0 { core::array::from_fn(|j| message[i * 16 + j]) } else { core::array::from_fn(|j| byte(MESSAGE_IV + mode * 16 + j)) };
        out.copy_from_slice(&xor(&b, &before));
    }
    out
}

/// MD5, but the data is shuffled halfway.
fn odd_md5(data: &[u8], key: &Block) -> [u32; 4] {
    const SHIFT: [[u32; 4]; 4] = [[7, 12, 17, 22], [5, 9, 14, 20], [4, 11, 16, 23], [6, 10, 15, 21]];
    let mut m: [u32; 16] = core::array::from_fn(|i| u32::from_be_bytes([data[i * 4], data[i * 4 + 1], data[i * 4 + 2], data[i * 4 + 3]]));
    let k = words(key);
    let [mut a, mut b, mut c, mut d] = k;
    for (i, sine) in SINES.into_iter().enumerate() {
        let (j, f) = match i / 16 {
            0 => (i, b & c | !b & d),
            1 => (5 * i + 1, b & d | c & !d),
            2 => (3 * i + 5, b ^ c ^ d),
            _ => (7 * i, c ^ (b | !d)),
        };
        let z = a.wrapping_add(m[j % 16]).wrapping_add(sine).wrapping_add(f).rotate_left(SHIFT[i / 16][i % 4]);
        (a, d, c, b) = (d, c, b, z.wrapping_add(b));
        if i == 31 {
            let at = |v: u32, n: u32| (v >> (n * 4) & 15) as usize;
            m.swap(at(a, 0), at(b, 0));
            m.swap(at(c, 0), at(d, 0));
            for n in 1..4 {
                m.swap(at(a, n), at(b, n));
            }
        }
    }
    [k[0].wrapping_add(a), k[1].wrapping_add(b), k[2].wrapping_add(c), k[3].wrapping_add(d)]
}
#[rustfmt::skip]
const SINES: [u32; 64] = [
    0xd76aa478, 0xe8c7b756, 0x242070db, 0xc1bdceee, 0xf57c0faf, 0x4787c62a, 0xa8304613, 0xfd469501, 0x698098d8, 0x8b44f7af, 0xffff5bb1, 0x895cd7be, 0x6b901122, 0xfd987193, 0xa679438e, 0x49b40821,
    0xf61e2562, 0xc040b340, 0x265e5a51, 0xe9b6c7aa, 0xd62f105d, 0x02441453, 0xd8a1e681, 0xe7d3fbc8, 0x21e1cde6, 0xc33707d6, 0xf4d50d87, 0x455a14ed, 0xa9e3e905, 0xfcefa3f8, 0x676f02d9, 0x8d2a4c8a,
    0xfffa3942, 0x8771f681, 0x6d9d6122, 0xfde5380c, 0xa4beea44, 0x4bdecfa9, 0xf6bb4b60, 0xbebfbc70, 0x289b7ec6, 0xeaa127fa, 0xd4ef3085, 0x04881d05, 0xd9d4d039, 0xe6db99e5, 0x1fa27cf8, 0xc4ac5665,
    0xf4292244, 0x432aff97, 0xab9423a7, 0xfc93a039, 0x655b59c3, 0x8f0ccc92, 0xffeff47d, 0x85845dd1, 0x6fa87e4f, 0xfe2ce6e0, 0xa3014314, 0x4e0811a1, 0xf7537e82, 0xbd3af235, 0x2ad7d2bb, 0xeb86d391,
];

fn odd_hash(data: &[u8]) -> Block {
    const B0: [u8; 20] = [0x96, 0x5f, 0xc6, 0x53, 0xf8, 0x46, 0xcc, 0x18, 0xdf, 0xbe, 0xb2, 0xf8, 0x38, 0xd7, 0xec, 0x22, 0x03, 0xd1, 0x20, 0x8f];
    #[rustfmt::skip]
    const B2: [u8; 35] = [
        0x43, 0x54, 0x62, 0x7a, 0x18, 0xc3, 0xd6, 0xb3, 0x9a, 0x56, 0xf6, 0x1c, 0x14, 0x3f, 0x0c, 0x1d, 0x3b, 0x36,
        0x83, 0xb1, 0x39, 0x51, 0x4a, 0xaa, 0x09, 0x3e, 0xfe, 0x44, 0xaf, 0xde, 0xc3, 0x20, 0x9d, 0x42, 0x3a,
    ];
    const B4: [u8; 21] = [0xed, 0x25, 0xd1, 0xbb, 0xbc, 0x27, 0x9f, 0x02, 0xa2, 0xa9, 0x11, 0x00, 0x0c, 0xb3, 0x52, 0xc0, 0xbd, 0xe3, 0x1b, 0x49, 0xc7];
    let mut b1: [u8; 210] = core::array::from_fn(|i| data[i % 64 ^ 3]); // each word backwards
    // The C code takes a negative number as a large one, and 2^32 % 210 is 46.
    let before = |i: usize, n: usize| if i >= n { (i - n) % 210 } else { ((1u64 << 32) as usize + i - n) % 210 };
    for i in 0..840 {
        let (x, y, z, w) = (b1[before(i, 155)], b1[before(i, 57)], b1[before(i, 13)], b1[i % 210]);
        b1[i % 210] = y.rotate_left(5).wrapping_add(z.rotate_left(3) ^ w).wrapping_sub(x.rotate_left(7));
    }
    let (mut b0, mut b1, mut b2, mut b3) = (B0.map(wide), b1.map(wide), B2.map(wide), [W(0); 132]);
    garble(&mut b0, &mut b1, &mut b2, &mut b3, &B4.map(wide));
    let mut out = [0xe1u8; 16];
    for (i, at) in [18, 22, 23, 0, 5, 19, 32, 31, 10, 21, 30].into_iter().enumerate() {
        out[i] = out[i].wrapping_add(b3[at * 4].0 as u8);
    }
    out[3] = 0x3d;
    for b in [&b0[..], &b2[..], &b1[..]] {
        b.iter().enumerate().for_each(|(i, v)| out[i % 16] ^= v.0 as u8);
    }
    for _ in 0..16 {
        for i in 0..16 {
            out[i] ^= out[(i + 9) % 16].rotate_left(1) ^ out[(i + 11) % 16].rotate_left(6) ^ out[(i + 15) % 16].rotate_left(5);
        }
    }
    out
}
fn wide(v: u8) -> W {
    W(v as u32)
}

fn session_key(message: &[u8; 164]) -> Block {
    const BEFORE: [u8; 17] = [0xfa, 0x9c, 0xad, 0x4d, 0x4b, 0x68, 0x26, 0x8c, 0x7f, 0xf3, 0x88, 0x99, 0xde, 0x92, 0x2e, 0x95, 0x1e];
    #[rustfmt::skip]
    const SAP: [u8; 128] = [
        0x00, 0x01, 0xcc, 0x34, 0x2a, 0x5e, 0x5b, 0x1a, 0x67, 0x73, 0xc2, 0x0e, 0x21, 0xb8, 0x22, 0x4d,
        0xf8, 0x62, 0x48, 0x18, 0x64, 0xef, 0x81, 0x0a, 0xae, 0x2e, 0x37, 0x03, 0xc8, 0x81, 0x9c, 0x23,
        0x53, 0x9d, 0xe5, 0xf5, 0xd7, 0x49, 0xbc, 0x5b, 0x7a, 0x26, 0x6c, 0x49, 0x62, 0x83, 0xce, 0x7f,
        0x03, 0x93, 0x7a, 0xe1, 0xf6, 0x16, 0xde, 0x0c, 0x15, 0xff, 0x33, 0x8c, 0xca, 0xff, 0xb0, 0x9e,
        0xaa, 0xbb, 0xe4, 0x0f, 0x5d, 0x5f, 0x55, 0x8f, 0xb9, 0x7f, 0x17, 0x31, 0xf8, 0xf7, 0xda, 0x60,
        0xa0, 0xec, 0x65, 0x79, 0xc3, 0x3e, 0xa9, 0x83, 0x12, 0xc3, 0xb6, 0x71, 0x35, 0xa6, 0x69, 0x4f,
        0xf8, 0x23, 0x05, 0xd9, 0xba, 0x5c, 0x61, 0x5f, 0xa2, 0x54, 0xd2, 0xb1, 0x83, 0x45, 0x83, 0xce,
        0xe4, 0x2d, 0x44, 0x26, 0xc8, 0x35, 0xa7, 0xa5, 0xf6, 0xc8, 0x42, 0x1c, 0x0d, 0xa3, 0xf1, 0xc7,
    ];
    const AFTER: [u8; 18] = [0xec, 0x4e, 0x27, 0x5e, 0xfd, 0xf2, 0xe8, 0x30, 0x97, 0xae, 0x70, 0xfb, 0xe0, 0x00, 0x3f, 0x1c, 0x39, 0x80];
    let mut all = [0; 320];
    all[..17].copy_from_slice(&BEFORE);
    all[17..145].copy_from_slice(&open_message(message));
    all[145..273].copy_from_slice(&SAP);
    all[273..291].copy_from_slice(&AFTER);
    all[312..314].copy_from_slice(&[0x10, 0x09]);
    let mut key = FIRST_KEY;
    for part in all.chunks_exact(64) {
        let (a, b) = (odd_md5(part, &key), words(&odd_hash(part)));
        key = bytes(core::array::from_fn(|i| a[i].wrapping_add(b[i])));
    }
    core::array::from_fn(|i| key[i ^ 3] ^ 121)
}

/// The key that the 72 bytes `wrapped` hold, with the last message of the handshake.
pub fn unwrap(message: &[u8; 164], wrapped: &[u8; 72]) -> Block {
    let b = cycle(&xor(&wrapped[56..], &Z), &schedule(&session_key(message)));
    xor(&xor(&b, &wrapped[16..32]), &xor(&X, &Z))
}

/// The answers to the two messages of the handshake.
pub fn answer_first(message: &[u8]) -> Option<&'static [u8]> {
    let mode = *message.get(14)? as usize;
    (message.len() == 16 && message[4] == 3 && mode < 4).then(|| &TABLES[REPLY + mode * 142..][..142])
}
pub fn answer_second(message: &[u8; 164]) -> Option<[u8; 32]> {
    const HEAD: [u8; 12] = [b'F', b'P', b'L', b'Y', 3, 1, 4, 0, 0, 0, 0, 20];
    (message[4] == 3 && message[12] < 4).then(|| core::array::from_fn(|i| if i < 12 { HEAD[i] } else { message[132 + i] }))
}
