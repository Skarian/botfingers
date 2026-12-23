//! The denser packing of a stream's numbers (CABAC). Each decision has a context, which learns how likely its two answers
//! are, and then takes a fraction of a bit if the likely one comes.

use crate::bits::Bits;

/// How likely each context's answers are at the start of a slice: for I slices, and for the three choices of P slices.
#[cfg_attr(target_os = "none", link_section = ".cold_data")]
static CONTEXTS: [u8; 4 * COUNT * 2] = *include_bytes!("contexts.bin");
pub const COUNT: usize = 460;
pub type States = [u8; COUNT];

/// Width of the unlikely side, by state and by the two bits after the first of `range`.
#[rustfmt::skip]
static UNLIKELY: [[u8; 4]; 64] = [
    [128, 176, 208, 240], [128, 167, 197, 227], [128, 158, 187, 216], [123, 150, 178, 205], [116, 142, 169, 195], [111, 135, 160, 185], [105, 128, 152, 175], [100, 122, 144, 166],
    [95, 116, 137, 158], [90, 110, 130, 150], [85, 104, 123, 142], [81, 99, 117, 135], [77, 94, 111, 128], [73, 89, 105, 122], [69, 85, 100, 116], [66, 80, 95, 110],
    [62, 76, 90, 104], [59, 72, 86, 99], [56, 69, 81, 94], [53, 65, 77, 89], [51, 62, 73, 85], [48, 59, 69, 80], [46, 56, 66, 76], [43, 53, 63, 72],
    [41, 50, 59, 69], [39, 48, 56, 65], [37, 45, 54, 62], [35, 43, 51, 59], [33, 41, 48, 56], [32, 39, 46, 53], [30, 37, 43, 50], [29, 35, 41, 48],
    [27, 33, 39, 45], [26, 31, 37, 43], [24, 30, 35, 41], [23, 28, 33, 39], [22, 27, 32, 37], [21, 26, 30, 35], [20, 24, 29, 33], [19, 23, 27, 31],
    [18, 22, 26, 30], [17, 21, 25, 28], [16, 20, 23, 27], [15, 19, 22, 25], [14, 18, 21, 24], [14, 17, 20, 23], [13, 16, 19, 22], [12, 15, 18, 21],
    [12, 14, 17, 20], [11, 14, 16, 19], [11, 13, 15, 18], [10, 12, 15, 17], [10, 12, 14, 16], [9, 11, 13, 15], [9, 11, 12, 14], [8, 10, 12, 14],
    [8, 9, 11, 13], [7, 9, 11, 12], [7, 9, 10, 12], [7, 8, 10, 11], [6, 8, 9, 11], [6, 7, 9, 10], [6, 7, 8, 9], [2, 2, 2, 2],
];
/// The state after that side came up.
#[rustfmt::skip]
static AFTER: [u8; 128] = [
    1, 0, 0, 1, 2, 3, 4, 5, 4, 5, 8, 9, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 18, 19, 22, 23, 22, 23, 24, 25,
    26, 27, 26, 27, 30, 31, 30, 31, 32, 33, 32, 33, 36, 37, 36, 37, 38, 39, 38, 39, 42, 43, 42, 43, 44, 45, 44, 45, 46, 47, 48, 49,
    48, 49, 50, 51, 52, 53, 52, 53, 54, 55, 54, 55, 56, 57, 58, 59, 58, 59, 60, 61, 60, 61, 60, 61, 62, 63, 64, 65, 64, 65, 66, 67,
    66, 67, 66, 67, 68, 69, 68, 69, 70, 71, 70, 71, 70, 71, 72, 73, 72, 73, 72, 73, 74, 75, 74, 75, 74, 75, 76, 77, 76, 77, 126, 127,
];
/// Contexts of an 8x8 block: is this coefficient there, and is it the last.
#[rustfmt::skip]
pub static THERE8: [u8; 63] = [
    0, 1, 2, 3, 4, 5, 5, 4, 4, 3, 3, 4, 4, 4, 5, 5, 4, 4, 4, 4, 3, 3, 6, 7, 7, 7, 8, 9, 10, 9, 8, 7,
    7, 6, 11, 12, 13, 11, 6, 7, 8, 9, 14, 10, 9, 8, 6, 11, 12, 13, 11, 6, 9, 14, 10, 9, 11, 12, 13, 11, 14, 10, 12,
];
#[rustfmt::skip]
pub static LAST8: [u8; 63] = [
    0, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
    3, 3, 3, 3, 3, 3, 3, 3, 4, 4, 4, 4, 4, 4, 4, 4, 5, 5, 5, 5, 6, 6, 6, 6, 7, 7, 7, 7, 8, 8, 8,
];
pub struct Dense<'a, 'b> {
    b: &'a mut Bits<'b>,
    states: &'a mut States, // twice how sure, and the likely answer in the lowest bit
    range: u32,             // 9 bits
    value: u32,             // below `range`, in the highest 9 bits; then `have` bits that come next
    have: i32,              // at least 1
    /// The coefficients of a block: places and values.
    pub found: [(u8, i32); 64],
}

