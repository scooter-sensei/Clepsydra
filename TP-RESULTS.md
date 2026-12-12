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

## The rule (S3, S4, S5)

Committed before any of these stages' readings, from S0-S2's rule with the same numbers. The stages are
`parity-design.md`'s: the fast overflow scan, the one-step repeat, the full-line bits.

- A stage is read against the last kept stage (`set.sh <stage> <last kept> 12`) and against the map
  (`set.sh <stage> map 12`).
- **Kept** if its gates pass and `lab/tp/verdict.sh` says kept on its reading against the last kept stage: G at or
  above 1.0095, and no flood's median below its floor (the table above).
- **Dropped** otherwise: listed with its readings; the next stage stacks on what was kept. A stage dropped in Go is not
  ported to Rust.
- **The gates** are S0-S2's, plus `tallies` in G1: the one-thread Upper fuzzer's cases 1-60, run one at a time, each
  case's summary line equal to S2's (`lab/tp/expected-<build>/tallies.txt`). Run in parallel, the fuzzer's case count
  follows thread timing, so its totals vary from run to run; one case at a time, each line repeats exactly.
- **The full-line bits** grow `Bytes()`, so their stage's G1 (`equal`, `tallies`) runs with the bits left out of
  `Bytes()` (tag `tpnolinebytes`, a lab instrument), and targets 5 and 6 are judged on the real `Bytes()`.
- Reported beside G for each stage: each flood's median, range and pairs at or above 1.00, against the last kept
  stage and against the map.
- **Stop 1** reports the last kept Go stack against the map (its own reading's 12 pairs a flood), not judged: the bar
  is read in Rust.
- One thread: 3 pairs a flood against the map (`TP_PASS=t1`), reported, not judged.

## Readings

The stages as read, each stacked on the one before (`lab/tp-s0`, `lab/tp-s1`, `lab/tp-s2`; binaries
`tfdrip,tfregrow`, `CGO_ENABLED=0`). Their code is on those local branches, not on this one: kept means it
stays on the stack for the next stage's reading, not that it is adopted.

- **S0** (c9f221c): huge pages for the table, the overflow table, the hot entries and the stash, on fresh and
  reused heap memory and to the last partial huge page (M8: c5dec17, d1b5af0, 2651818); the hot path's small
  calls inlined without a profile (M9: 08eab75); and ConstantTime's tracked Count pad spun out from where its
  estimate's work is timed (c9f221c), which M8's faster Count made visible.
- **S1** (9704568): the eviction path's counters on lines it already writes, 1,024 stash stripes, the stash gate
  raised per eighth of a horizon (M4: bad0a11); the overflow table's slice code decoded once a pass, its written
  fields off its read line, a floor flag (M3: d49adc3); a busy victim stripe takes an equal-mass candidate, then
  a short spin, before restarting (T1: e273c98); the victim scan skips a candidate that can't be the lightest
  (M7: a1534a0).
- **S2** (417b37a): a recall that finds nothing takes no stash lock outside ConstantTime (M2: a1f5b47,
  `StashScan.tla`); a first touch releases its own stripe once its key is in, before the victim's history goes
  to the stash (M5: 14dacc3, `EarlyRelease.tla`).

### Gates

Every stage passes G1-G8 on these tips:

- **G1-G3.** Answers are byte-equal to G0's in all three builds. S1 and S2 differ only in `tpsnap`'s snapshot
  word, with its answers the same.
- **G4.** `Bytes()` (3,764,736 at capacity 200,000) and `MaxTick` are unchanged. The bytes outside `Bytes()`:
  - S1 takes a Filter from 31,680 B to 164,864 B: 1,024 stash and room stripes of 64 B, plus padded counter lines.
  - The ghost header goes from 104 to 288 B, and moveCount from 24 to 64 B.
  - M8 allocates 4 MB more address space for each table of 1 MB or more (two huge pages of slack). Outside the
    advised range, that slack is written only when the runtime zeroes a reused span. Resident peak on heavy16x:
    322 MB for S0, 321 MB for the base.
  - Huge pages as read: every advised region is on huge pages, the same in every run (S0's flood processes:
    10 MB on heavy1x and heavy16x, 6 MB on light16x). `thp_fault_fallback` stayed 0 before and after every set.
- **G5.** `short` (5) and `shortd` (2) pass for every stage. On S2, `full` passes except `race-full`, which fails
  exactly G0's known `tfdrip` failures with no data race; `fulld` passes.
- **G6.**
  - S1: `TagStripe` and `Relocate`, 25 configurations, each as wanted.
  - S2: those two plus `StashSet`, `StashScan` and `EarlyRelease`, 42 configurations, each as wanted.
- **G7.** Benchmark medians are 0.90-1.01 of the base's. Target 8 (`tfdrip,tfregrow`, Batch) is 89.2 ns for S0,
  92.7 ns for S1 and 90.1 ns for S2, against 96 ns. `tail` passes.
- **G8.** Target 13's row (Touch at the fixed 1 µs pad), over 9 runs for the base and 12 for each stage:
  - Base 50.2-50.6%; S0 50.3-51.1%; S1 50.3-50.6%; S2 50.5-50.9%. All are at most 52%.
  - AutoPad Count: base 50.7-51.6%; S0 50.7-51.4%; S1 50.8-51.2%; S2 50.8-51.5%. No run is over 52%.

### Against the last kept stage (12 pairs a flood, t12)

Median (min-max, pairs at or above 1.00):

| flood | S0 / base | S1 / S0 | S2 / S1 |
|---|---|---|---|
| heavy1x | 0.9959 (0.5201-1.0717, 6) | 1.0347 (0.9400-1.0937, 8) | 1.0162 (0.9146-1.0915, 8) |
| heavy2x | 1.0077 (0.4495-1.1210, 7) | 1.0161 (0.9656-1.1015, 7) | 1.0444 (1.0007-1.0933, 12) |
| heavy4x | 1.0156 (0.6335-1.1807, 10) | 1.0204 (0.9730-1.0388, 11) | 1.0514 (1.0317-1.1012, 12) |
| heavy8x | 1.0278 (0.9986-1.0512, 11) | 1.0452 (1.0251-1.0777, 12) | 1.0554 (1.0350-1.0792, 12) |
| heavy16x | 1.0217 (0.9999-1.0397, 11) | 1.0587 (1.0504-1.0696, 12) | 1.0514 (1.0396-1.0646, 12) |
| light16x | 1.0130 (0.9980-1.1541, 11) | 1.1378 (1.1200-1.2921, 12) | 1.0129 (0.9920-1.0354, 11) |
| **G** | **1.0136** | **1.0514** | **1.0385** |
| verdict | kept | kept | kept |

Each G is at or above 1.0095, and no median is below its flood's floor (`lab/tp/verdict.sh <readings file>`
applies the rule to a file: 12 pairs on each flood, then G and the floors; `verdict_test.sh` checks it on the
A/A). The three Gs multiply to 1.107; that product is not a reading.

