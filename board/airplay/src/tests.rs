use crate::plist::{write, Reader, Value::*};
use crate::*;
use ctr::cipher::{KeyIvInit, StreamCipher};
use sha2::Digest;

type Ctr = ctr::Ctr128BE<aes::Aes128>;
struct Soft([u8; 16]);
impl Cipher for Soft {
    fn apply(&mut self, counter: &[u8; 16], data: &mut [u8]) {
        Ctr::new(&self.0.into(), counter.into()).apply_keystream(data)
    }
}

const US: Receiver = Receiver { name: "test", id: "02:42:4F:54:00:01", width: 1280, height: 720, fps: 30, timing_port: 7010, video_port: 7100, sound_ports: [7011, 7012] };

/// The same numbers as the program that asked UxPlay's own C code for the keys below.
fn noise(seed: &mut u32) -> u8 {
    *seed = seed.wrapping_mul(1103515245).wrapping_add(12345);
    (*seed >> 16) as u8
}
fn handshake(seed: &mut u32, mode: u8) -> ([u8; 164], [u8; 72]) {
    let mut m = [0; 164].map(|_| noise(seed));
    let w = [0; 72].map(|_| noise(seed));
    (m[4], m[12]) = (3, mode);
    (m, w)
}

#[test]
fn keys_are_those_of_playfair() {
    let mut seed = 12345;
    for (mode, key) in [0xfeea6c4aa9b019275214ee9ca464b618u128, 0x225aca112edce133b670181ae927a6ea, 0x9bb34ad409f1a30c46723ac702738c13].into_iter().enumerate() {
        let (m, w) = handshake(&mut seed, mode as u8);
        assert_eq!(playfair::unwrap(&m, &w), key.to_be_bytes());
    }
}

#[test]
fn hash() {
    let d = [7u8; 111];
    for n in [0, 1, 55, 111] {
        assert_eq!(sha512::sha512(&[&d[..n / 2], &d[n / 2..n]])[..], sha2::Sha512::digest(&d[..n])[..]);
    }
}

#[test]
fn lists() {
    let long = "x".repeat(300);
    let inner = [Number(5), Text(&long), Dict(&[("deep", Data(&[1, 2, 3]))])];
    let mut d = [0; 1000];
    let n = write(&Dict(&[("a", Yes(true)), ("list", List(&inner)), ("f", Fraction(0.5))]), &mut d).unwrap();
    let r = Reader::open(&d[..n]).unwrap();
    let list = r.get("list").unwrap();
    assert_eq!(list.item(0).unwrap().number(), Some(5));
    assert_eq!(list.item(1).unwrap().bytes(), Some(long.as_bytes()));
    assert_eq!(list.item(2).unwrap().get("deep").unwrap().bytes(), Some(&[1, 2, 3][..]));
    assert!(list.item(3).is_none() && r.get("b").is_none());
    // Damaged ones must not crash.
    let mut seed = 1;
    for _ in 0..100_000 {
        let mut e = d;
        for _ in 0..3 {
            e[(noise(&mut seed) as usize * 256 + noise(&mut seed) as usize) % n] = noise(&mut seed);
        }
        if let Some(l) = Reader::open(&e[..n]).and_then(|r| r.get("list")) {
            for i in 0..4 {
                l.item(i).and_then(|v| v.number());
                l.item(i).and_then(|v| v.get("deep")?.bytes());
            }
        }
    }
}

fn request(line: &str, body: &[u8]) -> Vec<u8> {
    [format!("{line} RTSP/1.0\r\ncontent-length: {}\r\nCSeq: 7\r\n\r\n", body.len()).as_bytes(), body].concat()
}
fn plist(v: Value) -> Vec<u8> {
    let mut d = vec![0; 2000];
    let n = write(&v, &mut d).unwrap();
    d.truncate(n);
    d
}

