//! include/hands.h
use core::ffi::{c_char, CStr};
use core::ptr::addr_of_mut;
use hands::{Action, Play, Point, Screen, POINTS, REPORT_MAP};

#[repr(C)]
pub struct Report {
    at: u32,
    id: u8,
    len: u8,
    data: [u8; 31],
}

#[no_mangle]
#[allow(non_upper_case_globals)]
#[link_section = ".cold_data"]
pub static hands_map: [u8; REPORT_MAP.len()] = REPORT_MAP;
#[no_mangle]
#[allow(non_upper_case_globals)]
pub static hands_map_len: usize = REPORT_MAP.len();

static mut LINE: [u8; 512] = [0; 512];
static mut PLACES: [Point; POINTS] = [Point { x: 0., y: 0. }; POINTS];
static mut PLAY: Option<Play<'static>> = None;
static mut HELD: Option<Point> = None; // where a finger is still down
static mut ON: [Point; POINTS] = [Point { x: 0., y: 0. }; POINTS]; // a drag's places from there

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_start(line: *const c_char, width: usize, height: usize, turn: i32) -> *const c_char {
    let line = CStr::from_ptr(line).to_bytes();
    PLAY = None;
    let kept = &mut *addr_of_mut!(LINE);
    let Some(kept) = kept.get_mut(..line.len()) else { return c"too long".as_ptr() };
    kept.copy_from_slice(line);
    let screen = Screen { width: width as f32, height: height as f32, turn: turn as u8 };
    let play = core::str::from_utf8(kept).map_err(|_| c"not UTF-8").and_then(|l| {
        if l == "lift" {
            return HELD.ok_or(c"no finger is held down").and_then(|at| Play::new(Action::Hold { at, ms: 1 }, screen));
        }
        let action = hands::parse(l, &mut *addr_of_mut!(PLACES))?;
        match (action, HELD) {
            (Action::Drag { points, ms, keep, .. }, Some(at)) => {
                let on = &mut *addr_of_mut!(ON);
                let places = on.get_mut(..=points.len()).ok_or(c"a drag needs 2 to 8 places")?;
                places[0] = at;
                places[1..].copy_from_slice(points);
                Play::new(Action::Drag { points: places, hold: 0, ms, keep }, screen)
            }
            (action, _) => Play::new(action, screen),
        }
    });
    match play {
        Ok(p) => {
            HELD = None;
            PLAY = Some(p);
            core::ptr::null()
        }
        Err(e) => e.as_ptr(),
    }
}

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_late() {
    if let Some(p) = (*addr_of_mut!(PLAY)).as_mut() {
        p.late()
    }
}

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_next(out: *mut Report) -> bool {
    let play = &mut *addr_of_mut!(PLAY);
    match play.as_mut().and_then(|p| p.next()) {
        Some(r) => {
            *out = Report { at: r.at, id: r.id, len: r.len, data: r.data };
            true
        }
        None => {
            if let Some(at) = play.as_ref().and_then(|p| p.kept()) {
                HELD = Some(at);
            }
            false
        }
    }
}

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_held() -> bool {
    let held = HELD;
    held.is_some()
}

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_forget() {
    HELD = None;
}