impl<'a, 'b> Dense<'a, 'b> {
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    pub fn new(b: &'a mut Bits<'b>, states: &'a mut States, table: usize, qp: i32) -> Self {
        for (s, mn) in states.iter_mut().zip(CONTEXTS[table * COUNT * 2..].chunks_exact(2)) {
            let v = (((mn[0] as i8 as i32 * qp) >> 4) + mn[1] as i8 as i32).clamp(1, 126);
            *s = if v < 64 { (63 - v) * 2 } else { (v - 64) * 2 + 1 } as u8;
        }
        b.to_byte();
        let mut d = Dense { b, states, range: 0, value: 0, have: 0, found: [(0, 0); 64] };
        d.start();
        d
    }
    fn start(&mut self) {
        self.range = 510;
        self.value = self.b.u(16) << 16;
        self.have = 7;
    }
    #[inline(always)]
    fn pass(&mut self, n: u32) {
        self.value <<= n;
        self.have -= n as i32;
        if self.have <= 0 {
            self.value |= self.b.u(16) << (7 - self.have);
            self.have += 16;
        }
    }
    /// The answer to a decision with a context. One copy of it serves all but the inner loops: fast memory is scarce.
    #[inline(never)]
    pub fn ask(&mut self, context: usize) -> bool {
        self.ask_here(context)
    }
    #[inline(always)]
    pub fn ask_here(&mut self, context: usize) -> bool {
        let state = self.states[context];
        let unlikely = UNLIKELY[state as usize >> 1][self.range as usize >> 6 & 3] as u32;
        let range = self.range - unlikely;
        if self.value < range << 23 {
            self.states[context] = state + if state < 124 { 2 } else { 0 };
            self.range = range;
            if range < 256 {
                self.range = range << 1;
                self.pass(1);
            }
            state & 1 != 0
        } else {
            self.value -= range << 23;
            self.states[context] = AFTER[state as usize & 127];
            let n = unlikely.leading_zeros() - 23;
            self.range = unlikely << n;
            self.pass(n);
            state & 1 == 0
        }
    }
    pub fn count(&mut self, context: usize) -> u32 {
        self.ask(context) as u32
    }
    /// A bit with no context: both answers are as likely.
    #[inline(always)]
    pub fn bit(&mut self) -> bool {
        let half = self.range << 22;
        let one = self.value >= half;
        if one {
            self.value -= half;
        }
        self.pass(1);
        one
    }
    /// Whether something ends here: the slice, or the packing before plain pixels.
    pub fn ends(&mut self) -> bool {
        self.range -= 2;
        if self.value >= self.range << 23 {
            return true;
        }
        if self.range < 256 {
            self.range <<= 1;
            self.pass(1);
        }
        false
    }
    /// A number of any size: how many bits it has comes first.
    pub fn number(&mut self, mut bits: u32) -> Option<u32> {
        let mut v = 0;
        while self.bit() {
            v += 1 << bits;
            bits += 1;
            if bits > 20 {
                return None;
            }
        }
        for i in (0..bits).rev() {
            v += (self.bit() as u32) << i;
        }
        Some(v)
    }
    /// After `ends`: plain bytes, and then the packing starts again.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    pub fn plain(&mut self, out: &mut [u8]) {
        // The packing ends with the nine bits in use after seven more. The plain bytes begin at the next whole byte.
        self.value <<= 7;
        self.have -= 7;
        let (mut hold, mut n) = (0, 0);
        if self.have > 0 {
            n = self.have as u32 / 8 * 8;
            hold = (((self.value << 9) as u64) >> (32 - self.have)) as u32;
        } else if self.have < 0 {
            self.b.skip(-self.have as u32);
        }
        self.b.to_byte();
        let taken = (n / 8) as usize;
        for (i, o) in out[..taken].iter_mut().enumerate() {
            *o = (hold >> (n as usize - 8 - i * 8)) as u8;
        }
        self.b.bytes(&mut out[taken..]);
        self.start();
    }
    pub fn overrun(&self) -> bool {
        // It reads ahead, over the bit that ends the data.
        self.b.past_end() > self.have + 16
    }
}
