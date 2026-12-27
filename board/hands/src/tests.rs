use super::*;

const SCREEN: Screen = Screen { width: 1280., height: 720., turn: 0 };

fn play(line: &str) -> Vec<Report> {
    let mut points = Default::default();
    let action = parse(line, &mut points).unwrap();
    let all: Vec<_> = Play::new(action, SCREEN).unwrap_or_else(|e| panic!("{line}: {e:?}")).collect();
    assert!(all.windows(2).all(|r| r[0].at <= r[1].at), "{line}: times go back");
    // Nothing stays down.
    assert!(all.last().unwrap().data.iter().all(|&b| b == 0), "{line}");
    all
}
fn refused(line: &str) -> bool {
    let mut points = Default::default();
    parse(line, &mut points).and_then(|a| Play::new(a, SCREEN)).is_err()
}
/// Finger `i` in pixels of the picture, None: not down.
fn finger(r: &Report, i: usize) -> Option<(f32, f32)> {
    let d = &r.data[i * 6..];
    let v = |k: usize| u16::from_le_bytes([d[k], d[k + 1]]) as f32 / 32767.;
    (d[0] == 3).then(|| (v(2) * 1280., v(4) * 720.))
}
fn near(a: (f32, f32), b: (f32, f32), by: f32) -> bool {
    (a.0 - b.0).abs() <= by && (a.1 - b.1).abs() <= by
}

#[test]
fn an_ipad_that_lies() {
    let tap = |width, height, turn| {
        let mut points = Default::default();
        Play::new(parse("tap 100 200", &mut points).unwrap(), Screen { width, height, turn }).map(|mut p| {
            let d = p.next().unwrap().data;
            let v = |k: usize| u16::from_le_bytes([d[k], d[k + 1]]) as f32 / 32767.;
            (v(2), v(4))
        })
    };
    let is = |a: Result<_, _>, b| near(a.unwrap(), b, 0.001);
    assert!(is(tap(400., 1000., 0), (0.25, 0.2)));
    assert!(is(tap(1000., 400., 1), (0.5, 0.1)));
    assert!(is(tap(400., 1000., 2), (0.75, 0.8)));
    assert!(is(tap(1000., 250., 1), (0.2, 0.1)));
    assert!(is(tap(1000., 250., 3), (0.8, 0.9)));
}

#[test]
fn a_tap() {
    let r = play("tap 100 200");
    assert_eq!(r.len(), 3);
    assert!(near(finger(&r[0], 0).unwrap(), (100., 200.), 0.05));
    assert_eq!((r[0].data[1], r[0].data[30]), (1, 1));
    assert_eq!((r[1].at, r[1].data[0], r[1].data[30]), (60, 2, 1)); // lifted where it was
    assert_eq!(r[1].data[2..6], r[0].data[2..6]);
    let twice = play("tap 100 200 2");
    assert_eq!(twice.len(), 6);
    assert_eq!(twice[3].at - twice[1].at, 92);
    assert_eq!(play("hold 1 1 800")[1].at, 800);
}

#[test]
fn a_swipe_stops_and_a_flick_does_not() {
    let r = play("swipe 100 600 100 400");
    let down: Vec<_> = r.iter().filter_map(|r| finger(r, 0).map(|p| (r.at, p))).collect();
    assert!(near(down[0].1, (100., 600.), 0.05) && near(down.last().unwrap().1, (100., 400.), 0.05));
    let arrived = down.iter().find(|d| d.1 .1 < 401.5).unwrap().0;
    assert!(down.last().unwrap().0 - arrived >= 170);
    assert!(down.windows(2).any(|d| d[1].1 .1 > d[0].1 .1 + 0.5), "it stirs");
    // A long one takes several strokes, each from the start again.
    let r = play("swipe 100 700 100 0");
    assert_eq!(r.iter().filter(|r| r.data[30] == 0).count(), 3);
    let flick = play("flick 100 600 100 100");
    let down: Vec<_> = flick.iter().filter_map(|r| finger(r, 0)).collect();
    assert!(down[down.len() - 2].1 - down[down.len() - 1].1 > 5., "it lets go at speed");
}

#[test]
fn a_drag_goes_by_its_points() {
    let r = play("drag 500 10 10 300 10 300 700");
    let down: Vec<_> = r.iter().filter_map(|r| finger(r, 0).map(|p| (r.at, p))).collect();
    assert!(down[1].0 >= 500);
    assert!(down.iter().any(|d| near(d.1, (300., 10.), 20.)));
    assert!(near(down.last().unwrap().1, (300., 700.), 0.05));
    assert!(down.windows(2).all(|d| length(d[0].1, d[1].1) < 40.));
    fn length(a: (f32, f32), b: (f32, f32)) -> f32 {
        ((a.0 - b.0).powi(2) + (a.1 - b.1).powi(2)).sqrt()
    }
}

