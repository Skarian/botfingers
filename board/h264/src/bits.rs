//! Reads bits from a NAL unit whose escape bytes are already removed.

pub struct Bits<'a> {
    data: &'a [u8],
    next: usize, // the byte after the ones in `hold` and `more`
    hold: u32,   // the next 32 bits, first one highest
    more: u32,   // the bits after those, `have` of them
    have: u32,
    end: usize, // in bits
    /// For the coefficients of a block: kept here so that it need not be cleared for each.
    pub level: [i32; 16],
}

/// Removes the 3 from every 0 0 3 in place and returns the new length.
pub fn unescape(d: &mut [u8]) -> usize {
    let (mut from, mut to, mut zeros) = (0, 0, 0);
    while from < d.len() {
        let b = d[from];
        from += 1;
        if zeros >= 2 && b == 3 {
            zeros = 0;
            continue;
        }
        zeros = if b == 0 { zeros + 1 } else { 0 };
        if to + 1 != from {
            d[to] = b;
        }
        to += 1;
    }
    to
}

impl<'a> Bits<'a> {
    pub fn new(data: &'a [u8]) -> Self {
        let last = data.iter().rposition(|&b| b != 0).unwrap_or(0);
        let end = match data.get(last) {
            Some(&b) if b != 0 => last * 8 + 7 - b.trailing_zeros() as usize,
            _ => 0,
        };
        let mut b = Bits { data, next: 0, hold: 0, more: 0, have: 0, end, level: [0; 16] };
        b.hold = b.word();
        b
    }
    #[inline(always)]
    fn word(&mut self) -> u32 {
        let at = self.next;
        self.next += 4;
        if let Some(&[a, b, c, d]) = self.data.get(at..at + 4) {
            u32::from_be_bytes([a, b, c, d])
        } else {
            (0..4).fold(0, |w, i| w << 8 | self.data.get(at + i).copied().unwrap_or(0) as u32)
        }
    }
    /// The next 32 bits, first one highest.
    #[inline(always)]
    pub fn peek(&self) -> u32 {
        self.hold
    }
    /// Passes `n` bits, 1 to 31.
    #[inline(always)]
    pub fn skip(&mut self, n: u32) {
        debug_assert!(n > 0 && n < 32);
        self.hold = self.hold << n | self.more >> (32 - n);
        if n <= self.have {
            self.more <<= n;
            self.have -= n;
        } else {
            let w = self.word();
            let short = n - self.have;
            self.hold |= w >> (32 - short);
            self.more = w << short;
            self.have = 32 - short;
        }
    }
    #[inline(always)]
    pub fn u(&mut self, n: u32) -> u32 {
        if n == 0 {
            return 0;
        }
        let v = self.hold >> (32 - n);
        self.skip(n);
        v
    }
    #[inline(always)]
    pub fn flag(&mut self) -> bool {
        self.u(1) != 0
    }
    #[inline(always)]
    pub fn ue(&mut self) -> u32 {
        let zeros = self.hold.leading_zeros();
        if zeros < 16 {
            let v = self.hold >> (31 - 2 * zeros);
            self.skip(2 * zeros + 1);
            return v - 1;
        }
        if zeros > 24 {
            self.next = self.data.len() + 64; // damaged: at_end and overrun see it
            return u32::MAX;
        }
        self.skip(zeros);
        self.u(zeros + 1) - 1
    }
    #[inline(always)]
    pub fn se(&mut self) -> i32 {
        let v = self.ue();
        if v & 1 != 0 { (v / 2 + 1) as i32 } else { -((v / 2) as i32) }
    }
    fn at(&self) -> usize {
        self.next * 8 - self.have as usize - 32
    }
    pub fn more(&self) -> bool {
        self.at() < self.end
    }
    pub fn overrun(&self) -> bool {
        self.at() > self.end
    }
    /// Skips to a whole byte and takes `out.len()` bytes.
    pub fn bytes(&mut self, out: &mut [u8]) {
        let odd = self.at() % 8;
        if odd != 0 {
            self.skip(8 - odd as u32);
        }
        for o in out {
            *o = self.u(8) as u8;
        }
    }
}
