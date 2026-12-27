use core::ffi::CStr;

use crate::{keys, Action, Point, Report, Screen, POINTS};

/// Time between the reports of a moving finger: about the pace of the Bluetooth link.
const STEP: u32 = 12;
const TAP: u32 = 60;
/// Between two taps; phones want at least 40 ms for a double tap.
const TAP_GAP: u32 = 80;
/// How long a finger stands before it lifts, so that a list stays where it was moved to. It stirs by a pixel meanwhile:
/// iPadOS does not see the same place sent again as a stop.
const STAND: u32 = 170;
/// The longest precise stroke, as a part of the screen; a longer swipe takes several.
const STROKE: f32 = 0.35;
/// Moves that a flick needs after a hiccup of the radio.
const MORE: u32 = 4;
const STROKE_GAP: u32 = 200;
/// Between the report that lifts the fingers and the empty one.
const LIFT: u32 = 12;

const HOME: u16 = 0x223;
const BACK: u16 = 0x224;

#[derive(Clone, Copy)]
enum Path {
    /// Fingers side by side, `gap` from one to the next.
    Line { points: [Point; POINTS], count: usize, fingers: usize, gap: Point },
    /// Two fingers around a place, with their distance from it and their angle at the start and at the end.
    Ring { at: Point, radius: (f32, f32), angle: (f32, f32) },
}

/// `times` strokes, all the same: down, still for `hold`, moving for `moving`, standing for `stand`, up, `gap`.
struct Strokes {
    path: Path,
    times: u32,
    hold: u32,
    moving: u32,
    stand: u32,
    gap: u32,
    stir: f32,
    /// Starts and ends slowly.
    eased: bool,
    /// The finger stays down at the end.
    keep: bool,
}

enum What<'a> {
    Strokes(Strokes),
    Text(&'a [u8]),
    /// One key: down, and up after so long.
    Key(Report, u32),
}

/// An action's reports, one after the other.
pub struct Play<'a> {
    what: What<'a>,
    screen: Screen,
    /// Of the next report.
    at: u32,
    /// Strokes or letters done.
    done: u32,
    /// Within a stroke or a key press.
    step: u32,
}

extern "C" {
    fn sqrtf(x: f32) -> f32;
}
fn hypot(x: f32, y: f32) -> f32 {
    unsafe { sqrtf(x * x + y * y) }
}
/// Cosine and sine. A library's would take 3 to 8 KB of the memory that Wi-Fi and Bluetooth need.
fn direction(angle: f32) -> (f32, f32) {
    let a = angle / 32.;
    let q = a * a;
    let (mut c, mut s) = (1. - q / 2. + q * q / 24., a * (1. - q / 6. + q * q / 120.));
    for _ in 0..5 {
        (c, s) = (c * c - s * s, 2. * s * c); // twice the angle
    }
    (c, s)
}
fn length(a: Point, b: Point) -> f32 {
    hypot(b.x - a.x, b.y - a.y)
}
fn between(a: Point, b: Point, t: f32) -> Point {
    Point { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t }
}
fn path_length(points: &[Point]) -> f32 {
    points.windows(2).map(|p| length(p[0], p[1])).sum()
}

