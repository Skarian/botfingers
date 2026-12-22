"""Compares the checksums in the board's log with ffmpeg's pictures: check.py CLIP LOG"""
import re, subprocess, sys, zlib
import numpy as np

clip, log = sys.argv[1:]
raw = subprocess.run(["ffmpeg", "-v", "quiet", "-flags2", "+ignorecrop", "-i", clip, "-fps_mode", "passthrough", "-f", "rawvideo",
                      "-pix_fmt", "yuv420p", "-"], capture_output=True).stdout
size = subprocess.run(["ffprobe", "-v", "quiet", "-show_entries", "stream=width,height", "-of", "csv=p=0", clip],
                      capture_output=True, text=True).stdout.split("\n")[0].split(",")
wide, high = ((int(v) + 15) // 16 for v in size)
n = wide * high * 384

def blocks(p):  # the decoder keeps a picture macroblock by macroblock
    p, parts, at = np.frombuffer(p, np.uint8), [], 0
    for k in (16, 8, 8):
        parts.append(p[at:at + wide * high * k * k].reshape(high, k, wide, k).swapaxes(1, 2).reshape(wide * high, k * k))
        at += wide * high * k * k
    return np.concatenate(parts, 1).tobytes()
got = {int(i): int(c, 16) for i, c in re.findall(r"crc (\d+) ([0-9a-f]{8})", open(log, errors="replace").read())}
bad = [i for i, c in got.items() if zlib.crc32(blocks(raw[i * n:i * n + n])) != c]
print(f"{len(got)} pictures decoded, {len(got) - len(bad)} identical to ffmpeg, different: {bad[:10]}")
