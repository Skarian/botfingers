//! The decoder for the C side of the test.
#![no_std]
use core::ptr::addr_of_mut;
use h264::{Decoder, Error, WorkMemory};

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    extern "C" {
        fn abort() -> !;
    }
    unsafe { abort() }
}

static mut WORK: WorkMemory = WorkMemory::new();
static mut DECODER: Option<Decoder<'static>> = None;

/// Starts over with two pictures of `len` bytes. The other functions need this first.
#[no_mangle]
pub unsafe extern "C" fn dec_new(a: *mut u8, b: *mut u8, len: usize) {
    WORK = WorkMemory::new();
    let pic = |p| core::slice::from_raw_parts_mut(p, len);
    DECODER = Some(Decoder::new(pic(a), pic(b), &mut *addr_of_mut!(WORK)));
}

/// 1: a new picture, 0: none yet, -1: a key frame is needed, -2: damaged, -3: not supported.
#[no_mangle]
pub unsafe extern "C" fn dec_frame(d: *mut u8, len: usize) -> i32 {
    let dec = (*addr_of_mut!(DECODER)).as_mut().unwrap();
    let mut result = 0;
    h264::nals(core::slice::from_raw_parts_mut(d, len), |nal| match dec.decode(nal) {
        Ok(true) => result = 1,
        Ok(false) => {}
        Err(Error::NeedKey) => result = -1,
        Err(Error::Damaged) => result = -2,
        Err(Error::Unsupported(_)) => result = -3,
    });
    result
}

/// The last picture, and how many of its macroblocks changed.
#[no_mangle]
pub unsafe extern "C" fn dec_picture(len: *mut usize, changed: *mut usize) -> *const u8 {
    let dec = (*addr_of_mut!(DECODER)).as_ref().unwrap();
    *changed = dec.changed().iter().filter(|&&c| c != 0).count();
    let (p, _) = dec.picture();
    *len = p.len();
    p.as_ptr()
}

/// The last picture, or the part of it from (x, y), as a JPEG. Returns its length, 0 if it does not fit.
#[no_mangle]
pub unsafe extern "C" fn dec_jpeg(x: usize, y: usize, width: usize, height: usize, quality: i32, out: *mut u8, len: usize) -> usize {
    let dec = (*addr_of_mut!(DECODER)).as_ref().unwrap();
    let (p, s) = dec.picture();
    let area = jpeg::Area { x, y, width, height };
    jpeg::encode(p, s.width / 16, area, quality, core::slice::from_raw_parts_mut(out, len)).unwrap_or(0)
}
