//! An H.264 decoder for screens sent over Miracast: progressive, CAVLC, one reference picture, no
//! B slices. That is what a Galaxy S23+ and Windows send. Anything else is refused.
//!
//! A screen mostly stands still, so a macroblock that does not change must cost nothing. There are
//! two pictures: the last one and the one being made, which still holds the picture before the last.
//! `stale` marks where those two differ. An unchanged macroblock that is not stale is already right.
#![cfg_attr(not(test), no_std)]

mod bits;
mod cavlc;
mod maker;
mod pixels;
mod words;

use bits::Bits;
use maker::{Fast, Maker, Slice};
use pixels::Picture;

/// The widest and largest picture, in macroblocks of 16x16 pixels.
pub const MAX_WIDE: usize = 120;
pub const MAX_BLOCKS: usize = 8160;

pub use maker::Fast as WorkMemory;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Error {
    /// The stream uses something this decoder does not know.
    Unsupported(&'static str),
    Damaged,
    /// Nothing can be shown until the next key frame: this one builds on a picture that is missing.
    NeedKey,
}
use Error::*;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct Size {
    pub width: usize,
    pub height: usize,
}

#[derive(Clone, Copy, Default)]
struct Sps {
    wide: usize,
    high: usize,
    frame_bits: u32,
    order_type: u32,
    order_bits: u32,
    order_zero: bool,
}

#[derive(Clone, Copy, Default)]
struct Pps {
    order_present: bool,
    qp: i32,
    chroma_qp: [i32; 2],
    smooth_control: bool,
    has8x8: bool,
}

pub struct Decoder<'a> {
    pics: [&'a mut [u8]; 2],
    f: &'a mut Fast,
    last: usize, // the picture to build on
    shown: usize,
    sps: Option<Sps>,
    pps: Option<Pps>,
    size: Size,
    ready: bool, // `last` is good to build on
    frame_num: u32,
    is_reference: bool,
    slice_no: u8,
    next: usize, // the macroblock the next slice must begin with; 0 between pictures
}

/// Calls `each` for every NAL unit of a stream with start codes, without the start code.
pub fn nals(mut d: &mut [u8], mut each: impl FnMut(&mut [u8])) {
    fn start(d: &[u8]) -> Option<usize> {
        d.windows(3).position(|w| w == [0, 0, 1])
    }
    let Some(s) = start(d) else { return };
    d = &mut d[s + 3..];
    while let Some(e) = start(d) {
        let (nal, rest) = d.split_at_mut(e);
        each(nal);
        d = &mut rest[3..];
    }
    each(d);
}

impl<'a> Decoder<'a> {
    /// Bytes each of the two pictures needs.
    pub const fn picture_bytes(width: usize, height: usize) -> usize {
        width.div_ceil(16) * height.div_ceil(16) * 384
    }

    /// The pictures must begin on a word boundary; on a cache line is best.
    pub fn new(first: &'a mut [u8], second: &'a mut [u8], fast: &'a mut WorkMemory) -> Self {
        assert!(first.as_ptr() as usize & 3 == 0 && second.as_ptr() as usize & 3 == 0);
        fast.reset();
        Decoder {
            pics: [first, second],
            f: fast,
            last: 0,
            shown: 0,
            sps: None,
            pps: None,
            size: Size::default(),
            ready: false,
            frame_num: 0,
            is_reference: true,
            slice_no: 0,
            next: 0,
        }
    }

    /// The last finished picture, macroblock by macroblock from the top left: 16 rows of 16 pixels Y, then
    /// 8 rows of 8 pixels U, then the same of V. Its size is a multiple of 16.
    pub fn picture(&self) -> (&[u8], Size) {
        let s = self.sps.unwrap_or_default();
        (&self.pics[self.shown][..s.wide * s.high * 384], Size { width: s.wide * 16, height: s.high * 16 })
    }
    /// The part of the picture meant to be seen, from its top left corner.
    pub fn visible(&self) -> Size {
        self.size
    }
    /// One byte per macroblock: 0 where the last picture is the same as the one before.
    pub fn changed(&self) -> &[u8] {
        let s = self.sps.unwrap_or_default();
        &self.f.stale[..s.wide * s.high]
    }

    /// Decodes one NAL unit, changing it in the process. True when it completes a picture.
    pub fn decode(&mut self, nal: &mut [u8]) -> Result<bool, Error> {
        let Some(&head) = nal.first() else { return Ok(false) };
        let kind = head & 31;
        if !matches!(kind, 1 | 5 | 7 | 8) {
            return Ok(false);
        }
        let len = bits::unescape(nal);
        let mut b = Bits::new(&nal[1..len]);
        match kind {
            7 => self.read_sps(&mut b).map(|_| false),
            8 => self.read_pps(&mut b).map(|_| false),
            _ => {
                let r = self.read_slice(&mut b, kind == 5, head & 0x60 != 0);
                if r.is_err() {
                    self.give_up();
                }
                r
            }
        }
    }

    /// The picture in the making is half done: nothing in it can be trusted.
    fn give_up(&mut self) {
        self.ready = false;
        self.next = 0;
        self.f.reset();
    }

    fn read_sps(&mut self, b: &mut Bits) -> Result<(), Error> {
        let profile = b.u(8);
        b.u(16);
        b.ue();
        if matches!(profile, 100 | 110 | 122 | 244) {
            if b.ue() != 1 || b.ue() != 0 || b.ue() != 0 {
                return Err(Unsupported("not 8-bit 4:2:0"));
            }
            b.flag();
            if b.flag() {
                return Err(Unsupported("scaling matrices"));
            }
        }
        let mut s = Sps { frame_bits: b.ue().saturating_add(4), order_type: b.ue(), ..Default::default() };
        match s.order_type {
            0 => s.order_bits = b.ue().saturating_add(4),
            1 => {
                s.order_zero = b.flag();
                b.se();
                b.se();
                for _ in 0..b.ue().min(255) {
                    b.se();
                }
            }
            _ => {}
        }
        if b.ue() > 1 {
            return Err(Unsupported("more than one reference picture"));
        }
        b.flag();
        s.wide = (b.ue() as usize).saturating_add(1);
        s.high = (b.ue() as usize).saturating_add(1);
        if !b.flag() {
            return Err(Unsupported("interlaced"));
        }
        b.flag();
        let mut cut = [0; 4];
        if b.flag() {
            cut = core::array::from_fn(|_| (b.ue() as usize).saturating_mul(2));
        }
        if b.overrun() || s.frame_bits > 16 || s.order_bits > 16 {
            return Err(Damaged);
        }
        let blocks = s.wide.saturating_mul(s.high);
        if s.wide > MAX_WIDE || blocks > MAX_BLOCKS || self.pics.iter().any(|p| p.len() < blocks * 384) {
            return Err(Unsupported("picture too large"));
        }
        if cut[0] != 0 || cut[2] != 0 || cut[1] >= s.wide * 16 || cut[3] >= s.high * 16 {
            return Err(Unsupported("cut off at the left or top"));
        }
        if self.sps.is_none_or(|o| (o.wide, o.high) != (s.wide, s.high)) {
            self.give_up();
        }
        self.size = Size { width: s.wide * 16 - cut[1], height: s.high * 16 - cut[3] };
        self.sps = Some(s);
        Ok(())
    }

    fn read_pps(&mut self, b: &mut Bits) -> Result<(), Error> {
        b.ue();
        b.ue();
        if b.flag() {
            return Err(Unsupported("CABAC"));
        }
        let order_present = b.flag();
        if b.ue() != 0 {
            return Err(Unsupported("slice groups"));
        }
        if b.ue() != 0 {
            return Err(Unsupported("more than one reference picture"));
        }
        b.ue();
        if b.flag() {
            return Err(Unsupported("weighted prediction"));
        }
        b.u(2);
        let qp = 26 + b.se();
        b.se();
        let offset = b.se();
        let mut p = Pps { order_present, qp, chroma_qp: [offset; 2], smooth_control: b.flag(), has8x8: false };
        if b.flag() {
            return Err(Unsupported("constrained intra prediction"));
        }
        if b.flag() {
            return Err(Unsupported("redundant pictures"));
        }
        if b.more() {
            p.has8x8 = b.flag();
            if b.flag() {
                return Err(Unsupported("scaling matrices"));
            }
            p.chroma_qp[1] = b.se();
        }
        if b.overrun() || p.chroma_qp.iter().any(|v| !(-12..=12).contains(v)) {
            return Err(Damaged);
        }
        self.pps = Some(p);
        Ok(())
    }

    fn read_slice(&mut self, b: &mut Bits, key: bool, is_reference: bool) -> Result<bool, Error> {
        let (Some(sps), Some(pps)) = (self.sps, self.pps) else { return Err(NeedKey) };
        let first = b.ue() as usize;
        let p = match b.ue() % 5 {
            0 => true,
            2 => false,
            _ => return Err(Unsupported("B slices")),
        };
        b.ue();
        let frame_num = b.u(sps.frame_bits);
        if first == 0 {
            if self.next != 0 {
                self.give_up(); // the end of the last picture is missing
            }
            let expected = self.frame_num.wrapping_add(self.is_reference as u32) & ((1 << sps.frame_bits) - 1);
            if !key && (!self.ready || frame_num != expected) {
                return Err(NeedKey);
            }
            self.slice_no = 0;
            self.frame_num = frame_num;
            self.is_reference = is_reference;
            self.f.new_picture();
        } else if first != self.next {
            return Err(NeedKey); // a slice is missing
        }
        self.slice_no += 1;
        if self.slice_no == 255 {
            return Err(Unsupported("too many slices"));
        }
        if key {
            b.ue();
        }
        if sps.order_type == 0 {
            b.u(sps.order_bits);
            if pps.order_present {
                b.se();
            }
        } else if sps.order_type == 1 && !sps.order_zero {
            b.se();
            if pps.order_present {
                b.se();
            }
        }
        if p {
            if b.flag() && b.ue() != 0 {
                return Err(Unsupported("more than one reference picture"));
            }
            if b.flag() {
                while b.ue() < 3 {
                    b.ue(); // with one reference picture there is nothing to reorder
                }
            }
        }
        if is_reference {
            if key {
                b.u(2);
            } else if b.flag() && b.ue() != 0 {
                return Err(Unsupported("reference picture commands"));
            }
        }
        let qp = pps.qp.saturating_add(b.se());
        let mut s = Slice { p, qp, smooth: 0, alpha: 0, beta: 0, has8x8: pps.has8x8, chroma_qp: pps.chroma_qp };
        if pps.smooth_control {
            s.smooth = b.ue();
            if s.smooth != 1 {
                s.alpha = b.se().clamp(-6, 6) * 2;
                s.beta = b.se().clamp(-6, 6) * 2;
            }
        }
        if b.overrun() || !(0..52).contains(&s.qp) {
            return Err(Damaged);
        }

        let (one, two) = self.pics.split_at_mut(1);
        let (from, to) = if self.last == 0 { (&*one[0], &mut *two[0]) } else { (&*two[0], &mut *one[0]) };
        let total = sps.wide * sps.high;
        let from = Picture { d: &from[..total * 384], wide: sps.wide, high: sps.high };
        let mut m = Maker::new(self.f, from, &mut to[..total * 384], first, s, self.slice_no);
        let mut at = first;
        while b.more() {
            if p {
                let skip = b.ue() as usize;
                if skip > total - at {
                    return Err(Damaged);
                }
                m.skip(skip);
                at += skip;
                if !b.more() {
                    break;
                }
            }
            if at >= total {
                return Err(Damaged);
            }
            m.coded(b).ok_or(Damaged)?;
            if b.overrun() {
                return Err(Damaged);
            }
            at += 1;
        }
        self.next = at;
        if at < total {
            return Ok(false);
        }
        self.next = 0;
        self.ready = true;
        self.shown = 1 - self.last;
        if is_reference {
            self.last = self.shown;
        }
        Ok(true)
    }
}
