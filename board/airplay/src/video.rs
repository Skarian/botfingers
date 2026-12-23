//! The video: packets over a TCP connection of their own, each with a header of 128 bytes. The pictures are encrypted with one
//! long key stream, and have lengths where a decoder expects start codes.

pub const HEADER: usize = 128;
/// How far a sender may go on in the key stream without sending: it does so when it drops pictures that it has encrypted.
const SKIP: u64 = 512 * 1024;

/// AES-128 in counter mode.
pub trait Cipher {
    /// Starts with the block of this counter, and counts on.
    fn apply(&mut self, counter: &[u8; 16], data: &mut [u8]);
}

#[derive(Debug, PartialEq)]
pub enum Got {
    More,
    /// The first bytes of the room now hold a picture, with start codes, and what a decoder must know before it if that is new.
    Picture(usize),
    /// It cannot be decrypted. The next one may.
    Lost,
    /// This is not a video, or its pictures are too large.
    Broken,
}

/// Where the next bytes go.
pub enum Want<'a> {
    Here(&'a mut [u8]),
    /// So far into the room for the picture, and so many.
    Room(usize, usize),
}

pub struct Video {
    first: [u8; 16], // the counter that the key stream begins with
    at: u64,         // how much of it is used
    head: [u8; HEADER],
    size: usize, // of the packet's body; it follows when the head is whole
    have: usize, // of the head or the body
    in_body: bool,
    small: [u8; 512],
    sets: [u8; 256], // the parameter sets for the next picture
    sets_len: usize,
    /// How often the sender went on in the key stream without sending.
    pub skips: u32,
    /// When the sender took the last whole picture, by its own clock: seconds, and 32 bits of a fraction.
    pub taken: u64,
}

const CODE: [u8; 4] = [0, 0, 0, 1];
const PICTURE: u8 = 0;
const SETS: u8 = 1;

impl Video {
    pub const fn new(first: [u8; 16]) -> Self {
        Video { first, at: 0, head: [0; HEADER], size: 0, have: 0, in_body: false, small: [0; 512], sets: [0; 256], sets_len: 0, skips: 0, taken: 0 }
    }

    pub fn want(&mut self) -> Want<'_> {
        if !self.in_body {
            return Want::Here(&mut self.head[self.have..]);
        }
        let left = self.size - self.have;
        match self.head[4] {
            PICTURE => Want::Room(self.sets_len + self.have, left),
            // Parameter sets are kept; the rest are reports for nobody.
            SETS => Want::Here(&mut self.small[self.have..self.size]),
            _ => Want::Here(&mut self.small[..left.min(512)]),
        }
    }

    /// `n` of the wanted bytes have come. `room` is where the picture is.
    pub fn got(&mut self, n: usize, cipher: &mut impl Cipher, room: &mut [u8]) -> Got {
        self.have += n;
        if !self.in_body {
            if self.have < HEADER {
                return Got::More;
            }
            self.size = u32::from_le_bytes([self.head[0], self.head[1], self.head[2], self.head[3]]) as usize;
            if self.size > 1 << 24 || self.head[4] == SETS && self.size > self.small.len() {
                return Got::Broken;
            }
            self.have = 0;
            self.in_body = true;
        }
        if self.have < self.size {
            return Got::More;
        }
        (self.have, self.in_body) = (0, false);
        match self.head[4] {
            PICTURE if self.size > 0 => {
                let len = self.sets_len + self.size;
                let Some(room) = room.get_mut(..len) else { return Got::Broken };
                room[..self.sets_len].copy_from_slice(&self.sets[..self.sets_len]);
                if !self.decrypt(cipher, &mut room[self.sets_len..]) {
                    return Got::Lost;
                }
                self.sets_len = 0;
                self.taken = u64::from_le_bytes(core::array::from_fn(|i| self.head[8 + i]));
                Got::Picture(len)
            }
            SETS => {
                _ = self.keep_sets();
                Got::More
            }
            _ => Got::More,
        }
    }

    /// In: 6 bytes, a length and the sequence's set, a byte, a length and the pictures' set.
    fn keep_sets(&mut self) -> Option<()> {
        let d = &self.small[..self.size];
        let part = |at: usize| d.get(at + 2..at + 2 + (*d.get(at)? as usize) * 256 + *d.get(at + 1)? as usize);
        let one = part(6)?;
        let two = part(9 + one.len())?;
        let mut n = 0;
        for p in [&CODE, one, &CODE, two] {
            self.sets.get_mut(n..n + p.len())?.copy_from_slice(p);
            n += p.len();
        }
        self.sets_len = n;
        Some(())
    }

    /// Decrypts `d`, which begins `at` bytes into the key stream.
    fn stream(&self, cipher: &mut impl Cipher, at: u64, d: &mut [u8]) {
        let counter = |block: u64| u128::from_be_bytes(self.first).wrapping_add(block as u128).to_be_bytes();
        let (block, skip) = (at / 16, at as usize % 16);
        let mut rest = d;
        if skip > 0 {
            let mut key = [0; 16];
            cipher.apply(&counter(block), &mut key);
            let (start, r) = rest.split_at_mut(rest.len().min(16 - skip));
            start.iter_mut().zip(&key[skip..]).for_each(|(d, k)| *d ^= k);
            rest = r;
        }
        if !rest.is_empty() {
            cipher.apply(&counter(block + (skip > 0) as u64), rest);
        }
    }

    /// Whether `d` is whole units, each after its length, if it begins `at` bytes into the key stream.
    fn fits(&self, cipher: &mut impl Cipher, at: u64, d: &[u8]) -> bool {
        let mut i = 0;
        while i < d.len() {
            let Some(head) = d.get(i..i + 5) else { return false };
            let mut head: [u8; 5] = head.try_into().unwrap_or_default();
            self.stream(cipher, at + i as u64, &mut head);
            let n = u32::from_be_bytes([head[0], head[1], head[2], head[3]]) as usize;
            if n == 0 || n > d.len() - i - 4 || head[4] & 0x80 != 0 {
                return false;
            }
            i += 4 + n;
        }
        true
    }

    /// Where in the key stream `d` begins: usually where the last one ended.
    fn find(&self, cipher: &mut impl Cipher, d: &[u8]) -> Option<u64> {
        if let Some(at) = [self.at, 0].into_iter().find(|&at| self.fits(cipher, at, d)) {
            return Some(at);
        }
        let head = u32::from_be_bytes(d.get(..4)?.try_into().ok()?);
        let mut from = self.at;
        while from < self.at + SKIP {
            let mut key = [0; 512 + 4];
            self.stream(cipher, from, &mut key);
            for (i, k) in key.windows(4).enumerate() {
                let n = u32::from_be_bytes([k[0], k[1], k[2], k[3]]) ^ head;
                if n as usize <= d.len() && self.fits(cipher, from + i as u64, d) {
                    return Some(from + i as u64);
                }
            }
            from += 512;
        }
        None
    }

    fn decrypt(&mut self, cipher: &mut impl Cipher, d: &mut [u8]) -> bool {
        let Some(at) = self.find(cipher, d) else { return false };
        self.skips += (at != self.at) as u32;
        self.stream(cipher, at, d);
        self.at = at + d.len() as u64;
        let mut i = 0;
        while i < d.len() {
            let Some(head) = d.get_mut(i..i + 4) else { return false };
            let n = u32::from_be_bytes([head[0], head[1], head[2], head[3]]) as usize;
            head.copy_from_slice(&CODE);
            i += 4 + n;
        }
        true
    }
}
