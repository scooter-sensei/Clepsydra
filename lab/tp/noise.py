#!/usr/bin/env python3
"""lab/tp/noise.py: the noise floor from an A/A readings file (one binary against itself, pair.sh's lines).

  noise.py <aa-file> <n>        G's band and each flood's floor for readings of n pairs a flood
  noise.py <aa-file> pick <w>   the smallest n of 12, 16, 24, 32, 48, 64, 96 whose G band is no wider than +-w
                                (half its width), else 96; then its band and floors

G is the geometric mean of the six floods' median ratios. Its band is G's 2.5th and 97.5th percentiles over
10,000 bootstrap resamples (seed 1) of n pairs a flood drawn from the A/A ratios; a flood's floor is its median's
percentile 2.5/6 (one-sided, split across the six floods), below which a stage made that flood worse.
"""
import math
import random
import sys

FLOODS = ["heavy1x", "heavy2x", "heavy4x", "heavy8x", "heavy16x", "light16x"]
NS = [12, 16, 24, 32, 48, 64, 96]
B = 10000


def load(path):
    r = {f: [] for f in FLOODS}
    for line in open(path):
        t = line.split()
        if len(t) < 8 or t[2] not in r:
            continue
        r[t[2]].append(float(t[-1].split("=")[1]))
    for f in FLOODS:
        if not r[f]:
            sys.exit(f"noise: no pairs for {f} in {path}")
    return r


def median(x):
    s = sorted(x)
    k = len(s)
    return s[k // 2] if k % 2 else (s[k // 2 - 1] + s[k // 2]) / 2


def quantile(xs, p):
    s = sorted(xs)
    return s[min(len(s) - 1, int(p * len(s)))]


def band(r, n):
    rng = random.Random(1)
    gs, per = [], {f: [] for f in FLOODS}
    for _ in range(B):
        lg = 0.0
        for f in FLOODS:
            src = r[f]
            m = median([src[rng.randrange(len(src))] for _ in range(n)])
            per[f].append(m)
            lg += math.log(m)
        gs.append(math.exp(lg / len(FLOODS)))
    return quantile(gs, 0.025), quantile(gs, 0.975), {f: quantile(per[f], 0.025 / len(FLOODS)) for f in FLOODS}


def report(r, n):
    lo, hi, floors = band(r, n)
    print(f"n={n} G lo={lo:.4f} hi={hi:.4f} half={(hi - lo) / 2:.4f}")
    for f in FLOODS:
        print(f"{f} floor={floors[f]:.4f} aa_pairs={len(r[f])} aa_median={median(r[f]):.4f}")


def main():
    if len(sys.argv) == 3:
        report(load(sys.argv[1]), int(sys.argv[2]))
    elif len(sys.argv) == 4 and sys.argv[2] == "pick":
        r, w = load(sys.argv[1]), float(sys.argv[3])
        for n in NS:
            lo, hi, _ = band(r, n)
            print(f"try n={n} half={(hi - lo) / 2:.4f}")
            if (hi - lo) / 2 <= w:
                break
        report(r, n)
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    main()
