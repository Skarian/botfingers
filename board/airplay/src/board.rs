//! include/airplay.h
use crate::video::{Cipher, Got, Video, Want};
use crate::{talk, Receiver, Talk};
use core::ffi::{c_char, CStr};
use core::ptr::{addr_of_mut, null_mut};
use core::slice::{from_raw_parts, from_raw_parts_mut};

#[panic_handler]
fn panic(_: &core::panic::PanicInfo) -> ! {
    extern "C" {
        fn abort() -> !;
    }
    unsafe { abort() }
}

#[repr(C)]
pub struct Us {
    name: *const c_char,
    id: *const c_char,
    width: u16,
    height: u16,
    timing_port: u16,
    video_port: u16,
    sound_ports: [u16; 2],
    fps: u8,
}
#[repr(C)]
pub struct News {
    timing: u16,
    video: bool,
    ended: bool,
}

extern "C" {
    fn air_key(key: *const u8);
    fn air_cipher(counter: *const u8, data: *mut u8, len: usize);
    fn video_room(len: *mut usize) -> *mut u8;
    fn video_got(len: usize);
}
struct Hardware;
impl Cipher for Hardware {
    fn apply(&mut self, counter: &[u8; 16], data: &mut [u8]) {
        unsafe { air_cipher(counter.as_ptr(), data.as_mut_ptr(), data.len()) }
    }
}

static mut TALK: Talk = Talk::new();
static mut VIDEO: Video = Video::new([0; 16]);
static mut FIRST: [u8; 16] = [0; 16];

unsafe fn text<'a>(s: *const c_char) -> &'a str {
    CStr::from_ptr(s).to_str().unwrap_or("?")
}
unsafe fn receiver<'a>(us: *const Us) -> Receiver<'a> {
    let u = &*us;
    let Us { width, height, fps, timing_port, video_port, sound_ports, .. } = *u;
    Receiver { name: text(u.name), id: text(u.id), width, height, fps, timing_port, video_port, sound_ports }
}

#[no_mangle]
pub unsafe extern "C" fn air_service(us: *const Us, sound: bool, each: extern "C" fn(*const u8, usize, *const u8, usize)) {
    talk::service(&receiver(us), sound, |k, v| each(k.as_ptr(), k.len(), v.as_ptr(), v.len()));
}

#[no_mangle]
pub unsafe extern "C" fn air_begin() {
    TALK = Talk::new();
}

#[no_mangle]
pub unsafe extern "C" fn air_length(d: *const u8, len: usize) -> usize {
    talk::length(from_raw_parts(d, len))
}

#[no_mangle]
pub unsafe extern "C" fn air_answer(us: *const Us, request: *const u8, len: usize, out: *mut u8, cap: usize, news: *mut News) -> usize {
    let talk = &mut *addr_of_mut!(TALK);
    let Some((n, said)) = talk.answer(&receiver(us), from_raw_parts(request, len), from_raw_parts_mut(out, cap)) else { return 0 };
    *news = News { timing: said.timing.unwrap_or(0), video: said.video.is_some(), ended: said.ended };
    if let Some((key, first)) = said.video {
        air_key(key.as_ptr());
        FIRST = first;
    }
    n
}

#[no_mangle]
pub unsafe extern "C" fn air_video() {
    VIDEO = Video::new(FIRST);
}

unsafe fn room<'a>() -> &'a mut [u8] {
    let mut len = 0;
    let p = video_room(&mut len);
    if len == 0 {
        return &mut [];
    }
    from_raw_parts_mut(p, len)
}

#[no_mangle]
pub unsafe extern "C" fn air_want(len: *mut usize) -> *mut u8 {
    let d = match (*addr_of_mut!(VIDEO)).want() {
        Want::Here(d) => d,
        Want::Room(from, n) => {
            let room = room();
            if room.is_empty() {
                return null_mut();
            }
            let end = room.len().min(from + n);
            &mut room[from.min(end)..end]
        }
    };
    *len = d.len();
    d.as_mut_ptr()
}

#[no_mangle]
pub unsafe extern "C" fn air_got(len: usize) -> bool {
    match (*addr_of_mut!(VIDEO)).got(len, &mut Hardware, room()) {
        Got::More => {}
        Got::Picture(n) => video_got(n),
        Got::Lost => video_got(0),
        Got::Broken => return false,
    }
    true
}

#[no_mangle]
pub unsafe extern "C" fn air_time() -> u64 {
    (*addr_of_mut!(VIDEO)).taken
}

#[no_mangle]
pub unsafe extern "C" fn air_skips() -> u32 {
    (*addr_of_mut!(VIDEO)).skips
}
