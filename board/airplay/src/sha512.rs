//! SHA-512 of short data, for the video's key.

const fn is_prime(n: u64) -> bool {
    let mut d = 2;
    while d * d <= n {
        if n % d == 0 {
            return false;
        }
        d += 1;
    }
    true
}

/// The first 64 bits of the fraction of the `root`th root of n.
const fn fraction(n: u64, root: u32) -> u64 {
    // The largest r with r^root <= n * 2^(64 * root), bit by bit. r has up to 69 bits, its cube 207.
    let mut r = 0u128;
    let mut bit = 69;
    while bit > 0 {
        bit -= 1;
        let t = r | 1 << bit;
        if below(t, root, n) {
            r = t;
        }
    }
    r as u64
}
/// t^root <= n * 2^(64 * root), with numbers of 32-bit digits.
const fn below(t: u128, root: u32, n: u64) -> bool {
    let mut p = [0u64; 12];
    p[0] = 1;
    let mut k = 0;
    while k < root {
        let mut out = [0u64; 12];
        let mut i = 0;
        while i < 9 {
            let mut carry = 0;
            let mut j = 0;
            while j < 3 {
                let v = out[i + j] + p[i] * (t >> (32 * j) & 0xffff_ffff) as u64 + carry;
                out[i + j] = v & 0xffff_ffff;
                carry = v >> 32;
                j += 1;
            }
            out[i + 3] += carry;
            i += 1;
        }
        p = out;
        k += 1;
    }
    let at = 2 * root as usize;
    let high = p[at] | p[at + 1] << 32;
    let mut low = 0;
    let mut i = 0;
    while i < at {
        low |= p[i];
        i += 1;
    }
    high < n || high == n && low == 0
}

/// The roots of the first primes: 80 cube roots, then 8 square roots.
static NUMBERS: ([u64; 80], [u64; 8]) = {
    let (mut k, mut h) = ([0; 80], [0; 8]);
    let (mut n, mut found) = (2, 0);
    while found < 80 {
        if is_prime(n) {
            k[found] = fraction(n, 3);
            if found < 8 {
                h[found] = fraction(n, 2);
            }
            found += 1;
        }
        n += 1;
    }
    (k, h)
};

/// Of all parts together, which are at most 111 bytes.
pub fn sha512(parts: &[&[u8]]) -> [u8; 64] {
    let mut block = [0; 128];
    let mut n = 0;
    for p in parts {
        block[n..n + p.len()].copy_from_slice(p);
        n += p.len();
    }
    block[n] = 0x80;
    assert!(n < 112);
    block[120..].copy_from_slice(&(n as u64 * 8).to_be_bytes());

    let mut w = [0u64; 16];
    for (w, b) in w.iter_mut().zip(block.chunks_exact(8)) {
        *w = b.iter().fold(0, |v, b| v << 8 | *b as u64);
    }
    let mut s = NUMBERS.1;
    for i in 0..80 {
        let [a, b, c, d, e, f, g, h] = s;
        let mix = |v: u64, x, y, z| v.rotate_right(x) ^ v.rotate_right(y) ^ v.rotate_right(z);
        let t = h.wrapping_add(mix(e, 14, 18, 41)).wrapping_add(e & f ^ !e & g).wrapping_add(NUMBERS.0[i]).wrapping_add(w[i % 16]);
        let u = mix(a, 28, 34, 39).wrapping_add(a & b ^ a & c ^ b & c);
        s = [t.wrapping_add(u), a, b, c, d.wrapping_add(t), e, f, g];
        let (x, y) = (w[(i + 1) % 16], w[(i + 14) % 16]);
        w[i % 16] = w[i % 16]
            .wrapping_add(x.rotate_right(1) ^ x.rotate_right(8) ^ x >> 7)
            .wrapping_add(w[(i + 9) % 16])
            .wrapping_add(y.rotate_right(19) ^ y.rotate_right(61) ^ y >> 6);
    }
    let mut out = [0; 64];
    for (i, o) in out.chunks_exact_mut(8).enumerate() {
        o.copy_from_slice(&s[i].wrapping_add(NUMBERS.1[i]).to_be_bytes());
    }
    out
}
