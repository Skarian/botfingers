//! The conversation with the sender, over one TCP connection: requests that look like HTTP, as UxPlay answers them.

use crate::plist::{self, Reader, Value};
use crate::playfair;
use crate::sha512::sha512;
use Value::*;

pub const VERSION: &str = "220.68";
pub const MODEL: &str = "AppleTV3,2";
/// What UxPlay offers without pairing (bit 27), and without sound (bits 9, 10 and 18 to 21): that stays on the device.
pub const FEATURES: u64 = 0x527F_FEE6 & !0x3C_0600;
const PI: &str = "2e388006-13ba-4041-9a67-25dd4a43d536";

/// This board, as the sender sees it.
pub struct Receiver<'a> {
    pub name: &'a str,
    pub id: &'a str, // such as 02:42:4F:54:00:01
    /// The picture must fit in this. Its real shape is that of the sender's screen.
    pub width: u16,
    pub height: u16,
    pub fps: u8,
    pub timing_port: u16, // UDP
    pub video_port: u16,  // TCP
}

/// What a request changes.
#[derive(Default, Debug, PartialEq)]
pub struct News {
    /// The sender's clock answers at this UDP port.
    pub timing: Option<u16>,
    /// The video will come: its key, and the first counter.
    pub video: Option<([u8; 16], [u8; 16])>,
    pub ended: bool,
}

/// One conversation.
pub struct Talk {
    message: Option<[u8; 164]>, // the last one of the handshake
    key: Option<[u8; 16]>,
}
impl Talk {
    pub const fn new() -> Self {
        Talk { message: None, key: None }
    }
}

/// The value of a header.
fn header<'a>(head: &'a [u8], name: &str) -> Option<&'a [u8]> {
    let line = head.split(|&b| b == b'\n').find(|l| l.len() > name.len() && l[name.len()] == b':' && l[..name.len()].eq_ignore_ascii_case(name.as_bytes()))?;
    Some(line[name.len() + 1..].trim_ascii())
}
/// Where the head ends.
fn split(d: &[u8]) -> Option<usize> {
    d.windows(4).position(|w| w == b"\r\n\r\n").map(|i| i + 4)
}

/// The length of the first whole request in `d`: 0 if more has to come.
pub fn length(d: &[u8]) -> usize {
    let Some(head) = split(d) else { return 0 };
    let digits = header(&d[..head], "Content-Length").unwrap_or_default();
    let body = digits.iter().take_while(|b| b.is_ascii_digit()).fold(0usize, |v, b| v.saturating_mul(10).saturating_add((b - b'0') as usize));
    let all = head.saturating_add(body);
    if d.len() >= all { all } else { 0 }
}

enum Answer {
    Empty,
    Plist(usize),
    Bytes(usize),
    Params(usize),
    Unknown,
}

impl Talk {
    /// Answers one request. Returns the length of the answer in `out`.
    pub fn answer(&mut self, us: &Receiver, request: &[u8], out: &mut [u8]) -> Option<(usize, News)> {
        let (head, body) = request.split_at(split(request)?);
        let mut words = head.split(|b| b.is_ascii_whitespace());
        let (method, url) = (words.next()?, words.next()?);
        let mut news = News::default();
        // The body goes to the end of `out`, and moves when the length of what comes before is known.
        let half = out.len() / 2;
        let (front, room) = out.split_at_mut(half);
        let mut give = |d: &[u8]| {
            room.get_mut(..d.len())?.copy_from_slice(d);
            Some(d.len())
        };
        let mut more = "";
        let answer = match (method, url) {
            (b"POST", b"/fp-setup") => match (body.len(), body.try_into().ok()) {
                (16, _) => {
                    self.message = None;
                    playfair::answer_first(body).map_or(Some(Answer::Unknown), |a| give(a).map(Answer::Bytes))?
                }
                (_, Some(m)) => match playfair::answer_second(m) {
                    Some(a) => {
                        self.message = Some(*m);
                        Answer::Bytes(give(&a)?)
                    }
                    None => Answer::Unknown,
                },
                _ => Answer::Unknown,
            },
            (b"GET", b"/info") => Answer::Plist(info(us, room)?),
            (b"SETUP", _) => Answer::Plist(self.setup(us, body, room, &mut news)?),
            (b"RECORD", _) => {
                more = "Audio-Latency: 0\r\n";
                Answer::Empty
            }
            (b"GET_PARAMETER", _) if body.starts_with(b"volume") => Answer::Params(give(b"volume: 0.000000\r\n")?),
            (b"OPTIONS", _) => {
                more = "Public: SETUP, RECORD, FLUSH, TEARDOWN, OPTIONS, GET_PARAMETER, SET_PARAMETER\r\n";
                Answer::Empty
            }
            (b"TEARDOWN", _) => {
                // One that names streams, but not the video's, ends only those.
                let streams = Reader::open(body).and_then(|p| p.get("streams"));
                let mut types = (0..).map_while(|i| streams?.item(i)).filter_map(|s| s.get("type")?.number()).peekable();
                news.ended = types.peek().is_none() || types.any(|t| t == VIDEO);
                more = "Connection: close\r\n";
                Answer::Empty
            }
            // Such as /feedback every 2 seconds.
            (b"POST" | b"GET_PARAMETER" | b"SET_PARAMETER" | b"FLUSH", _) => Answer::Empty,
            _ => Answer::Unknown,
        };
        let (status, kind, n) = match answer {
            Answer::Empty => ("200 OK", "", 0),
            Answer::Plist(n) => ("200 OK", "application/x-apple-binary-plist", n),
            Answer::Bytes(n) => ("200 OK", "application/octet-stream", n),
            Answer::Params(n) => ("200 OK", "text/parameters", n),
            Answer::Unknown => ("501 Not Implemented", "", 0),
        };
        let mut w = Line { out: front, len: 0 };
        w.put("RTSP/1.0 ")?.put(status)?.put("\r\nServer: AirTunes/")?.put(VERSION)?.put("\r\nCSeq: ")?;
        w.bytes(header(head, "CSeq").unwrap_or(b"0"))?.put("\r\nAudio-Jack-Status: connected; type=digital\r\n")?.put(more)?;
        if n > 0 {
            w.put("Content-Type: ")?.put(kind)?.put("\r\n")?;
        }
        w.put("Content-Length: ")?.number(n as u64)?.put("\r\n\r\n")?;
        let len = w.len;
        out.copy_within(half..half + n, len);
        Some((len + n, news))
    }

