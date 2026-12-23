//! include/hands.h
use core::ffi::{c_char, CStr};
use core::ptr::addr_of_mut;
use hands::{Play, Point, Screen, Turned, POINTS, REPORT_MAP};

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

#[no_mangle]
#[link_section = ".cold"]
pub unsafe extern "C" fn hands_start(line: *const c_char, width: usize, height: usize, turned: i32) -> *const c_char {
    let line = CStr::from_ptr(line).to_bytes();
    PLAY = None;
    let kept = &mut *addr_of_mut!(LINE);
    let Some(kept) = kept.get_mut(..line.len()) else { return c"too long".as_ptr() };
    kept.copy_from_slice(line);
    let turned = match turned {
        0..=3 => Turned::By(turned as u8),
        -1 => Turned::Never,
        _ => Turned::Unknown,
    };
    let screen = Screen { width: width as f32, height: height as f32, turned };
    let play = core::str::from_utf8(kept).map_err(|_| c"not UTF-8").and_then(|l| {
        hands::parse(l, &mut *addr_of_mut!(PLACES)).and_then(|a| Play::new(a, screen))
    });
    match play {
        Ok(p) => {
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
    match (*addr_of_mut!(PLAY)).as_mut().and_then(|p| p.next()) {
        Some(r) => {
            *out = Report { at: r.at, id: r.id, len: r.len, data: r.data };
            true
        }
        None => false,
    }
}