/// Does what an iPad does, up to the video. Returns the key and the first counter.
fn converse(id: u64) -> ([u8; 16], [u8; 16]) {
    let mut talk = Talk::new();
    let mut ask = |line: &str, body: &[u8]| {
        let r = request(line, body);
        assert_eq!((length(&r[..r.len() - 1]), length(&r)), (0, r.len()));
        let mut out = [0; 4096];
        let (n, news) = talk.answer(&US, &[&r[..], b"next"].concat()[..r.len()], &mut out).unwrap();
        assert!(out.starts_with(b"RTSP/1.0 200 OK\r\n") && length(&out[..n]) == n);
        let head = out.windows(4).position(|w| w == b"\r\n\r\n").unwrap() + 4;
        assert!(String::from_utf8_lossy(&out[..head]).contains("\r\nCSeq: 7\r\n"));
        (out[head..n].to_vec(), news)
    };
    let mut hello = [0; 16];
    hello[4] = 3;
    assert_eq!(ask("POST /fp-setup", &hello).0.len(), 142);
    let (m, w) = handshake(&mut 12345, 0);
    assert_eq!(ask("POST /fp-setup", &m).0[12..], m[144..]);
    let (a, news) = ask("SETUP rtsp://x/1", &plist(Dict(&[("ekey", Data(&w)), ("eiv", Data(&[0; 16])), ("timingPort", Number(5555))])));
    assert_eq!((Reader::open(&a).unwrap().get("timingPort").unwrap().number(), news.timing), (Some(7010), Some(5555)));
    let i = ask("GET /info", b"").0;
    let screen = Reader::open(&i).unwrap().get("displays").unwrap().item(0).unwrap();
    assert_eq!(screen.get("widthPixels").unwrap().number(), Some(1280));
    ask("RECORD rtsp://x/1", b"");
    let (a, news) = ask("SETUP rtsp://x/1", &plist(Dict(&[("streams", List(&[Dict(&[("type", Number(110)), ("streamConnectionID", Number(id))])]))])));
    assert_eq!(Reader::open(&a).unwrap().get("streams").unwrap().item(0).unwrap().get("dataPort").unwrap().number(), Some(7100));
    assert_eq!(ask("POST /feedback", b"").1, News::default());
    let sound = plist(Dict(&[("streams", List(&[Dict(&[("type", Number(96))])]))]));
    let a = ask("SETUP rtsp://x/1", &sound).0;
    assert_eq!(Reader::open(&a).unwrap().get("streams").unwrap().item(0).unwrap().get("controlPort").unwrap().number(), Some(7012));
    assert!(!ask("TEARDOWN rtsp://x/1", &sound).1.ended);
    assert!(ask("TEARDOWN rtsp://x/1", b"").1.ended);
    news.video.unwrap()
}

#[test]
fn conversation() {
    let id = -6666644530671957949i64 as u64;
    let (key, first) = converse(id);
    let secret = 0xfeea6c4aa9b019275214ee9ca464b618u128.to_be_bytes();
    let part = |s: &str| sha2::Sha512::digest([format!("{s}{id}").as_bytes(), &secret].concat())[..16].to_vec();
    assert_eq!((key.to_vec(), first.to_vec()), (part("AirPlayStreamKey"), part("AirPlayStreamIV")));
    // Half a request, or none at all.
    for r in [&b"SETUP x RTSP/1.0\r\n\r\n"[..], b"\r\n\r\n", b"POST /fp-setup RTSP/1.0\r\n\r\nabc", b"BREW / HTCPCP/1.0\r\n\r\n"] {
        Talk::new().answer(&US, r, &mut [0; 4096]);
    }
}

fn packet(kind: u8, body: &[u8]) -> Vec<u8> {
    let mut d = vec![0; HEADER];
    d[..4].copy_from_slice(&(body.len() as u32).to_le_bytes());
    d[4] = kind;
    [d, body.to_vec()].concat()
}

#[test]
fn pictures() {
    let (key, first) = ([9; 16], [0xff; 16]);
    let mut stream = Ctr::new(&key.into(), &first.into());
    let mut seed = 5;
    let (mut sent, mut expected) = (vec![], vec![]);
    sent.extend(packet(1, &[1, 100, 0, 31, 255, 225, 0, 3, 0x67, 1, 2, 1, 0, 2, 0x68, 3]));
    for i in 0..200 {
        let (mut plain, mut good) = (vec![], if i == 0 { vec![0, 0, 0, 1, 0x67, 1, 2, 0, 0, 0, 1, 0x68, 3] } else { vec![] });
        for _ in 0..1 + i % 3 {
            let n = 1 + noise(&mut seed) as usize * (1 + i % 5 * 20);
            let unit: Vec<u8> = (0..n).map(|k| if k == 0 { 0x41 } else { noise(&mut seed) }).collect();
            plain.extend((n as u32).to_be_bytes());
            good.extend([0, 0, 0, 1]);
            plain.extend(&unit);
            good.extend(&unit);
        }
        stream.apply_keystream(&mut plain);
        if i % 10 == 7 {
            continue; // encrypted, but not sent
        }
        sent.extend(packet(0, &plain));
        expected.push(good);
        if i % 9 == 0 {
            sent.extend(packet(5, &vec![1; 25000]));
            sent.extend(packet(2, b""));
        }
    }
    let (mut video, mut cipher) = (Video::new(first), Soft(key));
    let mut room = vec![0; 100_000];
    let (mut at, mut seen) = (0, vec![]);
    while at < sent.len() {
        let some = 1 + noise(&mut seed) as usize * 30;
        let d = match video.want() {
            Want::Here(d) => d,
            Want::Room(from, n) => &mut room[from..from + n],
        };
        let n = d.len().min(some).min(sent.len() - at);
        d[..n].copy_from_slice(&sent[at..at + n]);
        at += n;
        match video.got(n, &mut cipher, &mut room) {
            Got::More => {}
            Got::Picture(n) => seen.push(room[..n].to_vec()),
            g => panic!("{g:?}"),
        }
    }
    assert!(seen == expected);
    assert_eq!(video.skips, 20);
}
