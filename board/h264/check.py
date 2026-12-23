"""Compares the decoder with ffmpeg, picture by picture: check.py [CLIP.h264 ...]
Without clips it makes its own, which use everything the decoder knows. Needs ffmpeg with libx264."""
import itertools, pathlib, subprocess, sys, tempfile

here = pathlib.Path(__file__).parent
BASE = "ref=1:bframes=0:weightp=0:threads=1:sliced-threads=0:partitions=all:8x8dct=1"
CLIPS = {
    "test picture": ("testsrc2=s=640x368:r=30", "subme=9:me=umh:crf=20:keyint=20"),
    "low quality": ("testsrc2=s=640x368:r=30", "crf=45:keyint=25"),
    "highest quality": ("testsrc2=s=320x192:r=30", "qp=1"),
    "zoom": ("mandelbrot=s=640x368:r=30", "subme=9:crf=23"),
    "without 8x8": ("mandelbrot=s=640x368:r=30", "8x8dct=0:subme=9:crf=23"),
    "filter offsets": ("mandelbrot=s=640x368:r=30", "deblock=-3,4:chroma-qp-offset=-5:crf=28"),
    "filter off": ("mandelbrot=s=640x368:r=30", "no-deblock=1:crf=28"),
    "slices": ("mandelbrot=s=640x368:r=30", "slices=5:crf=28"),
    "short slices": ("testsrc2=s=640x368:r=30", "slice-max-mbs=37:crf=30"),
    "cut off": ("testsrc2=s=486x270:r=30", "crf=26"),
    "scrolling": ("testsrc2=s=640x368:r=30,scroll=v=0.03:h=0.007", "me=umh:merange=64:crf=26"),
    "noise": ("nullsrc=s=320x192:r=30,geq=random(1)*255:128+random(2)*60:128", "qp=1:8x8dct=0"),
}

def decode(clip, out):
    exe = here / "target/checked/examples/dec"
    return subprocess.run([exe, clip, out], capture_output=True, text=True, check=True).stdout.strip().splitlines()[-1]

def check(name, clip, work):
    said = decode(clip, work / "ours.yuv")
    subprocess.run(["ffmpeg", "-v", "quiet", "-y", "-flags2", "+ignorecrop", "-i", clip, "-fps_mode", "passthrough",
                    "-f", "rawvideo", "-pix_fmt", "yuv420p", work / "ref.yuv"], check=True)
    size = subprocess.run(["ffprobe", "-v", "quiet", "-show_entries", "stream=width,height", "-of", "csv=p=0", clip],
                          capture_output=True, text=True).stdout.split("\n")[0].split(",")
    n = eval("(({}+15)//16)*(({}+15)//16)*384".format(*size))
    ours, ref = (work / "ours.yuv").read_bytes(), (work / "ref.yuv").read_bytes()
    pairs = [(ours[i:i + n], ref[i:i + n]) for i in range(0, max(len(ours), len(ref)), n)]
    refused = sum(not any(a) for a, _ in pairs)
    wrong = [i for i, (a, b) in enumerate(pairs) if a != b and any(a)]
    print(f"{'WRONG' if wrong else 'ok':5} {name}: {len(pairs)} pictures, {refused} refused, wrong {wrong[:5]}; {said}")
    return not wrong

subprocess.run(["cargo", "build", "-q", "--profile", "checked", "--example", "dec"], cwd=here, check=True)
with tempfile.TemporaryDirectory() as t:
    work, good = pathlib.Path(t), True
    for clip in sys.argv[1:]:
        good &= check(pathlib.Path(clip).name, clip, work)
    if not sys.argv[1:]:
        for dense, (name, (source, options)) in itertools.product((0, 1), CLIPS.items()):
            clip = work / "clip.h264"
            subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", source, "-t", "1.5", "-pix_fmt", "yuv420p",
                            "-c:v", "libx264", "-x264-params", f"{BASE}:cabac={dense}:{options}", clip], check=True)
            good &= check(name + (", dense" if dense else ""), clip, work)
        # Damaged data may give wrong pictures, but must never crash or hang.
        import random
        rnd = random.Random(1)
        source = CLIPS["zoom"]
        for dense in (0, 1):
            subprocess.run(["ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", source[0], "-t", "1", "-pix_fmt", "yuv420p", "-c:v",
                            "libx264", "-x264-params", f"{BASE}:cabac={dense}:{source[1]}:keyint=5", clip], check=True)
            whole = clip.read_bytes()
            for _ in range(300):
                d = bytearray(whole)
                for _ in range(rnd.choice([1, 5, 100])):
                    d[rnd.randrange(len(d))] = rnd.randrange(256)
                clip.write_bytes(d)
                decode(clip, work / "ours.yuv")
            print("ok    300 damaged clips" + (", dense" if dense else ""))
sys.exit(not good)