impl<'a> Play<'a> {
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    pub fn new(action: Action<'a>, screen: Screen) -> Result<Play<'a>, &'static CStr> {
        let still = |at, times, hold| {
            let mut points = [at; POINTS];
            points[0] = at;
            Strokes { path: Path::Line { points, count: 1, fingers: 1, gap: Point::default() }, times, hold, moving: 0, stand: 0, gap: TAP_GAP, stir: 0., eased: false, keep: false }
        };
        let on = |p: Point| if screen.holds(p) { Ok(p) } else { Err(c"that place is outside the picture") };
        // An upright device is about half as wide as this, a lying one longer.
        let short = screen.width.min(screen.height);
        let what = match action {
            Action::Tap { at, times: times @ 1..=5 } => What::Strokes(still(on(at)?, times, TAP)),
            Action::Hold { at, ms: ms @ 1..=20000 } => What::Strokes(still(on(at)?, 1, ms)),
            Action::Tap { .. } | Action::Hold { .. } => return Err(c"too often or too long"),
            Action::Swipe { from, to, fingers, flick } => {
                let l = length(on(from)?, on(to)?);
                if l < 1. || !matches!(fingers, 1 | 2 | 4 | 5) {
                    return Err(c"a swipe needs two places, and 1, 2, 4 or 5 fingers");
                }
                let part = |a: Point, b: Point| (((b.x - a.x) / short).abs(), ((b.y - a.y) / short).abs());
                let (dx, dy) = part(from, to);
                let far = hypot(dx, dy);
                let times = if flick { 1 } else { ((dx.max(dy) / STROKE + 0.9999) as u32).max(1) };
                let mut points = [Point::default(); POINTS];
                points[0] = from;
                points[1] = between(from, to, 1. / times as f32);
                let gap = Point { x: -(to.y - from.y) / l * 0.07 * short, y: (to.x - from.x) / l * 0.07 * short };
                let moving = if flick { (far * 300.).clamp(80., 250.) } else { (far / times as f32 * 700.).clamp(180., 250.) };
                What::Strokes(Strokes { path: Path::Line { points, count: 2, fingers, gap }, times, hold: 0, moving: moving as u32,
                    stand: if flick { 0 } else { STAND }, gap: STROKE_GAP, stir: 1., eased: !flick, keep: false })
            }
            Action::Drag { points: p, hold, ms, keep } => {
                let mut points = [Point::default(); POINTS];
                for (to, &from) in points.iter_mut().zip(p) {
                    *to = on(from)?;
                }
                let l = path_length(p);
                if p.len() > POINTS || l < 1. || hold > 20000 {
                    return Err(c"a drag needs 2 to 8 places");
                }
                // What was picked up needs time to land, and a hand that carries something stirs more.
                let (stand, stir) = if hold > 0 { (hold.max(600), 3.) } else { (STAND, 1.) };
                let moving = (l / screen.height.max(screen.width) * 1500.).clamp(300., 3000.) as u32;
                let moving = if ms > 0 { ms } else { moving };
                What::Strokes(Strokes { path: Path::Line { points, count: p.len(), fingers: 1, gap: Point::default() }, times: 1, hold, moving, stand, gap: 0, stir, eased: true, keep })
            }
            Action::Pinch { at, zoom, turn, ms } => {
                if !(0.05..=20.).contains(&zoom) || turn.abs() > 360. || (zoom == 1. && turn == 0.) {
                    return Err(c"nothing to pinch or turn");
                }
                let big = if turn != 0. { 0.12 } else { 0.2 } * short;
                let least = 0.03 * short;
                let radius = if zoom > 1. { ((big / zoom).max(least), big) } else { (big, (big * zoom).max(least)) };
                What::Strokes(Strokes { path: Path::Ring { at: on(at)?, radius, angle: (45., 45. + turn) }, times: 1, hold: 0,
                    moving: if ms > 0 { ms } else if turn != 0. { 600 } else { 400 }, stand: STAND, gap: 0, stir: 1., eased: true, keep: false })
            }
            Action::Type(text) => {
                if text.is_empty() || text.bytes().any(|c| keys::letter(c).is_none()) {
                    return Err(c"only the characters of a US keyboard can be typed");
                }
                What::Text(text.as_bytes())
            }
            Action::Key(name) => {
                let (modifiers, usage) = keys::combination(name).ok_or(c"no such key")?;
                What::Key(Report::key(0, modifiers, usage), 30)
            }
            Action::Home => What::Key(Report::media(0, HOME), 40),
            Action::Back => What::Key(Report::media(0, BACK), 40),
        };
        Ok(Play { what, screen, at: 0, done: 0, step: 0 })
    }

    /// Where the finger stays down, after a drag that keeps it there.
    pub fn kept(&self) -> Option<Point> {
        match &self.what {
            What::Strokes(Strokes { path: Path::Line { points, count, .. }, keep: true, .. }) => Some(points[count - 1]),
            _ => None,
        }
    }

    /// The last report reached the device late. Android then forgets how fast the finger was, and a flick that lifts now has
    /// no speed: it goes on for some more steps, as far as the screen allows.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    pub fn late(&mut self) {
        let What::Strokes(s) = &mut self.what else { return };
        let Path::Line { points, count: 2, .. } = &mut s.path else { return };
        let sent = self.step.saturating_sub(1); // the number of the last one
        if s.eased || s.stand > 0 || sent == 0 || sent > s.moving.div_ceil(STEP) {
            return;
        }
        let moving = ((sent + MORE) * STEP).max(s.moving);
        let to = between(points[0], points[1], moving as f32 / s.moving as f32);
        if self.screen.holds(to) {
            (points[1], s.moving) = (to, moving);
        }
    }
}

