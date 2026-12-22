//! When has the screen answered an action and come to rest? The same rules, and the same numbers, as in the Windows
//! version (internal/daemon/look.go), where they were measured.
#![cfg_attr(not(test), no_std)]

/// A coarse look at the picture: the brightness of this many points along its longer and its shorter side. Comparing every
/// pixel, a screen with a clock on it would never be still.
const LONG: usize = 128;
const SHORT: usize = 96;
pub const POINTS: usize = LONG * SHORT;
/// This many points changed: the screen is moving.
const MOVING: usize = 24;
/// By this much, or it is only the noise of compression.
const CLEARLY: u8 = 24;

/// A part of a picture as the h264 crate leaves it: macroblocks of 256 Y, 64 U, 64 V, `wide` in a row. In pixels.
#[derive(Clone, Copy, Debug)]
pub struct Part {
    pub wide: usize,
    pub left: usize,
    pub width: usize,
    pub height: usize,
}

/// Whether the picture has clearly changed since `seen`, which then becomes this one. `room` is only space to work in.
pub fn moved(picture: &[u8], part: Part, seen: &mut [u8; POINTS], room: &mut [u8; POINTS]) -> bool {
    let (across, down) = if part.width > part.height { (LONG, SHORT) } else { (SHORT, LONG) };
    let mut changed = 0;
    for j in 0..down {
        let y = (2 * j + 1) * part.height / (2 * down);
        for i in 0..across {
            let x = part.left + (2 * i + 1) * part.width / (2 * across);
            let at = (y / 16 * part.wide + x / 16) * 384 + y % 16 * 16 + x % 16;
            let now = picture.get(at).copied().unwrap_or(0);
            let k = j * across + i;
            changed += (now.abs_diff(seen[k]) > CLEARLY) as usize;
            room[k] = now;
        }
    }
    if changed > MOVING {
        seen.copy_from_slice(room);
    }
    changed > MOVING
}

// All in ms.
const ANSWER_FIRST: i64 = 300; // after the action began: what shows sooner is left over from the one before
const ANSWER_LAG: i64 = 600; // after it ended: the answer is on its way
const ANSWER_LAST: i64 = 1100; // after it ended: no answer by now is none
const ANSWER_QUIET: i64 = 450; // without a change: at rest
const ANSWER_MOST: i64 = 3000; // after it ended: show it as it is

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Wait {
    Longer,
    /// The screen is at rest.
    Rest,
    /// It moves on and on, like a video.
    Restless,
}

/// The action lasted from `began` to `ended`; the screen last changed at `changed`.
pub fn wait(now: i64, began: i64, ended: i64, changed: i64) -> Wait {
    let answered = changed > began + ANSWER_FIRST;
    if now - ended >= if answered { ANSWER_LAG } else { ANSWER_LAST } && now - changed >= ANSWER_QUIET {
        Wait::Rest
    } else if now - ended >= ANSWER_MOST {
        Wait::Restless
    } else {
        Wait::Longer
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    /// From an agent's run on the iPad, 2026-12-21: when the action ended, when the screen changed, when it was at rest.
    #[test]
    fn at_rest() {
        for (name, ended, changes, earliest) in [
            ("left over from the action before, then the answer", 100, &[29, 530, 909, 1147][..], 1147),
            ("an answer that pauses halfway", 100, &[446, 825, 1087], 1087),
            ("a late answer", 10, &[857, 1231], 1231),
            ("no answer", 100, &[], 1100),
        ] {
            let mut now = ended;
            let end = loop {
                let changed = changes.iter().copied().filter(|&c| c <= now).max().unwrap_or(-500);
                match wait(now, 0, ended, changed) {
                    Wait::Longer => now += 10,
                    w => break w,
                }
            };
            assert_eq!(end, Wait::Rest, "{name}");
            assert!((earliest..=earliest + 500).contains(&now), "{name}: at rest after {now} ms");
        }
        assert_eq!(wait(4000, 0, 1000, 4000), Wait::Restless, "a video");
    }

    #[test]
    fn a_clock_is_no_movement() {
        let part = Part { wide: 80, left: 464, width: 352, height: 720 };
        let mut picture = vec![100u8; 80 * 45 * 384];
        let (mut seen, mut room) = ([0; POINTS], [0; POINTS]);
        let mut fill = |picture: &mut [u8], x: usize, y: usize, size: usize, v: u8| {
            for y in y..y + size {
                for x in x..x + size {
                    picture[(y / 16 * 80 + x / 16) * 384 + y % 16 * 16 + x % 16] = v;
                }
            }
        };
        assert!(moved(&picture, part, &mut seen, &mut room), "the first look");
        assert!(!moved(&picture, part, &mut seen, &mut room));
        fill(&mut picture, 500, 100, 20, 255);
        assert!(!moved(&picture, part, &mut seen, &mut room), "a clock's hand");
        fill(&mut picture, 100, 100, 200, 255);
        assert!(!moved(&picture, part, &mut seen, &mut room), "beside the phone's part");
        fill(&mut picture, 600, 300, 60, 255);
        assert!(moved(&picture, part, &mut seen, &mut room), "a button");
        assert!(!moved(&picture, part, &mut seen, &mut room), "it stays");
    }
}