    fn setup(&mut self, us: &Receiver, body: &[u8], room: &mut [u8], news: &mut News) -> Option<usize> {
        let asked = Reader::open(body)?;
        if let Some(wrapped) = asked.get("ekey") {
            self.key = Some(playfair::unwrap(self.message.as_ref()?, wrapped.bytes()?.try_into().ok()?));
            news.timing = Some(asked.get("timingPort").and_then(|p| p.number()).unwrap_or(0) as u16);
        }
        let Some(streams) = asked.get("streams") else {
            return plist::write(&Dict(&[("timingPort", Number(us.timing_port as u64)), ("eventPort", Number(0))]), room);
        };
        // Sound is not offered, so there is only one.
        let stream = streams.item(0)?;
        if stream.get("type")?.number()? != VIDEO {
            return None;
        }
        let (key, mut digits) = (self.key?, [0; 20]);
        let mut w = Line { out: &mut digits, len: 0 };
        w.number(stream.get("streamConnectionID")?.number()?)?;
        let len = w.len;
        let derive = |what: &str| -> [u8; 16] { core::array::from_fn(|i| sha512(&[what.as_bytes(), &digits[..len], &key])[i]) };
        news.video = Some((derive("AirPlayStreamKey"), derive("AirPlayStreamIV")));
        plist::write(&Dict(&[("streams", List(&[Dict(&[("dataPort", Number(us.video_port as u64)), ("type", Number(VIDEO))])]))]), room)
    }
}
const VIDEO: u64 = 110;

/// Nobody checks it, as we offer no pairing.
fn public_key(us: &Receiver) -> [u8; 32] {
    let h = sha512(&[us.id.as_bytes()]);
    core::array::from_fn(|i| h[i])
}

fn info(us: &Receiver, room: &mut [u8]) -> Option<usize> {
    let (width, height) = (us.width as u64, us.height as u64);
    let key = public_key(us);
    let screen = [Dict(&[
        ("uuid", Text("e0ff8a27-6738-3d56-8a16-cc53aacee925")),
        ("widthPhysical", Number(0)),
        ("heightPhysical", Number(0)),
        ("width", Number(width)),
        ("height", Number(height)),
        ("widthPixels", Number(width)),
        ("heightPixels", Number(height)),
        ("rotation", Yes(false)),
        ("refreshRate", Fraction(1. / us.fps as f64)),
        ("maxFPS", Number(us.fps as u64)),
        ("overscanned", Yes(false)),
        ("features", Number(14)),
    ])];
    let all = [
        ("deviceID", Text(us.id)),
        ("macAddress", Text(us.id)),
        ("pk", Data(&key)),
        ("features", Number(FEATURES)),
        ("name", Text(us.name)),
        ("pi", Text(PI)),
        ("vv", Number(2)),
        ("statusFlags", Number(68)),
        ("keepAliveLowPower", Yes(true)),
        ("sourceVersion", Text(VERSION)),
        ("keepAliveSendStatsAsBody", Yes(true)),
        ("model", Text(MODEL)),
        ("displays", List(&screen)),
    ];
    plist::write(&Dict(&all), room)
}

/// What the network's list of services says of this board (_airplay._tcp): calls `each` with names and values.
pub fn service(us: &Receiver, mut each: impl FnMut(&str, &str)) {
    let (mut hex, mut features) = ([0; 64], [0; 16]);
    let digit = |v: u8| b"0123456789abcdef"[v as usize & 15];
    for (i, b) in public_key(us).into_iter().enumerate() {
        hex[2 * i] = digit(b >> 4);
        hex[2 * i + 1] = digit(b);
    }
    features[..2].copy_from_slice(b"0x");
    for i in 0..8 {
        features[2 + i] = digit((FEATURES >> (28 - 4 * i)) as u8).to_ascii_uppercase();
    }
    features[10..14].copy_from_slice(b",0x0");
    let text = |d| core::str::from_utf8(d).unwrap_or_default();
    for (k, v) in [
        ("deviceid", us.id), ("features", text(&features[..14])), ("pw", "false"), ("flags", "0x4"), ("model", MODEL),
        ("pk", text(&hex)), ("pi", PI), ("srcvers", VERSION), ("vv", "2"),
    ] {
        each(k, v);
    }
}

struct Line<'a> {
    out: &'a mut [u8],
    len: usize,
}
impl Line<'_> {
    fn bytes(&mut self, d: &[u8]) -> Option<&mut Self> {
        self.out.get_mut(self.len..self.len + d.len())?.copy_from_slice(d);
        self.len += d.len();
        Some(self)
    }
    fn put(&mut self, s: &str) -> Option<&mut Self> {
        self.bytes(s.as_bytes())
    }
    fn number(&mut self, mut n: u64) -> Option<&mut Self> {
        let mut d = [0; 20];
        let mut at = 20;
        while n > 0 || at == 20 {
            at -= 1;
            d[at] = b'0' + (n % 10) as u8;
            n /= 10;
        }
        self.bytes(&d[at..])
    }
}
