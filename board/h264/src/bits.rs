//! Reads bits from a NAL unit whose escape bytes are already removed.

pub struct Bits<'a> {
    data: &'a [u8],
    next: usize,
    hold: u32, // the next bits, first one highest
    have: u32, // how many of them are real: at least 25 after every call
    end: usize,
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
        let mut b = Bits { data, next: 0, hold: 0, have: 0, end };
        b.fill();
        b
    }
    #[inline(always)]
    fn fill(&mut self) {
        while self.have <= 24 {
            let b = if self.next < self.data.len() { self.data[self.next] } else { 0 };
            self.hold |= (b as u32) << (24 - self.have);
            self.have += 8;
            self.next += 1;
        }
    }
    /// The next 25 bits or more, first one highest.
    #[inline(always)]
    pub fn peek(&self) -> u32 {
        self.hold
    }
    #[inline(always)]
    pub fn skip(&mut self, n: u32) {
        debug_assert!(n <= 25);
        self.hold <<= n;
        self.have -= n;
        self.fill();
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
        if zeros <= 12 {
            let v = self.hold >> (31 - 2 * zeros);
            self.skip(2 * zeros + 1);
            return v - 1;
        }
        if zeros > 20 {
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
        self.next * 8 - self.have as usize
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