impl Strokes {
    /// Where the fingers are after `t` ms of moving or standing.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    fn places(&self, t: u32, out: &mut [Point; crate::FINGERS]) -> usize {
        let mut s = if self.moving == 0 { 0. } else { t.min(self.moving) as f32 / self.moving as f32 };
        if self.eased {
            s = s * s * s * (s * (6. * s - 15.) + 10.); // no speed at either end
        }
        // Every other report while it stands, but not the last ones.
        let back = t > self.moving && (t - self.moving) / STEP % 2 == 0 && t + 2 * STEP < self.moving + self.stand;
        let back = if back { self.stir } else { 0. };
        match self.path {
            Path::Line { points, count, fingers, gap } => {
                let points = &points[..count];
                let mut rest = (path_length(points) * s - back).max(0.);
                let mut p = points[count - 1];
                for w in points.windows(2) {
                    let l = length(w[0], w[1]);
                    if rest <= l && l > 0. {
                        p = between(w[0], w[1], rest / l);
                        break;
                    }
                    rest -= l;
                }
                for (i, o) in out[..fingers].iter_mut().enumerate() {
                    let k = i as f32 - (fingers - 1) as f32 / 2.;
                    *o = Point { x: p.x + k * gap.x, y: p.y + k * gap.y };
                }
                fingers
            }
            Path::Ring { at, radius, angle } => {
                let r = radius.0 + (radius.1 - radius.0) * s - back;
                let a = (angle.0 + (angle.1 - angle.0) * s).to_radians();
                let (c, s) = direction(a);
                let (x, y) = (r * c, r * s);
                out[0] = Point { x: at.x + x, y: at.y + y };
                out[1] = Point { x: at.x - x, y: at.y - y };
                2
            }
        }
    }
    /// The report after `step` others of a stroke that began at `from`; the last one says so.
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    fn report(&self, screen: &Screen, from: u32, step: u32) -> (Report, bool) {
        let mut p = [Point::default(); crate::FINGERS];
        let mut places = [(0, 0); crate::FINGERS];
        // Down at step 0, still for `hold`, then one report every STEP, the last at the very end.
        let (moves, way) = ((self.moving + self.stand).div_ceil(STEP), self.moving + self.stand);
        let t = if step == 0 { 0 } else { (step * STEP).min(way) };
        let n = self.places(t, &mut p);
        for (to, &p) in places.iter_mut().zip(&p[..n]) {
            *to = screen.touch(p);
        }
        let at = from + if step == 0 { 0 } else { self.hold };
        if step <= moves {
            return (Report::fingers(at + t, true, &places[..n]), self.keep && step == moves);
        }
        // A flick lifts one step after its last move, so that it lets go at speed.
        let up = at + way + if self.stand == 0 && moves > 0 { STEP } else { 0 };
        if step == moves + 1 {
            (Report::fingers(up, false, &places[..n]), false)
        } else {
            (Report::fingers(up + LIFT, false, &[]), true)
        }
    }
}

impl Iterator for Play<'_> {
    type Item = Report;
    #[cfg_attr(target_os = "none", link_section = ".cold")]
    fn next(&mut self) -> Option<Report> {
        match &self.what {
            What::Strokes(s) => {
                if self.done == s.times {
                    return None;
                }
                let (r, last) = s.report(&self.screen, self.at, self.step);
                self.step += 1;
                if last {
                    self.at = r.at + s.gap;
                    self.done += 1;
                    self.step = 0;
                }
                Some(r)
            }
            What::Text(text) => {
                let &c = text.get(self.done as usize)?;
                let (modifiers, usage) = keys::letter(c)?;
                // iPadOS dropped spaces that were as short as letters.
                let (at, down) = (self.at, if c == b' ' { 30 } else { 8 });
                let up = self.step == 1;
                self.step ^= 1;
                self.done += up as u32;
                self.at += if up { 8 } else { down };
                Some(if up { Report::key(at, 0, 0) } else { Report::key(at, modifiers, usage) })
            }
            &What::Key(r, down) => {
                self.step += 1;
                match self.step {
                    1 => Some(r),
                    2 => Some(Report { data: [0; 31], at: down, ..r }),
                    _ => None,
                }
            }
        }
    }
}

#[cfg(test)]
#[test]
fn directions() {
    for d in -720..=720 {
        let (c, s) = direction((d as f32).to_radians());
        let r = (d as f64).to_radians();
        assert!((c as f64 - r.cos()).abs() < 1e-3 && (s as f64 - r.sin()).abs() < 1e-3, "{d}: {c} {s}");
    }
}
