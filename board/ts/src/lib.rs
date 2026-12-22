//! Miracast sends an MPEG transport stream in RTP packets. This puts the video pictures in it together.
#![cfg_attr(not(test), no_std)]

/// The stream that carries the video in every Miracast session.
const VIDEO: u16 = 0x1011;

#[derive(Debug, Default)]
pub struct Unpacker {
    sequence: Option<u16>,
    /// Bytes of the current picture, and how many it will have when it said so.
    len: usize,
    expect: Option<usize>,
    /// Not inside a picture, or one of its packets is missing.
    broken: bool,
    /// RTP packets that did not arrive.
    pub lost: u32,
}

/// What a packet brought.
#[derive(Debug, PartialEq, Eq, Clone, Copy)]
pub enum Got {
    /// The buffer holds a whole picture of this length. The next one goes to its start again.
    Picture(usize),
    /// A picture is incomplete. Those after it cannot be decoded until a key frame.
    Loss,
}

impl Unpacker {
    pub const fn new() -> Self {
        Unpacker { sequence: None, len: 0, expect: None, broken: true, lost: 0 }
    }

    /// Takes one RTP packet. Pictures are put together in the buffer `room` returns; it is asked for
    /// each part, and must stay the same until `got` hears of a picture or a loss.
    pub fn rtp<'a>(&mut self, p: &[u8], mut room: impl FnMut() -> &'a mut [u8], mut got: impl FnMut(Got)) {
        if p.len() < 12 || p[0] >> 6 != 2 {
            return;
        }
        let n = u16::from_be_bytes([p[2], p[3]]);
        if let Some(last) = self.sequence {
            let gap = n.wrapping_sub(last.wrapping_add(1));
            if gap > u16::MAX - 100 {
                return; // late or twice
            }
            if gap > 0x8000 {
                self.fail(&mut got); // far back: another stream begins
            } else if gap > 0 {
                self.lost += gap as u32;
                self.fail(&mut got);
            }
        }
        self.sequence = Some(n);
        for t in p[12 + (p[0] & 15) as usize * 4..].chunks_exact(188) {
            self.packet(t, &mut room, &mut got);
        }
    }

    fn fail(&mut self, got: &mut impl FnMut(Got)) {
        if !self.broken {
            self.broken = true;
            got(Got::Loss);
        }
    }

    fn finish(&mut self, got: &mut impl FnMut(Got)) {
        if !self.broken && self.len > 0 {
            got(Got::Picture(self.len));
        }
        self.broken = true;
    }

    fn packet<'a>(&mut self, t: &[u8], room: &mut impl FnMut() -> &'a mut [u8], got: &mut impl FnMut(Got)) {
        if t[0] != 0x47 || u16::from_be_bytes([t[1] & 31, t[2]]) != VIDEO || t[3] & 0x10 == 0 {
            return;
        }
        let from = if t[3] & 0x20 != 0 { 5 + t[4] as usize } else { 4 };
        let Some(mut d) = t.get(from..) else { return };
        if t[1] & 0x40 != 0 {
            // A picture begins, so one that did not say its length is complete.
            self.finish(got);
            if d.len() < 9 || d[..3] != [0, 0, 1] {
                return;
            }
            let head = 9 + d[8] as usize;
            let said = u16::from_be_bytes([d[4], d[5]]) as usize;
            let Some(rest) = d.get(head..) else { return };
            self.expect = (said > 0).then(|| (said + 6).saturating_sub(head));
            (self.len, self.broken, d) = (0, false, rest);
        }
        if self.broken {
            return;
        }
        match room().get_mut(self.len..self.len + d.len()) {
            Some(to) => to.copy_from_slice(d),
            None => return self.fail(got), // too large
        }
        self.len += d.len();
        if self.expect.is_some_and(|n| self.len >= n) {
            self.len = self.expect.unwrap_or(0);
            self.finish(got);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// A picture of `n` bytes in RTP packets of up to seven transport packets.
    fn packets(n: usize, fill: u8, say: bool, sequence: &mut u16) -> Vec<Vec<u8>> {
        let mut pes = vec![0, 0, 1, 0xe0, 0, 0, 0x80, 0, 2, 7, 7];
        if say {
            pes[4..6].copy_from_slice(&((n + 5) as u16).to_be_bytes());
        }
        pes.extend((0..n).map(|i| fill ^ i as u8));
        let ts: Vec<Vec<u8>> = pes
            .chunks(184)
            .enumerate()
            .map(|(i, c)| {
                let mut t = vec![0x47, 0x10 | if i == 0 { 0x40 } else { 0 }, 0x11, 0x10];
                let pad = 184 - c.len();
                if pad > 0 {
                    t[3] = 0x30;
                    t.push(pad as u8 - 1);
                    t.extend(vec![0xff; pad - 1]);
                }
                t.extend(c);
                t
            })
            .collect();
        ts.chunks(7)
            .map(|c| {
                let mut p = vec![0x80, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0];
                p[2..4].copy_from_slice(&sequence.to_be_bytes());
                *sequence = sequence.wrapping_add(1);
                p.extend(c.concat());
                p
            })
            .collect()
    }

    fn feed(u: &mut Unpacker, buffer: &mut [u8], packets: &[Vec<u8>]) -> Vec<(Got, Vec<u8>)> {
        let p = buffer.as_mut_ptr();
        let len = buffer.len();
        let mut all = vec![];
        for k in packets {
            // SAFETY (test): the slices never live at the same time.
            let whole = || unsafe { std::slice::from_raw_parts_mut(p, len) };
            u.rtp(k, whole, |g| all.push((g, if let Got::Picture(n) = g { whole()[..n].to_vec() } else { vec![] })));
        }
        all
    }

    #[test]
    fn pictures() {
        let (mut u, mut b, mut s) = (Unpacker::new(), vec![0; 100_000], 65530);
        for n in [1, 30, 173, 174, 5000, 60000] {
            let got = feed(&mut u, &mut b, &packets(n, 5, true, &mut s));
            assert_eq!(got.len(), 1);
            assert_eq!(got[0].1, (0..n).map(|i| 5 ^ i as u8).collect::<Vec<_>>());
        }
        // Without a length the next picture ends it.
        assert_eq!(feed(&mut u, &mut b, &packets(70000, 9, false, &mut s)), []);
        let got = feed(&mut u, &mut b, &packets(10, 1, true, &mut s));
        assert_eq!((got[0].0, got[1].0), (Got::Picture(70000), Got::Picture(10)));
        assert_eq!(u.lost, 0);
    }

    #[test]
    fn losses() {
        let (mut u, mut b, mut s) = (Unpacker::new(), vec![0; 100_000], 0);
        let mut p = packets(9000, 5, true, &mut s);
        p.remove(3);
        p.extend(packets(10, 1, true, &mut s));
        assert_eq!(feed(&mut u, &mut b, &p).iter().map(|g| g.0).collect::<Vec<_>>(), [Got::Loss, Got::Picture(10)]);
        assert_eq!(u.lost, 1);
        // Too large for the buffer.
        let p = packets(60000, 5, true, &mut s);
        assert_eq!(feed(&mut u, &mut b[..50000], &p)[0].0, Got::Loss);
        // Anything else must not crash it.
        let mut x = 1u32;
        for _ in 0..20000 {
            let mut p: Vec<u8> = (0..400).map(|_| { x = x.wrapping_mul(1664525).wrapping_add(1013904223); (x >> 24) as u8 }).collect();
            (p[0], p[12], p[13], p[14]) = (0x80, 0x47, p[13] & 0x40 | 0x10, 0x11);
            (p[2], p[3]) = ((s >> 8) as u8, s as u8);
            s = s.wrapping_add(1);
            feed(&mut u, &mut b, &[p]);
        }
    }

    #[test]
    fn a_new_stream_with_lower_numbers() {
        let (mut u, mut buffer) = (Unpacker::new(), vec![0; 10000]);
        assert_eq!(feed(&mut u, &mut buffer, &packets(3000, 1, true, &mut 5000)).len(), 1);
        assert_eq!(feed(&mut u, &mut buffer, &packets(3000, 1, true, &mut 0)).len(), 1);
        assert_eq!(u.lost, 0);
    }
}
