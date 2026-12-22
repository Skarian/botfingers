"""Shows where the time went, from the samples in the board's log: profile.py LOG [ADDR2LINE]"""
import collections, re, subprocess, sys, pathlib

log = open(sys.argv[1], errors="replace").read()
tool = sys.argv[2] if len(sys.argv) > 2 else "xtensa-esp32s3-elf-addr2line"
pcs = [w for line in re.findall(r"^pc (.*)", log, re.M) for w in line.split() if len(w) == 8]
elf = pathlib.Path(__file__).parent / "build/decode_test.elf"
unique = sorted(set(pcs))
out = subprocess.run([tool, "-e", elf, "-f", "-C", "-i", "-a"], input="\n".join("0x" + p for p in unique), capture_output=True, text=True).stdout
where, key = {}, None
for line in out.splitlines():
    if re.fullmatch(r"0x[0-9a-f]{8}", line):
        key = line[2:]
        where[key] = []
    else:
        where[key].append(line.strip())
functions, lines = collections.Counter(), collections.Counter()
for p in pcs:
    w = where.get(p, ["?", "?"])
    # The inlined chain runs from the inside out: name it by the last function of the decoder's own.
    chain = [(w[i], re.sub(r".*[\\/]", "", w[i + 1]).split(" ")[0]) for i in range(0, len(w) - 1, 2)]
    own = [c for c in chain if re.match(r"(maker|pixels|cavlc|bits|lib)\.rs", c[1])]
    functions[re.sub(r"::h[0-9a-f]{16}|<.*?>", "", (own or chain)[0][0])] += 1
    lines[(own or chain)[0][1]] += 1
print(len(pcs), "samples")
for c in (functions, lines):
    print("  ".join(f"\n{n / len(pcs):6.1%} {k}" for k, n in c.most_common(28)))
