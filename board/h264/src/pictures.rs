//! The last picture and the one being made. A screen mostly stands still, so a macroblock that does not
//! change must cost nothing, not even a copy: memory for whole pictures is slow. So each macroblock has
//! two places of its own. One holds it as it was in the last picture; it goes to the other when it changes.

use crate::MAX_BLOCKS;

/// The pixels of a macroblock: 16 rows of 16 Y, 8 rows of 8 U, then the same of V.
pub const BLOCK: usize = 384;
/// Where Y, U and V begin in it.
pub const PLANE: [usize; 3] = [0, 256, 320];

/// For each macroblock: which of its places has the last picture's, and whether it is new in the current one.
#[repr(align(4))]
pub struct Places(pub [u8; MAX_BLOCKS]);
const SECOND: u8 = 1;
const NEW: u8 = 2;

pub struct Pictures<'a> {
    pub mem: [&'a mut [u8]; 2],
    pub places: &'a mut Places,
    pub wide: usize,
    pub high: usize,
}

impl Pictures<'_> {
    /// Both places must begin on a word boundary: the inner loops copy words.
    pub fn check(&self) {
        let total = self.wide * self.high;
        assert!(total <= MAX_BLOCKS && self.mem.iter().all(|m| m.len() >= total * BLOCK && m.as_ptr() as usize & 3 == 0));
    }
    #[inline(always)]
    fn at(&self, place: u8, at: usize) -> &[u8; BLOCK] {
        self.mem[(place & SECOND) as usize][at * BLOCK..][..BLOCK].try_into().unwrap()
    }
    /// A macroblock of the last picture.
    #[inline(always)]
    pub fn last(&self, at: usize) -> &[u8; BLOCK] {
        self.at(self.places.0[at], at)
    }
    /// The same of the picture in the making, as far as that has come.
    #[inline(always)]
    pub fn current(&self, at: usize) -> &[u8; BLOCK] {
        let p = self.places.0[at];
        self.at(p ^ p >> 1, at)
    }
    /// The place for all new pixels of a macroblock.
    #[inline(always)]
    pub fn renew(&mut self, at: usize) -> &mut [u8; BLOCK] {
        let p = &mut self.places.0[at];
        *p |= NEW;
        let m = &mut self.mem[(!*p & SECOND) as usize];
        (&mut m[at * BLOCK..][..BLOCK]).try_into().unwrap()
    }
    /// The current macroblock, to change some of its pixels.
    #[inline(always)]
    pub fn change(&mut self, at: usize) -> &mut [u8; BLOCK] {
        if self.places.0[at] & NEW == 0 {
            let now = self.last(at).as_ptr() as *const [u32; BLOCK / 4];
            // SAFETY: the two places are apart, and both on a word boundary (see check).
            unsafe { *(self.renew(at).as_mut_ptr() as *mut [u32; BLOCK / 4]) = *now };
        }
        self.renew(at)
    }

    /// How many macroblocks are new in the current picture.
    pub fn new_blocks(&self) -> usize {
        self.places.0[..self.wide * self.high].iter().filter(|p| **p & NEW != 0).count()
    }
    /// The current picture is finished and becomes the last one.
    pub fn keep(&mut self) {
        self.places.0.iter_mut().for_each(|p| *p = (*p ^ *p >> 1) & SECOND);
    }
    /// The current picture is not to be built on: back to the last one.
    pub fn drop(&mut self) {
        self.places.0.iter_mut().for_each(|p| *p &= SECOND);
    }
}

/// A finished picture.
#[derive(Clone, Copy)]
pub struct Shown<'a, 'b> {
    pub(crate) p: &'b Pictures<'a>,
    /// In macroblocks.
    pub wide: usize,
    pub high: usize,
}
impl<'b> Shown<'_, 'b> {
    /// A macroblock, counted from the top left: 16 rows of 16 pixels Y, then 8 rows of 8 pixels U, then the same of V.
    #[inline(always)]
    pub fn block(&self, at: usize) -> &'b [u8; BLOCK] {
        self.p.current(at)
    }
}
