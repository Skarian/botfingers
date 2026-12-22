//! dec IN.h264 [OUT.yuv]: decodes a file and says how long it took. Pictures that cannot be decoded
//! are written as zeros.
use std::io::Write;

fn main() {
    let a: Vec<String> = std::env::args().collect();
    let mut d = std::fs::read(&a[1]).unwrap();
    let mut out = a.get(2).map(|p| std::io::BufWriter::new(std::fs::File::create(p).unwrap()));
    let (mut p, mut q) = (vec![0; h264::MAX_BLOCKS * 384], vec![0; h264::MAX_BLOCKS * 384]);
    let mut fast = Box::new(h264::WorkMemory::new());
    let mut dec = h264::Decoder::new(&mut p, &mut q, &mut fast);
    let (mut n, mut bad, mut time) = (0, 0, std::time::Duration::ZERO);
    h264::nals(&mut d, |nal| {
        let t = std::time::Instant::now();
        let r = dec.decode(nal);
        time += t.elapsed();
        match r {
            Ok(true) => {
                n += 1;
                if let Some(o) = &mut out {
                    o.write_all(dec.picture().0).unwrap();
                }
            }
            Ok(false) => {}
            Err(e) => {
                bad += 1;
                if let Some(o) = &mut out {
                    o.write_all(&vec![0; dec.picture().0.len()]).unwrap();
                }
                if bad < 5 {
                    println!("after picture {n}: {e:?}");
                }
            }
        }
    });
    println!("{n} pictures, {bad} errors, {:.3} ms each", time.as_secs_f64() * 1e3 / n.max(1) as f64);
}
