//! The Rust parts for the C side; include/video.h describes them.
#![no_std]
use core::ffi::c_void;
use core::ptr::addr_of_mut;
use h264::{Decoder, Error, Size, Team, WorkMemory};
use ts::{Got, Unpacker};

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    extern "C" {
        fn abort() -> !;
    }
    unsafe { abort() }
}

static mut WORK: WorkMemory = WorkMemory::new();
static mut DECODER: Option<Decoder<'static>> = None;
static mut UNPACKER: Unpacker = Unpacker::new();

type Work<'a> = &'a mut (dyn FnMut() + Send);
/// The board's two processors, see crew.c.
struct Crew;
impl Team for Crew {
    fn both(&self, mut other: Work, here: Work) {
        unsafe extern "C" fn run(work: *mut c_void) {
            (*(work as *mut Work))()
        }
        // SAFETY: `other` lives until crew_wait has returned.
        unsafe { crew_other(run, &mut other as *mut Work as *mut c_void) };
        here();
        unsafe { crew_wait() };
    }
}

extern "C" {
    fn crew_start();
    fn crew_other(run: unsafe extern "C" fn(*mut c_void), arg: *mut c_void);
    fn crew_wait();
    fn video_room(len: *mut usize) -> *mut u8;
    fn video_got(len: usize);
}

#[no_mangle]
pub unsafe extern "C" fn video_rtp(p: *const u8, len: usize) -> u32 {
    let u = &mut *addr_of_mut!(UNPACKER);
    let room = || {
        let mut len = 0;
        let p = video_room(&mut len);
        core::slice::from_raw_parts_mut(p, len)
    };
    u.rtp(core::slice::from_raw_parts(p, len), room, |g| match g {
        Got::Picture(len) => video_got(len),
        Got::Loss => video_got(0),
    });
    u.lost
}

#[no_mangle]
pub unsafe extern "C" fn dec_new(a: *mut u8, b: *mut u8, len: usize) {
    crew_start();
    let pic = |p| core::slice::from_raw_parts_mut(p, len);
    DECODER = Some(Decoder::new(pic(a), pic(b), &mut *addr_of_mut!(WORK), &Crew));
}

#[no_mangle]
pub unsafe extern "C" fn dec_frame(d: *const u8, len: usize) -> i32 {
    let dec = (*addr_of_mut!(DECODER)).as_mut().unwrap();
    let mut result = 0;
    h264::nals(core::slice::from_raw_parts(d, len), |nal| match dec.decode(nal) {
        Ok(true) => result = 1,
        Ok(false) => {}
        Err(Error::NeedKey) => result = -1,
        Err(Error::Damaged) => result = -2,
        Err(Error::Unsupported(_)) => result = -3,
    });
    result
}

#[no_mangle]
pub unsafe extern "C" fn dec_changed() -> usize {
    (*addr_of_mut!(DECODER)).as_ref().unwrap().changed()
}

#[no_mangle]
pub unsafe extern "C" fn dec_size(width: *mut usize, height: *mut usize) -> bool {
    let size = (*addr_of_mut!(DECODER)).as_ref().unwrap().visible();
    (*width, *height) = (size.width, size.height);
    size.width > 0
}

#[no_mangle]
pub unsafe extern "C" fn dec_jpeg(quality: i32, out: *mut u8, len: usize) -> usize {
    let dec = (*addr_of_mut!(DECODER)).as_ref().unwrap();
    let ((p, s), Size { width, height }) = (dec.picture(), dec.visible());
    if width == 0 {
        return 0;
    }
    jpeg::encode(p, s.width / 16, jpeg::Area { x: 0, y: 0, width, height }, quality, core::slice::from_raw_parts_mut(out, len), |a, b| Crew.both(a, b)).unwrap_or(0)
}

/// Works in `memory`, of 2 * LOOK bytes.
#[no_mangle]
#[inline(never)]
#[link_section = ".cold"]
pub unsafe extern "C" fn dec_moved(memory: *mut u8) -> bool {
    let dec = (*addr_of_mut!(DECODER)).as_ref().unwrap();
    let ((p, s), size) = (dec.picture(), dec.visible());
    let [seen, room] = &mut *(memory as *mut [[u8; look::POINTS]; 2]);
    size.width > 0 && look::moved(p, s.width / 16, (size.width, size.height), seen, room)
}

#[no_mangle]
#[link_section = ".cold"]
pub extern "C" fn look_wait(now: i64, began: i64, ended: i64, changed: i64) -> i32 {
    match look::wait(now, began, ended, changed) {
        look::Wait::Longer => 0,
        look::Wait::Rest => 1,
        look::Wait::Restless => 2,
    }
}
const _: () = assert!(look::POINTS == 160 * 120); // LOOK in video.h

mod touch;
