//! A US keyboard.

const SHIFT: u8 = 2;

/// The key of a printable character: its modifiers and usage.
#[cfg_attr(target_os = "none", link_section = ".cold")]
pub(crate) fn letter(c: u8) -> Option<(u8, u8)> {
    const MARKS: &[u8] = b"-=[]\\\0;'`,./"; // usages from 0x2d
    const SHIFTED: &[u8] = b"_+{}|\0:\"~<>?";
    let mark = |marks: &[u8]| marks.iter().position(|&m| m == c && c != 0).map(|i| 0x2d + i as u8);
    Some(match c {
        b'a'..=b'z' => (0, c - b'a' + 4),
        b'A'..=b'Z' => (SHIFT, c - b'A' + 4),
        b'1'..=b'9' => (0, c - b'1' + 0x1e),
        b'0' => (0, 0x27),
        b' ' => (0, 0x2c),
        _ => match (mark(MARKS), mark(SHIFTED), b"!@#$%^&*()".iter().position(|&m| m == c)) {
            (Some(k), ..) => (0, k),
            (_, Some(k), _) => (SHIFT, k),
            (.., Some(i)) => (SHIFT, 0x1e + i as u8),
            _ => return None,
        },
    })
}

/// Such as `enter` or `ctrl+shift+a`.
#[cfg_attr(target_os = "none", link_section = ".cold")]
pub(crate) fn combination(name: &str) -> Option<(u8, u8)> {
    let (mut modifiers, mut usage) = (0, 0);
    for part in name.split('+') {
        let m = match part {
            "ctrl" => 1,
            "shift" => SHIFT,
            "alt" => 4,
            "cmd" => 8,
            _ => 0,
        };
        modifiers |= m;
        if m != 0 {
            continue;
        }
        if usage != 0 {
            return None;
        }
        usage = match part {
            "enter" => 0x28,
            "esc" => 0x29,
            "backspace" => 0x2a,
            "tab" => 0x2b,
            "space" => 0x2c,
            "right" => 0x4f,
            "left" => 0x50,
            "down" => 0x51,
            "up" => 0x52,
            _ if part.len() == 1 => {
                let (m, k) = letter(part.as_bytes()[0])?;
                modifiers |= m;
                k
            }
            _ => return None,
        };
    }
    Some((modifiers, usage))
}
