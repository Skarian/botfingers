//! The touch screen, keyboard and media keys as a phone sees them.

pub const FINGERS: usize = 5;
/// The report ids.
pub const TOUCH: u8 = 1;
pub const KEYS: u8 = 2;
pub const MEDIA: u8 = 3;

/// One report for the phone.
#[derive(Clone, Copy, Debug)]
pub struct Report {
    pub id: u8,
    pub len: u8,
    pub data: [u8; FINGERS * 6 + 1],
    /// When it is due, in ms from the action's start.
    pub at: u32,
}

impl Report {
    /// Finger identifiers start at 1: with 0 iPadOS dropped a dragged icon at half the finger's coordinates. `down`: whether
    /// they touch, or have just left.
    pub(crate) fn fingers(at: u32, down: bool, places: &[(u16, u16)]) -> Report {
        let mut r = Report { id: TOUCH, len: (FINGERS * 6 + 1) as u8, data: [0; FINGERS * 6 + 1], at };
        for (i, &(x, y)) in places.iter().enumerate() {
            r.data[i * 6] = 2 | down as u8; // in range, touching
            r.data[i * 6 + 1] = i as u8 + 1;
            r.data[i * 6 + 2..i * 6 + 4].copy_from_slice(&x.to_le_bytes());
            r.data[i * 6 + 4..i * 6 + 6].copy_from_slice(&y.to_le_bytes());
        }
        r.data[FINGERS * 6] = places.len() as u8;
        r
    }
    /// (0, 0): none is down.
    pub(crate) fn key(at: u32, modifiers: u8, usage: u8) -> Report {
        let mut r = Report { id: KEYS, len: 8, data: [0; FINGERS * 6 + 1], at };
        r.data[0] = modifiers;
        r.data[2] = usage;
        r
    }
    pub(crate) fn media(at: u32, usage: u16) -> Report {
        let mut r = Report { id: MEDIA, len: 2, data: [0; FINGERS * 6 + 1], at };
        r.data[..2].copy_from_slice(&usage.to_le_bytes());
        r
    }
}

#[rustfmt::skip]
const FINGER: [u8; 59] = [
    0x05, 0x0D, 0x09, 0x22, 0xA1, 0x02, // Digitizers, Finger, Logical
    0x09, 0x42, 0x09, 0x32, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x02, 0x81, 0x02, // Tip Switch, In Range
    0x95, 0x06, 0x81, 0x03, // padding
    0x09, 0x51, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, // Contact Identifier
    0x05, 0x01, 0x26, 0xFF, 0x7F, 0x75, 0x10, 0x55, 0x0E, 0x65, 0x11, // 16 bits, 0-32767, cm / 100
    0x09, 0x30, 0x46, 0xF4, 0x06, 0x81, 0x02, // X over 17.8 cm
    0x09, 0x31, 0x46, 0xA6, 0x09, 0x81, 0x02, // Y over 24.7 cm
];
#[rustfmt::skip]
const FINGER_END: [u8; 7] = [0x55, 0x00, 0x65, 0x00, 0x45, 0x00, 0xC0]; // units off again
#[rustfmt::skip]
const REST: [u8; 111] = [
    0x05, 0x0D, 0x09, 0x54, 0x25, 0x7F, 0x75, 0x08, 0x95, 0x01, 0x81, 0x02, // Contact Count
    0x09, 0x55, 0x25, FINGERS as u8, 0xB1, 0x02, // Contact Count Maximum (feature)
    0xC0,
    0x05, 0x01, 0x09, 0x06, 0xA1, 0x01, 0x85, KEYS, // Keyboard
    0x05, 0x07, 0x19, 0xE0, 0x29, 0xE7, 0x15, 0x00, 0x25, 0x01, 0x75, 0x01, 0x95, 0x08, 0x81, 0x02, // modifiers
    0x95, 0x01, 0x75, 0x08, 0x81, 0x01, // reserved
    0x05, 0x08, 0x19, 0x01, 0x29, 0x05, 0x75, 0x01, 0x95, 0x05, 0x91, 0x02, 0x95, 0x01, 0x75, 0x03, 0x91, 0x01, // lights
    0x05, 0x07, 0x19, 0x00, 0x2A, 0xFF, 0x00, 0x15, 0x00, 0x26, 0xFF, 0x00, 0x95, 0x06, 0x75, 0x08, 0x81, 0x00, // six keys
    0xC0,
    0x05, 0x0C, 0x09, 0x01, 0xA1, 0x01, 0x85, MEDIA, // Consumer Control
    0x15, 0x00, 0x26, 0xFF, 0x03, 0x19, 0x00, 0x2A, 0xFF, 0x03, 0x75, 0x10, 0x95, 0x01, 0x81, 0x00,
    0xC0,
];
const START: [u8; 8] = [0x05, 0x0D, 0x09, 0x04, 0xA1, 0x01, 0x85, TOUCH]; // Digitizers, Touch Screen, Application

pub static REPORT_MAP: [u8; 8 + FINGERS * 66 + 111] = {
    let mut m = [0; 8 + FINGERS * 66 + 111];
    let mut i = 0;
    while i < m.len() {
        m[i] = if i < 8 {
            START[i]
        } else if i >= 8 + FINGERS * 66 {
            REST[i - 8 - FINGERS * 66]
        } else if (i - 8) % 66 < 59 {
            FINGER[(i - 8) % 66]
        } else {
            FINGER_END[(i - 8) % 66 - 59]
        };
        i += 1;
    }
    m
};