### Against the map (12 pairs a flood, t12)

| flood | S0 / map | S1 / map | S2 / map (the bar) | S2 short of 1.00 by |
|---|---|---|---|---|
| heavy1x | 0.6855 (0.6337-0.8315) | 0.6871 (0.6454-0.8213) | 0.7113 (0.6767-0.7651) | x1.41 |
| heavy2x | 0.5422 (0.4984-0.5976) | 0.5453 (0.5069-0.6062) | 0.5554 (0.5148-0.5974) | x1.80 |
| heavy4x | 0.4859 (0.4453-0.5412) | 0.4893 (0.4706-0.5499) | 0.5148 (0.4835-0.5760) | x1.94 |
| heavy8x | 0.5024 (0.4211-0.5967) | 0.5284 (0.4587-0.6347) | 0.5560 (0.4757-0.6306) | x1.80 |
| heavy16x | 0.5034 (0.4125-0.6474) | 0.5673 (0.4653-0.6842) | 0.5595 (0.5268-0.5979) | x1.79 |
| light16x | 0.7005 (0.6077-1.0136) | 0.8228 (0.7591-0.9010) | 0.8479 (0.7435-0.9232) | x1.18 |
| **G** | **0.5635** | **0.5969** | **0.6141** | |

The bar is not met on any flood. On the last kept stack (S2), none of the 72 pairs reaches 1.00; S0 had one
pair, on light16x. Each stage's map set ran in its own minutes, so its column is read against the map, not
against the next column.

### The last kept stack against the base (12 pairs a flood, t12, reported)

S2 read directly against the base (`lab/tp/readings/s2-base.txt`), not judged: median (min-max, pairs at or
above 1.00).

| flood | S2 / base |
|---|---|
| heavy1x | 1.0764 (0.8570-1.7651, 11) |
| heavy2x | 1.0974 (0.9972-1.4974, 11) |
| heavy4x | 1.1426 (0.8116-2.0820, 10) |
| heavy8x | 1.1337 (0.9147-1.1970, 11) |
| heavy16x | 1.1521 (1.1047-1.1707, 12) |
| light16x | 1.1725 (1.0876-1.3261, 12) |
| **G** | **1.1286** |

G's 95% range over this set's pairs is 1.1135-1.1518 (10,000 resamples per flood, seed 1); it does not cover
the drift between sets. The set began 45 s after the guest's boot, and heavy1x's first five pairs ran slow on
both sides; its last seven alone read 1.07.

### One thread (S2 against the map, 3 pairs a flood, reported)

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| S2 / map, t1 | 0.4295 | 0.3265 | 0.2936 | 0.2760 | 0.2764 | 0.3772 | 0.3253 |

Ranges: 0.3908-0.4331, 0.3174-0.3320, 0.2877-0.2964, 0.2701-0.2781, 0.2668-0.2775 and 0.3768-0.3812.
