//! Receives an iPad's or iPhone's screen over AirPlay: the conversation (talk.rs) and the pictures (video.rs). It does no
//! input or output of its own; board.rs is the way in for the board's C side.
//!
//! Ported from UxPlay (<https://github.com/FDH2/UxPlay>), so this folder is under the GPL, version 3 or later: see LICENSE.
//! Copyright of the original: Juho Vähä-Herttua, Florian Draschbacher, F. Duncanh and others; playfair by EstebanKubata.
#![cfg_attr(not(test), no_std)]

#[cfg(target_os = "none")]
mod board;
mod garble;
mod plist;
pub mod playfair;
mod sha512;
pub mod talk;
#[cfg(test)]
mod tests;
mod video;

pub use plist::{Reader, Value};
pub use talk::{length, News, Receiver, Talk};
pub use video::{Cipher, Got, Video, Want, HEADER};
