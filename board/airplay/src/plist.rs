//! Apple's binary property lists: enough to read what a sender asks and to answer.

pub enum Value<'a> {
    Yes(bool),
    Number(u64),
    Fraction(f64),
    Text(&'a str),
    Data(&'a [u8]),
    List(&'a [Value<'a>]),
    Dict(&'a [(&'a str, Value<'a>)]),
}
use Value::*;

const MAGIC: &[u8; 8] = b"bplist00";
/// Most things in a list that we write.
const MOST: usize = 128;

/// Writes `v` and returns the length, or None if it does not fit.
pub fn write(v: &Value, out: &mut [u8]) -> Option<usize> {
    let mut w = Writer { out, len: 0, at: [0; MOST], next: 1 };
    w.put(MAGIC)?;
    w.value(v, 0)?;
    let table = w.len;
    for i in 0..w.next {
        w.put(&(w.at[i]).to_be_bytes())?;
    }
    w.put(&[0, 0, 0, 0, 0, 0, 2, 1])?; // bytes of a place, and of a number of a thing
    for n in [w.next as u64, 0, table as u64] {
        w.put(&n.to_be_bytes())?;
    }
    Some(w.len)
}

struct Writer<'a> {
    out: &'a mut [u8],
    len: usize,
    at: [u16; MOST], // where each thing is
    next: usize,     // the number of the next one
}
impl Writer<'_> {
    fn put(&mut self, d: &[u8]) -> Option<()> {
        self.out.get_mut(self.len..self.len + d.len())?.copy_from_slice(d);
        self.len += d.len();
        Some(())
    }
    fn head(&mut self, kind: u8, n: usize) -> Option<()> {
        match n {
            0..=14 => self.put(&[kind | n as u8]),
            15..=255 => self.put(&[kind | 15, 0x10, n as u8]),
            _ => self.put(&[kind | 15, 0x11, (n >> 8) as u8, n as u8]),
        }
    }
    /// Writes the numbers that `n` things will have, and returns the first.
    fn numbers(&mut self, n: usize) -> Option<usize> {
        let first = self.next;
        self.next += n;
        if self.next > MOST {
            return None;
        }
        (first..self.next).try_for_each(|i| self.put(&[i as u8]))?;
        Some(first)
    }
    fn value(&mut self, v: &Value, number: usize) -> Option<()> {
        self.at[number] = self.len as u16;
        match v {
            Yes(b) => self.put(&[8 | *b as u8]),
            Number(n) => {
                self.put(&[0x13])?;
                self.put(&n.to_be_bytes())
            }
            Fraction(f) => {
                self.put(&[0x23])?;
                self.put(&f.to_be_bytes())
            }
            Text(s) => {
                self.head(0x50, s.len())?;
                self.put(s.as_bytes())
            }
            Data(d) => {
                self.head(0x40, d.len())?;
                self.put(d)
            }
            List(l) => {
                self.head(0xa0, l.len())?;
                let first = self.numbers(l.len())?;
                l.iter().enumerate().try_for_each(|(i, v)| self.value(v, first + i))
            }
            Dict(d) => {
                self.head(0xd0, d.len())?;
                let first = self.numbers(d.len() * 2)?;
                for (i, (k, v)) in d.iter().enumerate() {
                    self.value(&Text(k), first + i)?;
                    self.value(v, first + d.len() + i)?;
                }
                Some(())
            }
        }
    }
}

/// One thing in a property list that came in.
#[derive(Clone, Copy)]
pub struct Reader<'a> {
    all: &'a [u8],
    at: usize,
}
impl<'a> Reader<'a> {
    pub fn open(all: &'a [u8]) -> Option<Self> {
        let end = all.len().checked_sub(32)?;
        if !all.starts_with(MAGIC) {
            return None;
        }
        Reader { all, at: 0 }.thing(number(&all[end + 16..end + 24])?)
    }
    fn thing(&self, i: usize) -> Option<Self> {
        let end = self.all.len() - 32;
        let wide = self.all[end + 6] as usize;
        let from = number(&self.all[end + 24..])?.checked_add(i.checked_mul(wide)?)?;
        let at = number(self.all.get(from..from.checked_add(wide)?)?)?;
        (at < end).then_some(Reader { all: self.all, at })
    }
    /// The kind of thing, how many are in it, and where they begin.
    fn head(&self) -> Option<(u8, usize, usize)> {
        let b = *self.all.get(self.at)?;
        let (kind, few) = (b >> 4, b as usize & 15);
        if few < 15 || kind < 4 {
            return Some((kind, few, self.at + 1));
        }
        let wide = 1 << (*self.all.get(self.at + 1)? & 3);
        Some((kind, number(self.all.get(self.at + 2..self.at + 2 + wide)?)?, self.at + 2 + wide))
    }
    /// The i-th number in a list or dictionary that begins at `from`.
    fn member(&self, from: usize, i: usize) -> Option<Self> {
        let wide = self.all[self.all.len() - 32 + 7] as usize;
        let at = from.checked_add(i.checked_mul(wide)?)?;
        self.thing(number(self.all.get(at..at.checked_add(wide)?)?)?)
    }
    pub fn get(&self, key: &str) -> Option<Self> {
        let (13, n, from) = self.head()? else { return None };
        let i = (0..n.min(1000)).find(|&i| self.member(from, i).and_then(|k| k.bytes()) == Some(key.as_bytes()))?;
        self.member(from, n + i)
    }
    pub fn item(&self, i: usize) -> Option<Self> {
        let (10, n, from) = self.head()? else { return None };
        (i < n).then(|| self.member(from, i))?
    }
    /// Data, or plain text.
    pub fn bytes(&self) -> Option<&'a [u8]> {
        let (4 | 5, n, from) = self.head()? else { return None };
        self.all.get(from..from.checked_add(n)?)
    }
    /// Negative ones come out as in C, as large ones.
    pub fn number(&self) -> Option<u64> {
        let (1, size @ 0..=3, from) = self.head()? else { return None };
        Some(self.all.get(from..from + (1 << size))?.iter().fold(0, |v, b| v << 8 | *b as u64))
    }
}

fn number(d: &[u8]) -> Option<usize> {
    (d.len() <= 8).then(|| d.iter().fold(0u64, |v, b| v << 8 | *b as u64)).and_then(|v| v.try_into().ok())
}