#[test]
fn a_drag_may_keep_its_finger_down() {
    let mut points = Default::default();
    let mut p = Play::new(parse("drag 0 10 10 300 10 ms=1000 keep", &mut points).unwrap(), SCREEN).unwrap();
    let all: Vec<_> = p.by_ref().collect();
    assert!(all.iter().all(|r| finger(r, 0).is_some()));
    assert!(near(finger(all.last().unwrap(), 0).unwrap(), (300., 10.), 0.05));
    assert!(all.last().unwrap().at >= 1000);
    assert_eq!(p.kept(), Some(Point { x: 300., y: 10. }));
    assert!(play("pinch 176 360 2 ms=2000").last().unwrap().at > 2000);
}

#[test]
fn two_fingers() {
    let apart = |r: &Report| finger(r, 0).zip(finger(r, 1)).map(|(a, b)| ((a.0 - b.0).powi(2) + (a.1 - b.1).powi(2)).sqrt());
    let r = play("pinch 176 360 2");
    let (first, last) = (apart(&r[0]).unwrap(), r.iter().filter_map(apart).last().unwrap());
    assert!((last / first - 2.).abs() < 0.01);
    let r = play("turn 176 360 90");
    let a = finger(&r[0], 0).unwrap();
    let b = r.iter().filter_map(|r| finger(r, 0)).last().unwrap();
    assert!(near((a.0 - 176., a.1 - 360.), (b.1 - 360., -(b.0 - 176.)), 0.1));
    let r = play("swipe 176 600 176 400 2");
    assert_eq!(r[0].data[30], 2);
}

#[test]
fn typing() {
    let r = play("type aB 9?");
    let keys: Vec<_> = r.iter().step_by(2).map(|r| (r.id, r.data[0], r.data[2])).collect();
    assert_eq!(keys, [(2, 0, 4), (2, 2, 5), (2, 0, 0x2c), (2, 0, 0x26), (2, 2, 0x38)]);
    assert!(r.iter().skip(1).step_by(2).all(|r| r.data[2] == 0));
    assert_eq!(play("key ctrl+a")[0].data[..3], [1, 0, 4]);
    assert_eq!(play("home")[0].data[..2], [0x23, 2]);
}

#[test]
fn nonsense_is_refused() {
    for line in ["", "tap", "tap 1", "tap 1290 10", "tap -1 10", "tap 1 1 99", "tap x 1", "swipe 1 1 1 1", "swipe 1 1 9 9 3", "drag 0 1 1", "pinch 9 9 1",
        "type ", "type é", "key", "key foo", "key a+b", "dance", "tap 1 1 keep", "tap 1 1 ms=100", "drag 0 1 1 9 9 ms=5", "drag 0 1 1 2 2 3 3 4 4 5 5 6 6 7 7 8 8 9 9"] {
        assert!(refused(line), "{line}");
    }
}

#[test]
fn the_report_map_is_whole() {
    let (mut i, mut open, mut bits, mut id) = (0, 0, [0u32; 4], 0usize);
    let (mut size, mut count) = (0, 0);
    while i < REPORT_MAP.len() {
        let (head, n) = (REPORT_MAP[i], [0, 1, 2, 4][(REPORT_MAP[i] & 3) as usize]);
        let value = REPORT_MAP[i + 1..i + 1 + n].iter().rev().fold(0, |v, &b| v << 8 | b as u32);
        match head & 0xfc {
            0xa0 => open += 1,
            0xc0 => open -= 1,
            0x84 => id = value as usize,
            0x74 => size = value,
            0x94 => count = value,
            0x80 => bits[id] += size * count,
            _ => {}
        }
        i += 1 + n;
    }
    assert_eq!((i, open), (REPORT_MAP.len(), 0));
    assert_eq!(bits, [0, 31 * 8, 8 * 8, 16]);
    assert!(REPORT_MAP.len() <= 512);
}

#[test]
fn a_flick_goes_on_after_a_hiccup() {
    let run = |late_at: usize, line: &str| {
        let mut points = Default::default();
        let mut p = Play::new(parse(line, &mut points).unwrap(), SCREEN).unwrap();
        let mut all = Vec::new();
        while let Some(r) = p.next() {
            all.push(r);
            if all.len() == late_at {
                p.late();
            }
        }
        all
    };
    let line = "flick 640 520 640 250";
    let usual = run(usize::MAX, line).len();
    for at in 1..=usual {
        let r = run(at, line);
        let down: Vec<_> = r.iter().filter_map(|r| finger(r, 0).map(|p| (r.at as f32, p.1))).collect();
        assert!(r.len() == usual || (at < usual - 1 && down.len() == at + 4), "late at {at}: {} of {usual}", r.len());
        if at > 1 && at < usual - 1 {
            assert!(down.len() >= at + 4, "late at {at}");
        }
        let speed = |a: (f32, f32), b: (f32, f32)| (a.1 - b.1) / (b.0 - a.0);
        let whole = 270. / 112.;
        assert!(down.windows(2).all(|w| w[1].0 == w[0].0 || (speed(w[0], w[1]) - whole).abs() < 0.2), "late at {at}: {down:?}");
        assert!(r.last().unwrap().data.iter().all(|&b| b == 0));
    }
    assert_eq!(run(10, "flick 640 300 640 2").len(), run(usize::MAX, "flick 640 300 640 2").len(), "no room");
    assert_eq!(run(10, "swipe 640 500 640 300").len(), run(usize::MAX, "swipe 640 500 640 300").len(), "a swipe stops anyway");
}
