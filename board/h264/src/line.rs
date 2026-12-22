//! What the two halves of the decoder share. One processor reads the stream and notes for every
//! macroblock what is to be done (reader.rs); the other makes the pixels (painter.rs). Between them the
//! notes, called jobs, go through a small ring in fast memory.

use crate::MAX_BLOCKS;
use core::cell::UnsafeCell;
use core::mem::size_of;
use core::sync::atomic::{AtomicBool, AtomicU8, AtomicUsize, Ordering::*};

/// Two processors that work together.
pub trait Team: Sync {
    /// Runs `other` on another processor and `here` on this one, both at the same time, until both are done.
    fn both(&self, other: &mut (dyn FnMut() + Send), here: &mut (dyn FnMut() + Send));
}

pub type Mv = [i16; 2];

/// Small arrays on a word boundary, so that they are set and copied as words.
#[derive(Clone, Copy)]
#[repr(align(4))]
pub struct Words<T>(pub T);

/// One byte per macroblock, not 0 where the two pictures differ. The painter writes only where the reader
/// has already been in this picture, so neither has to wait for the other. The same goes for the pixels.
pub struct Stale(pub [AtomicU8; MAX_BLOCKS]);
impl Stale {
    #[inline(always)]
    pub fn get(&self, at: usize) -> bool {
        self.0[at].load(Relaxed) != 0
    }
    #[inline(always)]
    pub fn set(&self, at: usize, v: bool) {
        self.0[at].store(v as u8, Relaxed);
    }
}

/// How strongly to smooth each quarter of each edge: upright ones from the left, then level ones from
/// the top. `qp` is the quality of the neighbours on the left and above.
#[derive(Clone, Copy)]
#[repr(C, align(4))]
pub struct Edges {
    pub strength: [[[u8; 4]; 4]; 2],
    pub qp: [i32; 2],
}
impl Edges {
    pub const NONE: Edges = Edges { strength: [[[0; 4]; 4]; 2], qp: [0; 2] };
    pub fn any(&self) -> bool {
        self.strength != [[[0; 4]; 4]; 2]
    }
}

#[derive(Clone, Copy, PartialEq, Eq)]
#[repr(u8)]
pub enum Kind {
    /// The same as in the last picture, only to be smoothed.
    Still,
    Moved,
    /// Predicted from its neighbours in blocks of 4x4 or 8x8.
    Small,
    /// Predicted from its neighbours as a whole.
    Large,
    /// Plain pixels.
    Raw,
}

/// Neighbours that may be used for prediction: left, above, above right, above left. The same bits four
/// higher say that one is as in the last picture, where its pixels are then to be found.
pub const LEFT: u8 = 1;
pub const ABOVE: u8 = 2;
pub const RIGHT: u8 = 4;
pub const CORNER: u8 = 8;

/// The most numbers a macroblock can have: coefficients, and the first ones of blocks that send those apart.
pub const MOST: usize = 256 + 16 + 8 + 120;

/// What is to be done for a macroblock.
#[repr(C)]
pub struct Head {
    pub kind: Kind,
    pub near: u8,
    pub at: u16,
    pub len: u16,    // numbers used
    pub filled: u16, // which 4x4 blocks have coefficients
    pub qp: u8,
    pub eights: bool, // 8x8 transform
    pub mode: u8,     // of a Large one
    pub mode_c: u8,
    pub level: u8, // colour has: 0 nothing, 1 only DC coefficients, 2 all
    pub dc: bool,  // a Large one's DC coefficients come first
    pub parts: u16,
    pub count: Words<[u8; 16]>, // coefficients in each block
    pub count_c: Words<[[u8; 4]; 2]>,
    pub modes: Words<[i8; 16]>,
    pub part: Words<[u8; 16]>, // column, row, width - 1 and height - 1 in 4x4 blocks, two bits each
    pub mv: Words<[Mv; 16]>,
    pub edges: Edges,
}

/// Coefficients are in the order of the stream, block by block, already scaled: the value in the upper
/// 24 bits, its place in the block below.
#[repr(C)]
pub struct Job {
    pub h: Head,
    pub d: [u32; MOST],
}
const HEAD: usize = size_of::<Head>() / 4;
const JOB: usize = size_of::<Job>() / 4;
const LINE: usize = 2048;

/// The ring, 8 KB.
pub struct Line {
    mem: UnsafeCell<[u32; LINE]>,
    put: AtomicUsize, // where the next job goes; those from `got` to here wait
    got: AtomicUsize,
    done: AtomicBool,
}
// SAFETY: one thread writes and one reads, and `put` and `got` keep them apart.
unsafe impl Sync for Line {}

impl Line {
    pub const fn new() -> Self {
        Line { mem: UnsafeCell::new([0; LINE]), put: AtomicUsize::new(0), got: AtomicUsize::new(0), done: AtomicBool::new(false) }
    }
    /// Empties it, and gives the end that writes and the one that reads.
    pub fn open(&mut self) -> (Writer<'_>, Jobs<'_>) {
        *self.put.get_mut() = 0;
        *self.got.get_mut() = 0;
        *self.done.get_mut() = false;
        (Writer { line: self, at: 0 }, Jobs { line: self, at: 0 })
    }
    /// Where the job after one with `len` numbers goes: there is always room for the largest.
    #[inline(always)]
    fn after(at: usize, len: usize) -> usize {
        let next = at + HEAD + len;
        if next + JOB > LINE { 0 } else { next }
    }
}

pub struct Writer<'a> {
    line: &'a Line,
    at: usize,
}
impl Writer<'_> {
    #[inline(always)]
    fn wait(&self, ready: impl Fn(usize) -> bool) {
        while !ready(self.line.got.load(Acquire)) {
            core::hint::spin_loop();
        }
    }
    /// Room for the next job. What is in it is left from an earlier one.
    #[inline(always)]
    pub fn room(&mut self) -> *mut Job {
        let at = self.at;
        self.wait(|got| got <= at || got - at > JOB);
        // SAFETY: `after` leaves room for a whole job before the end.
        unsafe { (self.line.mem.get() as *mut u32).add(at) as *mut Job }
    }
    /// Passes on the job in the room, with `len` numbers.
    #[inline(always)]
    pub fn send(&mut self, len: usize) {
        let next = Line::after(self.at, len);
        self.wait(|got| got != next); // or it would look empty
        self.at = next;
        self.line.put.store(next, Release);
    }
}
impl Drop for Writer<'_> {
    fn drop(&mut self) {
        self.line.done.store(true, Release);
    }
}

pub struct Jobs<'a> {
    line: &'a Line,
    at: usize,
}
impl Jobs<'_> {
    /// Calls `each` for every job until the writer is gone.
    #[inline(always)]
    pub fn each(&mut self, mut each: impl FnMut(&Head, &[u32])) {
        loop {
            let done = self.line.done.load(Acquire);
            if self.line.put.load(Acquire) == self.at {
                if done {
                    return;
                }
                core::hint::spin_loop();
                continue;
            }
            // SAFETY: the writer has finished this job and does not touch it until `got` moves on.
            let (h, d) = unsafe {
                let p = (self.line.mem.get() as *const u32).add(self.at);
                let h = &*(p as *const Head);
                (h, core::slice::from_raw_parts(p.add(HEAD), h.len as usize))
            };
            each(h, d);
            self.at = Line::after(self.at, h.len as usize);
            self.line.got.store(self.at, Release);
        }
    }
}
