//! What fingers and keys do, as the reports of a Bluetooth touch screen and keyboard (`REPORT_MAP`), each with its time.
//! The numbers behind the gestures were measured on an iPad and a Galaxy phone; internal/touch/touch.go tells how.
#![cfg_attr(not(test), no_std)]

use core::ffi::CStr;

mod keys;
mod map;
mod play;
#[cfg(test)]
mod tests;

pub use map::{Report, FINGERS, KEYS, MEDIA, REPORT_MAP, TOUCH};
pub use play::Play;

/// A place in the picture, in pixels from its top left.
#[derive(Clone, Copy, Debug, Default, PartialEq)]
pub struct Point {
    pub x: f32,
    pub y: f32,
}

/// The size of the picture that the agent sees. Android lays the touch screen over the whole picture that it sends, black
/// bars included, so how much of it is the device's screen need not be known.
#[derive(Clone, Copy, Debug)]
pub struct Screen {
    pub width: f32,
    pub height: f32,
    pub turned: Turned,
}

/// Which way round the device is: the agent says so at the start of a session, as only half of it shows in the picture.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Turned {
    /// Android: the touch screen turns with the picture.
    Never,
    /// Nobody has said it yet.
    Unknown,
    /// An iPad's touch screen stays upright. How many quarter turns the picture is from that: portrait, landscape,
    /// portrait_reversed, landscape_reversed.
    By(u8),
}

impl Screen {
    /// The touch screen's own coordinates of a place.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    fn touch(&self, p: Point) -> (u16, u16) {
        let to = |v: f32, size: f32| (v / size * 32767.).clamp(0., 32767.) as u16;
        let (x, y, right, bottom) = (to(p.x, self.width), to(p.y, self.height), to(self.width - p.x, self.width), to(self.height - p.y, self.height));
        match self.turned {
            Turned::By(1) => (bottom, x),
            Turned::By(2) => (right, bottom),
            Turned::By(3) => (y, right),
            _ => (x, y),
        }
    }
    /// The same place, if a touch can go there.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    fn check(&self, p: Point) -> Result<Point, &'static CStr> {
        match self.turned {
            Turned::Unknown => Err(c"say first which way round it is: orientation portrait, landscape, portrait_reversed or landscape_reversed"),
            Turned::By(n) if (n % 2 == 1) != (self.width > self.height) => Err(c"the screen has turned: look at the picture, then say the new orientation"),
            _ if !self.holds(p) => Err(c"that place is outside the picture"),
            _ => Ok(p),
        }
    }
    fn holds(&self, p: Point) -> bool {
        p.x >= 0. && p.y >= 0. && p.x < self.width && p.y < self.height
    }
}

/// Most points of a drag.
pub const POINTS: usize = 8;

#[derive(Clone, Copy, Debug)]
pub enum Action<'a> {
    /// `times`: 2 is a double tap.
    Tap { at: Point, times: u32 },
    Hold { at: Point, ms: u32 },
    /// Moves the content as far as the finger goes, or as a flick lets it fly on.
    Swipe { from: Point, to: Point, fingers: usize, flick: bool },
    /// One finger all the way, down for `hold` ms first.
    Drag { points: &'a [Point], hold: u32 },
    /// Two fingers: `zoom` above 1 moves them apart. `turn` in degrees, clockwise.
    Pinch { at: Point, zoom: f32, turn: f32 },
    Type(&'a str),
    /// Such as `enter` or `ctrl+a`.
    Key(&'a str),
    Home,
    Back,
}

/// Reads "tap 100 200", "tap 100 200 2", "hold 100 200 800", "swipe 100 900 100 300", "flick 100 900 100 300",
/// "drag 500 10 10 300 300" (hold ms, then points), "pinch 200 400 2", "turn 200 400 90", "type hello", "key ctrl+a",
/// "home", "back". `points` holds a drag's.
#[cfg_attr(target_os = "none", link_section = ".cold")]
pub fn parse<'a>(line: &'a str, points: &'a mut [Point; POINTS]) -> Result<Action<'a>, &'static CStr> {
    let (name, rest) = line.split_once(' ').unwrap_or((line, ""));
    match name {
        "type" => return Ok(Action::Type(rest)),
        "key" => return Ok(Action::Key(rest)),
        "home" => return Ok(Action::Home),
        "back" => return Ok(Action::Back),
        _ => {}
    }
    let mut v = [0f32; 1 + 2 * POINTS];
    let mut n = 0;
    for word in rest.split_ascii_whitespace() {
        // Whole numbers with an optional fraction: the core library's reader of floats is large.
        let (whole, part) = word.split_once('.').unwrap_or((word, ""));
        let bad = c"a number is wrong";
        let whole: i32 = whole.parse().map_err(|_| bad)?;
        let mut x = whole as f32;
        if !part.is_empty() && part.len() < 6 {
            let p: u32 = part.parse().map_err(|_| bad)?;
            x += p as f32 / libm::powf(10., part.len() as f32);
        }
        *v.get_mut(n).ok_or(c"too many numbers")? = x;
        n += 1;
    }
    let at = |i: usize| Point { x: v[i], y: v[i + 1] };
    Ok(match (name, n) {
        ("tap", 2 | 3) => Action::Tap { at: at(0), times: if n == 3 { v[2] as u32 } else { 1 } },
        ("hold", 3) => Action::Hold { at: at(0), ms: v[2] as u32 },
        ("swipe" | "flick", 4 | 5) => {
            Action::Swipe { from: at(0), to: at(2), fingers: if n == 5 { v[4] as usize } else { 1 }, flick: name == "flick" }
        }
        ("drag", 5..) if n % 2 == 1 => {
            let count = n / 2;
            for i in 0..count {
                points[i] = at(1 + 2 * i);
            }
            Action::Drag { points: &points[..count], hold: v[0] as u32 }
        }
        ("pinch", 3) => Action::Pinch { at: at(0), zoom: v[2], turn: 0. },
        ("turn", 3) => Action::Pinch { at: at(0), zoom: 1., turn: v[2] },
        _ => return Err(c"no such action, or a wrong count of numbers"),
    })
}
