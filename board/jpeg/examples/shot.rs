//! shot IN.h264 N OUT.jpg X Y W H QUALITY: picture N of a video as a JPEG.
struct Threads;
impl h264::Team for Threads {
    fn both(&self, other: jpeg::Work, here: jpeg::Work) {
        std::thread::scope(|s| {
            s.spawn(other);
            here();
        });
    }
}

fn main() {
    let a: Vec<String> = std::env::args().collect();
    let n = |i: usize| a[i].parse::<usize>().unwrap();
    let d = std::fs::read(&a[1]).unwrap();
    let (mut p, mut q) = (vec![0; h264::MAX_BLOCKS * 384], vec![0; h264::MAX_BLOCKS * 384]);
    let mut fast = Box::new(h264::WorkMemory::new());
    let mut dec = h264::Decoder::new(&mut p, &mut q, &mut fast, &Threads);
    let mut left = n(2) + 1;
    h264::nals(&d, |nal| {
        if left > 0 && dec.decode(nal) == Ok(true) {
            left -= 1;
            if left == 0 {
                let p = dec.picture();
                let mut out = vec![0; 1 << 20];
                let area = jpeg::Area { x: n(4), y: n(5), width: n(6), height: n(7) };
                let t = std::time::Instant::now();
                let len = jpeg::encode(&|at| p.block(at), p.wide, area, n(8) as i32, &mut out, |a, b| h264::Team::both(&Threads, a, b)).unwrap();
                println!("{len} bytes, {:.2} ms", t.elapsed().as_secs_f64() * 1e3);
                std::fs::write(&a[3], &out[..len]).unwrap();
            }
        }
    });
}
