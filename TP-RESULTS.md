# Throughput lab 2026-12

Branch `lab/tp-2026-12` from `lab/sw-2026-11` (e6646c1); instruments at e4cc28f. Goal: Clepsydra
(`tfdrip,tfregrow`) at 12 threads as fast as the head-to-head's exact map (the Rust DashMap runner) on all six
floods, every target kept: the median of at least 10 alternating t12 pairs, stack/map at or above 1.00 on each
flood. The design read for this part: `~/lab-tp-out/cplus-design.md` (the lean path), stages S0-S2.

## Host

Ryzen host: AMD Ryzen 5 4600H under WSL2 (6 cores, 12 threads, L2 512 KB a core, L3 4 MB), Go 1.24.7
(`GOTOOLCHAIN=local`), transparent huge pages "madvise". The map runner and the six traces are pinned
(`lab/tp/pinned.txt`, checked by `lab/tp/pinned.sh check` before every set).

## The base

e4cc28f: e6646c1 and this lab's instruments (`h2h split`, `tpcount`, the snapshot check), whose outputs equal
e6646c1's in all three builds. G0's stored outputs and known failures are in `lab/tp/expected-<build>/`; its
speed targets in `lab/tp/g0-speed.txt` (target 8: 88-90 ns default, 96 ns `tfdrip,tfregrow`; target 9: 1.65-1.70
µs; the distinguisher's bar 52%).

## Gates

Each stage, before its reading, through `lab/tp/gates.sh` (G0-G8 of the throughput design):

- G1-G3: `equal suites snap` in the default, `tfdrip` and `tfdrip,tfregrow` builds against G0's outputs, byte for
  byte; the unit suites fail G0's known failures alone. S1 moves the stash gate, which the snapshot stores: its
  snapshots are judged by the restored filters' answers.
- G4: `Bytes()` and `MaxTick` unchanged; the bytes outside `Bytes()` (lock and counter padding, huge pages'
  resident slack) reported.
- G5: `short` in `tfdrip,tfregrow` and `shortd` in the default build per stage; `full` and `fulld` on the last
  stack.
- G6: the TLA+ model covering each changed protocol, run within the hour.
- G7: `perf` (CheckAndTouchHit, CheckAndTouchBatch, CheckAndTouchMissInsert medians at most 1.05 of the base's;
  target 8 absolute where the base meets it) and `tail` (target 11, reported).
- G8: `ct` on target 13's row as the paper reads it (`docs/paper/07-evaluation.md`): Touch at the fixed 1 µs pad,
  dithered; its distinguisher within G0's range, or at most 52%, and the pad within 1 µs (target 12). The AutoPad
  rows (Count's tracked pad, which follows Count's own speed) are reported beside it.

## Reading method

- `lab/tp/set.sh <a> <b> <n>`: `quiet.sh` and `pinned.sh check` once, then `pair.sh`'s n alternating t12 pairs
  on each flood (a first on odd pairs, b on even ones), then `median.awk`.
- G: the geometric mean of the six floods' median ratios.
- The noise floor: the base against itself (two builds of e4cc28f, byte-identical binaries), 48 pairs a
  flood (`lab/tp/readings/aa.txt`). `lab/tp/noise.py aa.txt pick 0.02` picks the pairs a stage reading takes,
  the smallest count whose G band is no wider than ±0.02 (a stage worth keeping gains at least 2%):

| flood | A/A median (48 pairs) | A/A range | floor at 12 pairs |
|---|---|---|---|
| heavy1x | 0.9944 | 0.7415-2.0701 | 0.9280 |
| heavy2x | 0.9891 | 0.6848-1.6987 | 0.8958 |
| heavy4x | 0.9950 | 0.3750-1.4074 | 0.9593 |
| heavy8x | 0.9979 | 0.7878-2.1006 | 0.9640 |
| heavy16x | 0.9933 | 0.7982-1.1837 | 0.9856 |
| light16x | 1.0002 | 0.9765-1.1235 | 0.9895 |

  G over the 48 pairs: 0.9950. At 12 pairs a flood, G's band is 0.9815-1.0095 (±0.0140), inside ±0.02 at the
  first count tried: stage readings take 12 pairs a flood.
- M8 puts some of S0's tables on huge pages, and how much varies from run to run (4-8 MB of the flood's 8 MB
  as first built, 08eab75). S0 against itself (two builds of 08eab75 `tfdrip,tfregrow`, 48 pairs on heavy16x and
  light16x, `lab/tp/readings/s0a-s0b.txt`), drawn per flood as `noise.py` draws (10,000 resamples, seed 1): floors
  at 12 pairs 0.9927 heavy16x and 0.9884 light16x, against the base's 0.9855 and 0.9894 by the same draw. The
  floors above stand for S0. Only that file's ratios are read, never its speeds against the base's.

## The rule (S0, S1, S2)

Committed before any stage's reading.

- A stage is read against the last kept stage (`set.sh <stage> <last kept> 12`) and against the map
  (`set.sh <stage> map 12`).
- **Kept** if all three hold: its gates pass; its G against the last kept stage is at or above 1.0095; no flood's
  median is below that flood's floor (the table above: the median's 0.42nd percentile under no effect, a flood
  made worse beyond the noise).
- **Dropped** otherwise: listed with its readings; the next stage stacks on what was kept.
- Reported beside G for each stage: each flood's median, range and pairs at or above 1.00, against the last kept
  stage and against the map.
- The bar: on the last kept stack, read against the map at 12 pairs a flood, every flood's median at or
  above 1.00.
- One thread: 3 pairs a flood against the map (`TP_PASS=t1`), reported, not judged.

## Readings

(none yet)
