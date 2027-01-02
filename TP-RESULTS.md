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
  on each flood (a first on odd pairs, b on even ones), then `median.awk`. Every reading here was made this way. With
  `TP_WARM=1`, which came later and has made none, an uncounted run of the same arm goes right before each timed one.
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

## The rule (S6)

S6's own rule, for the one-step counting a repeat whose drip field has emptied. It was written after S6's reading and
gates, which had used the rule for S3-S5 as it stands, so S6's result is no test of it: the numbers are that rule's, unchanged, and
what differs is stated here. For a later stage that changes the one-step it holds as written, before that stage's reading.

- **Read** against the last kept stage and against the map, 12 pairs a flood at t12 each, and **kept** as S3-S5 are:
  the gates pass, `lab/tp/verdict.sh` says kept (G at or above 1.0095, no flood's median below its floor).
- **Scope.** Drip builds only. In the default build the stage must change nothing: its G7 medians against the last
  kept stage are reported, and G1-G3 hold there too.
- **G1-G5, G7, G8** as for S3-S5, with G1 built with `tpnolinebytes`.
- **G6** needs no model while the one-step's only write is one 16-byte swap that compares both words and leaves the
  slot in a state today's path also reaches. The stage's record shows that state step by step. A one-step that writes
  anything else, or compares less, needs a model first.
- **In place of the model**, all three:
  - every repeat that meets the one-step's conditions is taken, checked against a second statement of them;
  - the drip log's push tally equals today's path's, touch for touch (`tfpush`);
  - the stage's own code changes, undone or altered one at a time, each fail a test.
- **Shared tags.** `TestAbandonedMoveKeepsCounts` with every cold key on a hot key's tag, 1,500 runs of the stage and
  of the last kept one: reported, with A29's signature checked on every high; any low fails the stage.

## The rule (R3)

The bar's reading in Rust. Written before the reading (2026-12-26) and committed after it, unchanged in what it judges.

- **Before it**, an hour's soak (`TestStressSoak`, `TF_STRESS=1h`) of each language's lab build under its race
  detector, one at a time. It fails on a race report, a test failure, a non-zero exit, or a run that ends before its
  hour. No failure is expected.
- **Arms**: the Rust lab build `rs-r2` (`lab/tp-rust` 5eb8ce9, `tfdrip,tfregrow`; sha256 745a0a23...), not rebuilt,
  against the exact map. The map's runner and the traces are those of `lab/tp/pinned.txt`.
- **Read once**: `set.sh rs:<rs-r2> map 12`, t12, 12 alternating pairs on each of the six floods.
- **Met** only if every flood's median is at or above 1.00, on these 12 pairs alone: R2's quick look at the same
  binary is not pooled. G and the ranges are reported and judge nothing. One thread is not run.
- **Short** on any flood: the bar is reported as not met, with no rereading.
- A stop at `quiet.sh` or `pinned.sh` before the first pair is no reading. A stop after the first pair, or a run the
  host cuts off, is reported as a failure and not run again by default.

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

## Readings (S3, S4, S5)

Each stage stacked on the last kept one (`lab/tp-s3` on `lab/tp-s2`, then `lab/tp-s4`, `lab/tp-s5`), read by the
rule above; binaries as for S0-S2.

- **S3** (51ca6d8): the overflow table's floors loaded after its entries (ca5041b, main's 76211c5); its 46 entries
  matched at once on amd64 with SSE2, each bucket's floors word loaded last (a488689); a read that no entry can
  match decodes only the floors (0e0d7a5). Off under ConstantTime and `-race`, where the loop reads.
- **S4** (e7fcace): a repeat within the tick of its key's last touch, all its events in the newest bucket, counted by
  one 16-byte swap of both slot words (the drip log's push and the count), where today's path swaps word0, then word1
  (b5e1cf0). Drip builds only, and only where next0 moves word0 (34c57b7): once a drip field has emptied (11 pushes in
  a tick) today's path is one 8-byte swap. Called from the count path once it has loaded word0, and only when its
  last touch is this tick (e7fcace); called straight after the lookup, it cost every touch, and Batch read 1.16 of
  S3's. Off under ConstantTime, for hot entries and saturated keys, and without a 16-byte swap.
- **S5** (c9d7394): a word of bits for every 32 lines, a line's bit set when every slot in it holds an entry live past
  the end of the current quarter of the horizon; a search moving an entry to its alternate line skips a line whose
  bit holds for this quarter, as the scan of a full line would (f977593). An install of an entry that frees within
  the quarter, an abandoned copy and the expiry sweep clear the bit; a restored snapshot drops the words. Made by a
  filter's first eviction and off under ConstantTime (c9d7394): a filter that never evicts holds only its table, and a
  ConstantTime filter searches as before.

### Gates (S3)

- **G1-G3.** Answers and the one-thread fuzzer's 60 tallies equal S2's in all three builds; `tpsnap`'s snapshot
  word differs from G0's as since S1, its answers the same.
- **G4.** `Bytes()` and `MaxTick` unchanged; no allocation added.
- **G5.** `short` and `shortd` pass; `full` passes except `race-full`, which fails exactly G0's known `tfdrip`
  failures with no data race, its output equal to S2's.
- **G6.** Not run: the scan loads the loop's words in the loop's order, floors last, and answers alike on the same
  words (`TestScanMatchesLoop`, 10^6 fills; `TestGhostFloorRace`'s scan leg).
- **G7.** Benchmark medians 0.94-1.01 of S2's; target 8 is 88.4 ns. `tail` passes.
- **G8.** Touch at the 1 µs pad 50.5-50.8%; AutoPad Count 50.7-51.6% (3 runs).

### S3 (12 pairs a flood, t12)

Median (min-max, pairs at or above 1.00).

| flood | S3 / S2 | S3 / map |
|---|---|---|
| heavy1x | 0.9331 (0.6643-1.1473, 3) | 0.7036 (0.6681-0.7740, 0) |
| heavy2x | 1.0380 (0.4335-1.3609, 8) | 0.5999 (0.5477-0.6459, 0) |
| heavy4x | 1.1530 (0.8930-1.8102, 10) | 0.5530 (0.5314-0.5887, 0) |
| heavy8x | 1.1349 (0.9993-1.3075, 11) | 0.6132 (0.3791-0.8643, 0) |
| heavy16x | 1.1553 (1.1329-1.1690, 12) | 0.6932 (0.6058-0.7424, 0) |
| light16x | 1.0108 (0.8528-1.0854, 8) | 0.8490 (0.8092-0.9147, 0) |
| **G** | **1.0676** | **0.6621** |
| verdict | kept | |

heavy1x's median is 0.005 above its floor (0.9280), over the widest range of the six.

### Gates (S4)

- **G1-G3.** Answers and the one-thread fuzzer's 60 tallies equal S3's in all three builds; `tpsnap`'s output is
  byte-identical to S3's.
- **G4.** `Bytes()` and `MaxTick` unchanged (`flood-sizing` and `maxtick` equal S3's); no field added.
- **G5.** `short` and `shortd` pass; `full` passes except `race-full`, which fails exactly G0's known `tfdrip`
  failures with no data race. The racy regressions read 0 of 300 each; W13's legs pass, with no touch counted twice.
- **G6.** Not run: the swap compares both words and moves the slot to the state today's two swaps reach with no step
  between them, so it adds no state a model of today's path lacks; a slot changed since its loads sends the touch down
  today's path (`TestOneStepRetryTakesTodaysPath`). The race detector can't see a 16-byte swap; the fuzzers test it.
- **G7.** Benchmark medians against S3's: in `tfdrip,tfregrow` Batch 1.02 (90.6 ns, target 8), Hit 1.02, MissInsert
  1.00; in the default build 1.00, 0.99, 1.00. `tail` passes.
- **G8.** Touch at the 1 µs pad 50.4-50.7%; AutoPad Count 50.9-51.1% (3 runs).
- **Shared tags.** `TestAbandonedMoveKeepsCounts` with every cold key on a hot key's tag and the window at the
  horizon, 1,500 runs each: S3 read a hot key one high in 4, S4 in 9, all with A29's signature. Thirteen events can't
  tell the two apart (p ≈ 0.27). The one-step lands on 0.93% of that test's hot-key touches (11 a key a round, at the
  round's start), so its swap racing an abandoned move is barely exercised there.

### S4 (12 pairs a flood, t12)

Median (min-max, pairs at or above 1.00).

| flood | S4 / S3 | S4 / map |
|---|---|---|
| heavy1x | 1.0495 (0.9573-1.9751, 9) | 0.7583 (0.6921-0.8785, 0) |
| heavy2x | 1.0396 (0.5474-1.2694, 7) | 0.6563 (0.5867-0.7454, 0) |
| heavy4x | 1.0642 (1.0379-1.2336, 12) | 0.6091 (0.5501-0.6746, 0) |
| heavy8x | 1.0631 (0.8980-1.0845, 11) | 0.6386 (0.5566-0.7257, 0) |
| heavy16x | 1.0569 (1.0285-1.0697, 12) | 0.6753 (0.6284-0.7301, 0) |
| light16x | 1.0021 (0.9108-1.0957, 7) | 0.8417 (0.5387-1.0873, 1) |
| **G** | **1.0457** | **0.6922** |
| verdict | kept | |

light16x, where the one-step lands on 11 thousand of 5.2 million touches, reads level with S3.

### Gates (S5)

- **G1-G3.** Built with `tpnolinebytes` (the bits kept out of `Bytes()`, a lab instrument), answers and the
  one-thread fuzzer's 60 tallies equal S4's in all three builds; `tpsnap`'s output is byte-identical to S4's.
- **G4.** `MaxTick` unchanged. The bits are 8 bytes per 32 lines (1/16 byte a slot, 0.074 B/key at the steady
  sizing's 1.18 slots a key), made at a filter's first eviction. Without `tpnolinebytes`, steady `Bytes()`
  (`tfbench -exact`'s memory line, no flood) is 18.8 B/key as before (target 5: a filter that never evicts makes no
  bits). Every `flood-sizing` row floods and evicts, so each holds the bits; the rows equal S4's but for B/key, 67 of
  96 rows 0.1 higher after rounding: the default row 31.1 (target 6; the plan foresaw 31.2), its 16x-once row 20.6 to
  20.7, the off-default rows' highest 32.8 to 32.9 (above 32 since the base).
- **G5.** `short` and `shortd` pass; `full` passes except `race-full`, which fails exactly G0's known `tfdrip`
  failures with no data race; `fulld` passes (run after the reading). The racy regressions read 0 of 300 each; W13's
  legs, races and fuzzers pass in `tfdrip` and `tfdrip,tfregrow`.
- **G6.** Not run: the bits change no slot word, and a skip returns what the scan of a full line returns, its budget
  spent as before. Every change that frees a slot within the quarter clears the bit, and the set reads the line again
  after its store. A bit wrongly held costs a move, not an answer; `tpLineStale` counts the skips it causes.
- **G7.** Benchmark medians against S4's: in `tfdrip,tfregrow` Batch 1.00 (90.2 ns, target 8), Hit 1.01,
  MissInsert 0.91; in the default build 1.01, 1.00, 0.91. `tail` passes.
- **G8.** Touch at the 1 µs pad 50.6-50.8%; AutoPad Count 50.9-51.4% (3 runs).
- **A test's flaw.** `TestDisplacedBitTracksLine` failed once under `TF_CT=1` on S5's first head (d796f9c, where the
  bits still ran under ConstantTime), then passed 150 runs each on S4 and S5. Its key was self-alternate (its
  alternate line its own); such a key can be placed through the displaced word into its own line, where lookups still
  find it, and the test calls that an error. S4 placed one so in 30 plain runs (none in 30 under `TF_CT=1`), S5
  (c9d7394) none in either; from c9d7394, S5's ConstantTime search is S4's. The test is left as it is here.

### S5 (12 pairs a flood, t12)

Median (min-max, pairs at or above 1.00).

| flood | S5 / S4 | S5 / map |
|---|---|---|
| heavy1x | 1.0246 (0.6200-1.8379, 7) | 0.7403 (0.7159-0.8434, 0) |
| heavy2x | 1.0171 (0.8530-1.5967, 7) | 0.6590 (0.6179-0.7062, 0) |
| heavy4x | 1.0409 (0.8736-2.0523, 10) | 0.6577 (0.5805-0.7088, 0) |
| heavy8x | 1.0629 (0.8424-1.2972, 9) | 0.6895 (0.6449-0.7508, 0) |
| heavy16x | 1.0276 (0.6633-1.0857, 11) | 0.6970 (0.6295-0.7850, 0) |
| light16x | 1.0904 (1.0579-1.1254, 12) | 0.9339 (0.8941-0.9864, 0) |
| **G** | **1.0436** | **0.7240** |
| verdict | kept | |

One t12 round under `tpcount`: heavy4x skipped 10.2 million lines and light16x 39.8 million, none of them stale
(`tpLineStale` 0), and no bit was taken back after its set (`tpLineUndone` 0). light16x gains the most, every pair
above 1.00.

### The Go stack against the map (S3-S5)

All three stages kept, none dropped:

| stage | against the last kept stage | against the map |
|---|---|---|
| S3 (51ca6d8) | 1.0676 (S2) | 0.6621 |
| S4 (e7fcace) | 1.0457 (S3) | 0.6922 |
| S5 (c9d7394) | 1.0436 (S4) | 0.7240 |

The last kept stack of S3-S5, S5, against the map: at t12 its own stage reading (12 pairs a flood); at t1 3 pairs a
flood (`TP_PASS=t1`), reported, not judged. S2's rows for reference; each set ran in its own minutes, so rows are read
against the map, not against each other.

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| S5 / map, t12 | 0.7403 | 0.6590 | 0.6577 | 0.6895 | 0.6970 | 0.9339 | 0.7240 |
| S5 short of 1.00 by | x1.35 | x1.52 | x1.52 | x1.45 | x1.43 | x1.07 | |
| S2 / map, t12 | 0.7113 | 0.5554 | 0.5148 | 0.5560 | 0.5595 | 0.8479 | 0.6141 |
| S5 / map, t1 | 0.4018 | 0.3827 | 0.3786 | 0.3738 | 0.3624 | 0.4758 | 0.3942 |
| S2 / map, t1 | 0.4295 | 0.3265 | 0.2936 | 0.2760 | 0.2764 | 0.3772 | 0.3253 |

S5's t1 ranges: 0.3622-0.4202, 0.3820-0.4152, 0.3730-0.4022, 0.3560-0.3738, 0.3603-0.3651 and 0.4560-0.4831.

The bar is not met in Go: no flood's median reaches 1.00, and none of S5's 72 t12 pairs does. By the rule the bar is
read in Rust.

- **Bytes added.** S3 and S4 none. S5 8 bytes per 32 lines (1/16 byte a slot), made at a filter's first eviction:
  steady `Bytes()` 18.8 B/key unchanged (target 5); the flood rows 0.1 B/key higher or the same after rounding, the
  default row 31.1 (target 6).
- **What the gates checked.** For each stage: answers, snapshots and the one-thread fuzzer's tallies equal the stage
  before in all three builds (G1-G3); `Bytes()` and `MaxTick` (G4); the short suites, `full` with the race detector,
  the racy regressions 300 times each, and from S4 W13's legs and fuzzers (G5); the benchmark medians and `tail` (G7);
  the timing distinguisher under ConstantTime (G8). G6, a TLA+ model, was run for none of the three: S3 adds no
  protocol and S4 no state today's path lacks; S5 adds words of its own, shared between threads and set and cleared by
  their own compare-and-swaps, whose correctness was argued and tested (its tests, the fuzzers, the stale-skip count)
  but not modelled. On S5, the last stack, `fulld` (the default build's soak and both concurrent fuzzers) also
  passes, run after its reading.

## Readings (S6)

A stage after S5, from a count of the one-step's refusals on S5 (`tpcount`, one round a flood at t1 and at t12).
On the heavy floods every hit was a repeat within its key's tick, 0.915-0.950 of touches at t12. The one-step took
55% of them (0.504-0.523 of touches). It refused 45% (0.412-0.427 of touches), all because the key's drip field had
emptied, where next0 leaves word0 as it is. No refusal was for a hot entry, a saturated key, a full or empty newest
bucket, or an invalid log. Tag mismatches (3-897 a run) and lost swaps (0-160) were under 0.001% of touches. On light16x,
repeats were 0.4% of touches. S6 is read by the rule for S3-S5 (e41a336) as written, against S5, binaries as
before.

- **S6** (c4baa6a, `lab/tp-s6` on `lab/tp-s5`): the one-step also counts a repeat whose drip field has emptied. There
  next0 leaves word0 as it is, and the 16-byte swap writes word0 back as it was and word1 + 1, in place of today's
  8-byte swap of word1 and the count read back. Drip builds only; S4's other conditions are unchanged.

### Gates (S6)

- **G1-G3.** Built with `tpnolinebytes`, answers and the one-thread fuzzer's 60 tallies equal S5's in all three
  builds. `tpsnap`'s output is byte-identical to S5's, in the drip builds too, where the one-step now takes the
  emptied fields' repeats.
- **G4.** `MaxTick` unchanged. With the real `Bytes()`, the 12 outputs of `equal` (`flood-sizing` among them) equal
  S5's in each build. No field added.
- **G5.** `short` and `shortd` pass. `full` passes except `race-full`, which fails exactly G0's known `tfdrip`
  failures (the four tests S5 fails) with no data race. `fulld` passes. The racy regressions read 0 of 300 each.
  W13's legs, races and fuzzers pass in `tfdrip` and `tfdrip,tfregrow`, with no touch counted twice.
- **G6.** Not run, as for S4: the swap is S4's with next0's word0 equal to the one loaded. It compares both words and
  leaves the slot in the state today's one 8-byte swap of word1 reaches. A slot changed since its loads sends the
  touch down today's path.
- **G7.** Benchmark medians against S5's: in `tfdrip,tfregrow` Batch 0.98 (90.5 ns, target 8), Hit 1.00, MissInsert
  0.96; in the default build 1.00, 1.00, 1.00. `tail` passes.
- **G8.** Touch at the 1 µs pad 50.5-50.7%; AutoPad Count 50.9-51.1% (3 runs).
- **Shared tags.** `TestAbandonedMoveKeepsCounts` as for S4 (window at the horizon, every cold key on a hot key's
  tag), 1,500 runs each: S5 read a hot key one high in 10, S6 in 6, all with A29's signature. The one-step can now
  land on up to 29 of a hot key's touches in a round, where S5's took 11.
- **The tests.**
  - `TestOneStepMatchesTouch` gains a mode whose keys repeat long enough to empty their drip fields: 25,264 swaps
    in 10^5 calls, 5,606 of them on an emptied field.
  - Before each touch, it checks that every repeat meeting the one-step's conditions is taken. Under `tfpush`, it
    checks that the twins' push tallies agree.
  - `TestOneStepEmptiedLog` checks the slot after an emptied field's swap.
  - These tests fail on c9d7394. Three changes to S6's code are each caught:
    - the full-bucket check removed;
    - an emptied field's count one low;
    - the push tallied as a store, not as silent. Only the tally check catches this one.

### S6 (12 pairs a flood, t12)

Median (min-max, pairs at or above 1.00).

| flood | S6 / S5 | S6 / map |
|---|---|---|
| heavy1x | 1.1492 (0.9747-2.1628, 11) | 0.8241 (0.7727-0.9194, 0) |
| heavy2x | 1.1200 (0.6737-1.2479, 11) | 0.7349 (0.7026-0.7495, 0) |
| heavy4x | 1.1442 (1.0930-1.1999, 12) | 0.7235 (0.6653-0.8919, 0) |
| heavy8x | 1.1497 (1.0918-1.1733, 12) | 0.7643 (0.4398-0.8543, 0) |
| heavy16x | 1.1506 (1.1168-1.1685, 12) | 0.8326 (0.7480-0.9498, 0) |
| light16x | 0.9924 (0.9221-1.0548, 4) | 0.9471 (0.9138-1.0339, 2) |
| **G** | **1.1161** | **0.8010** |
| verdict | kept | |

light16x reads level with S5. Its repeats are 0.4% of touches. Its median is 0.003 above its floor (0.9895), with
4 of 12 pairs at or above 1.00. The S6/S5 set began 75 s after the gates ended (load 1.43 at its start); heavy1x's
and heavy2x's ranges are its widest.

### The Go stack against the map (S6)

The last kept stack, S6, against the map: at t12 its own stage reading (12 pairs a flood); at t1 3 pairs a flood
(`TP_PASS=t1`), reported, not judged. S5's rows for reference; each set ran in its own minutes.

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| S6 / map, t12 | 0.8241 | 0.7349 | 0.7235 | 0.7643 | 0.8326 | 0.9471 | 0.8010 |
| S6 short of 1.00 by | x1.21 | x1.36 | x1.38 | x1.31 | x1.20 | x1.06 | |
| S5 / map, t12 | 0.7403 | 0.6590 | 0.6577 | 0.6895 | 0.6970 | 0.9339 | 0.7240 |
| S6 / map, t1 | 0.5013 | 0.4282 | 0.4359 | 0.4281 | 0.4252 | 0.4504 | 0.4441 |
| S5 / map, t1 | 0.4018 | 0.3827 | 0.3786 | 0.3738 | 0.3624 | 0.4758 | 0.3942 |

S6's t1 ranges: 0.4955-0.5117, 0.4255-0.4457, 0.4122-0.4364, 0.4205-0.4316, 0.4244-0.4284 and 0.4242-0.4564.

The bar is not met in Go: no flood's median reaches 1.00. Two of S6's 72 t12 pairs reach it, both on light16x. By
the rule the bar is read in Rust. S6 adds no bytes.

## The Rust port of the drip build (R1)

Rust port `c7309ca`: the drip log with regrowth, the fixes and the exact count. Speed on the Ryzen host, one
reading each, of the build at `41615ba`, which differs from `c7309ca` in tests only.

| gate | result |
|---|---|
| one-thread outputs against the ported Go's | equal |
| race and stress, three builds | no report; the only failures are the listed drip-log ones, four tests |
| ThreadSanitizer with the vector scan on, lab build | no report |
| speed against `8b3ba44`, default build | no benchmark above 1.20 |
| `CheckAndTouchBatch`, lab build | 83.9 ns a key (limit 100) |
| timing leak, padded | passes; KS distances 0.007 to 0.019 (noise floor about 0.014) |

The fixes and the exact count cost 1.5% in the lab build: geometric mean 0.9852 of the build before them, flood
medians 0.973 to 0.999 (t12, 12 pairs a flood).

Against the map (t12, 6 pairs a flood; a quick look, not a reading of the bar):

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| R1 / map | 0.9891 | 0.8354 | 0.7756 | 0.7913 | 0.7690 | 0.9733 | 0.8509 |

The same look before the fixes read 0.9227. The 1.5% they cost does not account for the difference, and its cause
is not known. The bar is not met.

## S0-S2 in the Rust port (R2)

`lab/tp-rust` at `5eb8ce9` adds S0-S2 (M8, M9, M4, M3, T1, M7, M2, M5) to the port of R1, with their guards. The Go
reference is `lab/tp-r1ref` at `b2b003c`: R1's Go build with S0-S2 put on it.

Two faults in the reference were found while porting from it, both fixed there:

- The fast overflow scan read the `floored` counter. Since M3 the loop it replaces reads the `hasFloor` flag, so the
  scan now reads the flag (`b2b003c`). `TestScanMatchesLoop` failed before and passes after.
- Two tests failed only for their own setup: the scan test set the counter in place of the flag, and the stash race
  test's words named hot entries that do not exist, which the filter drops (`c0b844d`, `b2b003c`).

The reference's gates do not run its whole test package, so neither showed in them. The whole package is now run in
each build: the default build passes, and the drip builds fail only the four listed drip-log tests.

### Gates (R2)

| gate | result |
|---|---|
| one-thread outputs, tallies and regrow digest against the Go reference's, three builds | equal |
| sanity, three builds | pass but for the four listed drip-log tests in the drip builds |
| ThreadSanitizer race legs, three builds | no data race; only the listed failures |
| soak and concurrent fuzzers, the drip log's straggler, W7, fresh-start and restore races | pass |
| speed against `c7309ca`, default build (`bench/ab.sh`) | no benchmark above 1.20 (0.90-1.07) |
| 16 guards of S0-S2 broken one at a time | each turns its test red |

`TestStashArrivalsHoldStripe` failed under `TF_BG=1` (2 to 5 of about 130,000 arrivals, 4 runs of 6). Its hook
passed only the key, so an arrival from another filter's background placer was judged against the stripes of the
filter under test; every such arrival held its own filter's stripe, and none of the tested filter's arrivals went
unheld. The hook now passes the filter, as Go's does. The fixed test fails when eviction drops the victim's claim
stripe (about 76,000 arrivals unheld), and the fast gates were run again on the fixed tree. The race and stress legs
ran before the fix, which changes the hook's argument and the test only.

### Speed (R2)

`rs-r2` against `rs-r1f` (the same build without S0-S2) and against the exact map, on the Ryzen host, one reading
each. Median, pairs at or above 1.00.

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| R2 / R1, t12, 12 pairs | 0.9960 (5) | 1.0434 (9) | 1.0728 (9) | 1.1673 (11) | 1.2266 (12) | 1.1903 (12) | 1.1129 |
| R2 / map, t12, 6 pairs | 1.0539 (5) | 0.8687 (1) | 0.8620 (1) | 0.9767 (3) | 0.9672 (1) | 1.2067 (6) | 0.9825 |
| R2 / R1, t1, 3 pairs | 0.9515 (0) | 0.9250 (0) | 0.9165 (0) | 0.9216 (0) | 0.9318 (0) | 0.9363 (0) | 0.9304 |

S0-S2 are worth about 11% at twelve threads and cost about 7% at one. Against the map the build is a quick look, not
a reading of the bar: four floods' medians are under 1.00, and every flood but light16x has pairs on both sides of
1.00. The bar is not met. Raw lines: `lab/tp/readings/r2-r1f.txt`, `r2-map.txt`, `r2-r1f-t1.txt`.

## The bar in Rust (R3)

`rs-r2` (`lab/tp-rust` 5eb8ce9) against the exact map on the Ryzen host, read once by R3's rule.

### Soaks (R3)

An hour each, 24 workers, `tfdrip,tfregrow`.

| build | detector | operations | counts checked | lost | over `Upper` | result |
|---|---|---|---|---|---|---|
| Go, `lab/tp-r1ref` b2b003c | `-race` (vector scan off) | 578,855,256 | 173,655,061 | 0 | 0 | pass, no report |
| Rust, `lab/tp-rust` 5eb8ce9 | ThreadSanitizer, vector scan on | 715,924,246 | 214,773,407 | 0 | 0 | pass, no report |

### Against the map (R3, 12 pairs a flood, t12)

| flood | median | range | pairs at or above 1.00 | bar |
|---|---|---|---|---|
| heavy1x | 1.0187 | 0.9647-1.1481 | 9 | met |
| heavy2x | 0.9423 | 0.8723-1.0107 | 1 | short |
| heavy4x | 0.8363 | 0.7813-1.0385 | 1 | short |
| heavy8x | 0.9798 | 0.8695-1.1938 | 5 | short |
| heavy16x | 1.0579 | 0.8425-1.2122 | 7 | met |
| light16x | 1.2543 | 0.5430-1.4667 | 10 | met |

G 1.0071, reported only. **The bar is not met in Rust**: three floods' medians are under 1.00, heavy4x's by 16%.

The arm that runs first in a pair reads faster on most floods. Reported, not judged; the pairs alternate, so each
flood's median holds six of each order. Medians by order:

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| Clepsydra first, 6 pairs | 1.0122 | 0.9681 | 0.8869 | 1.0721 | 1.1141 | 1.3064 | 1.0521 |
| map first, 6 pairs | 1.0187 | 0.9083 | 0.8317 | 0.9409 | 0.9218 | 1.1976 | 0.9634 |

heavy2x and heavy4x are short in both orders. heavy8x and heavy16x fall on either side of 1.00 by order, so their
results, one short and one met, are close calls. The cause of the order's effect is not known. Raw lines:
`lab/tp/readings/r3-map.txt`.

## The overflow buckets fetched early, and a shorter hash (Rust only)

Two changes to the Rust port, after a profile of `rs-r2` on heavy2x and heavy4x found no single step that covers
heavy4x's gap: a touch that will read the overflow table prefetches the key's two buckets before it works on the main
table (not under ConstantTime, nor in `CheckAndTouch`), and SipHash-1-3, the hash without `Config::key`, is written
out for 8-byte keys instead of going through the standard library's hasher. `Config::key` stays SipHash-2-4. Built
from 5eb8ce9; on the branch as 64849ce. The Go reference and the C++ port do not have them. No answer changes.

### The rule

Written before the reading (2026-12-28) and committed after it, word for word:

> **Speed look: early fetch and faster hash. Written before the run (2026-12-28 12:06:38)**
>
> - Arms: rs-eh-new, sha256 adc078185679292d1cd655e1bba19ff9f847fe759ee6a79333375f72eabc032f (5eb8ce9 plus try-eh/both.patch,
>   sha256 74c9fd5caedb951fcbd30da95d9dff8091a44d284f49a820f9c1dfbf90f5ee78); rs-eh-base, sha256 e6078e2ac7e5d9acb62c510c96957212b6e659931811e331d11f31683ee767de
>   (5eb8ce9, built the same way); the exact map, pinned (lab/tp/pinned.txt). Both Rust arms: --features lab.
> - Run once, from ~/lab-tp, 12 threads, 12 alternating pairs a flood, floods heavy2x and heavy4x:
>   first new against map, then new against base (lab/tp/set.sh).
> - New against map: a flood reaches 1.00 only if its median of these 12 pairs is at least 1.00. This is not the bar,
>   which needs all six floods in one reading.
> - New against base says whether the change helps; median, range and pairs at or above 1.00 are reported.
> - Read once, no rereading, nothing pooled. A stop before the first pair is no reading; a stop after it is reported
>   as a failure and not run again without the user's word.
> - Host: Ryzen host, kernel 6.18.58.1-microsoft-standard-WSL2, Windows power plan Balanced, on AC. Antigravity not running.

`both.patch` is that change on 5eb8ce9; 64849ce is the same change on 7c23e4b, whose library code is 5eb8ce9's. The
binaries read are the patch's, not a build of 64849ce.

### Gates

| gate | result |
|---|---|
| the ten deterministic outputs, three builds | equal to the build without the change, byte for byte |
| the unit suites, three builds, four modes | the seven new tests pass; the only failures are the listed drip-log ones, the same in both builds |
| 36 traces in lockstep against the build without the change | same answers |
| ThreadSanitizer, 11 legs | no data race; no test fails that passes without the change |
| 16 faults put into the change | all caught |

`TestCheckAndTouchMatchesTouchSeen` passes with its fixed key. With 200 other keys it fails on the same 72 in both
builds, each time on its check that some answer was "never seen", not on an answer.

### Speed

Read once. t12, 12 pairs a flood, two floods.

| flood | median | range | pairs at or above 1.00 |
|---|---|---|---|
| new / map, heavy2x | 0.9570 | 0.8946-1.0757 | 2 |
| new / map, heavy4x | 0.8787 | 0.8199-1.0425 | 1 |
| new / base, heavy2x | 1.0407 | 1.0280-1.0641 | 12 |
| new / base, heavy4x | 1.0363 | 1.0266-1.0615 | 12 |

The change is worth about 4% on both floods. **Neither reaches the map.** The reading covers two of the six floods, so
it is not a reading of the bar, and R3's result stands. Raw lines: `lab/tp/readings/eh-map.txt`, `eh-base.txt`.

## `main` merged into the lab (changes 105 to 128)

The lab's Go and Rust carried `main`'s fixes since the port (R1) as commits of their own; its C++ port and its documents
were still those of 8b3ba44, where the lab left `main`. Each of `main`'s commits was compared with the lab's code in
each language by its added lines, and the lines the lab does not have were read. Where the two had both changed a file, the
lab's side was kept:

| `main` | Go | Rust | C++ |
|---|---|---|---|
| 105-123, 126: the fixes, the exact count, the fuzzers' checks | in the lab already | in the lab already | **missing, all of them**; now `main`'s |
| 124: a hit's usual counts apart from the rare ones (speed only) | left out: the lab's `bump` also moves the drip log and its counts go through the one-step; its test `TestFullBucketRace` is in | not in `main`'s either | not in `main`'s either |
| 125: the 16-byte swap on arm64 | missing; now in | missing; now in | missing; now in |
| 127: the tests on 32-bit x86 | missing; now in | - | - |
| 128: tests for fixes without one | in the lab already | in the lab already | now in |

The lab had changed no C++ file, so this merge left its `cpp/` `main`'s, file for file. With 125, `cpu.HasCAS2` is true on arm64, so
the one-step (S4, S6) and the drip log's swaps run there for the first time.

### Checks changed

- **The high-count checks (W10b) run with shared tags again**, in the concurrent fuzzer and the soak, in Go and Rust.
  They were off under `TF_CFUZZ_TAGS` and `TF_STRESS_TAGS` because a count could land in a same-tag newcomer (A29);
  the one swap of both words closed that (A50). Eight runs of 45 s with tags shared 8 ways (fuzzer and soak, both languages,
  default build and `tfdrip,tfregrow`) checked 315 million answers and found none high. With the swap split in two again,
  Go's fuzzer finds a count one high (Upper 49 for 48 events, case 220) in 75 s; without the split, 75 s find none. Rust's
  (`tfdrip,tfregrow`) finds three in 60 s under `TF_NOCAS2` (the first in case 52), and **none in a 60 s run with the 16-byte
  swap**: there it takes one case run again (150 rounds each of cases 52 and 220 allowed; both fail). The right build passes
  all 150 rounds of both. So a clean minute of the fuzzer is weak evidence for this fault. The soak's check never
  finds it: two minutes each in Go and in both of Rust's modes, 72, 54 and 57 million answers, none high. It does find a plain double
  count (one touch in 100,000 counted twice) within 20 s in both languages, with and without shared tags. The test for this
  fault is `TestCountMovesWithLastTouch`, which fails on it in every run, in under a second (Go 5 of 5, Rust 3 of 3).
- `TestCTBeginOwnStartAfterPlacing` (Go) calls until the clock is seen to move, as the Rust port's does: placing nothing
  can end within one tick of a coarse clock (Windows).

### Gates

| gate | result |
|---|---|
| Go, default build: sanity, regression | pass |
| Go, `tfdrip` and `tfdrip,tfregrow`: the suite in four modes | only the listed drip-log failures |
| Go vet, three builds: 32-bit x86 and arm, arm64 Linux and macOS, x86-64 Windows (default and lab build) | pass |
| Rust, default build: sanity, regression | pass |
| Rust, `tfdrip` and `tfdrip,tfregrow`: the suite in four modes | only the listed drip-log failures |
| Rust clippy, three builds: x86-64 Linux and Windows, arm64 Linux and macOS | pass |
| Go and Rust as arm64 code (qemu-user, `-cpu max`), default and lab build, four modes | only the listed failures and the emulator's: the two huge-page tests (Go's start the test binary again, which fails there with an exec format error; Rust's read 0 kB of huge pages in `/proc/self/smaps`, where the host's view of the same process shows them), and Go's `TestCTPadEndIsDithered`, whose clock read is too slow there |
| C++: sanity, regression | pass (zig's clang; GCC and MSVC have not built the four new tests) |
| C++: clang-tidy 18 on `cpp/src` | clean |
| Go, `gates.sh` equal, digest, snap, tallies and suites, three builds | equal to the stored outputs, but for the snapshot check's reference, which was older than the lab's M4 (below) |
| Rust, `rust-gates.sh` sanity, regression, regrowdigest and tallies, three builds | equal to the stored outputs and the list of failures |
| Go race detector on the whole suite, default and `tfdrip,tfregrow` | no race; default passes, the lab build fails the four listed drip-log tests |
| Rust ThreadSanitizer on the whole suite in four modes and a 20 s soak, default and `tfdrip,tfregrow` (vector scan off) | no race; default passes, the lab build fails only the listed tests |
| C++ ThreadSanitizer on the whole suite in four modes and a 20 s soak | pass, no race |
| the stress tier's other legs, Go and Rust in both builds, C++: the racy regressions 300 times, three 60 s soaks, 1e9 fuzzer operations, two 5 min concurrent fuzzers | pass |

Go's race runs first stopped at the tier's 30 min limit, with other suites on the host; the runs above are the same
command with a longer limit.

On x86-64 the library's code is the lab's before the merge, comments and one renamed function aside (Go and Rust; what the
merge adds is arm64's): `bench/h2h` built from fad1436 and from this tree in one place has the same machine code (`.text`),
byte for byte. On arm64 hardware, CI's `macos` job passed the Rust default build in four modes at bd3f053, with `CASPAL`; it does
not build the lab's features (`lab-macos` below does).

### The gates' scripts

- **The references are in the repository.** `rust-gates.sh` compared with outputs kept outside it, and `gates.sh` with
  `lab/tp/expected-<build>/`, from before `main`'s fixes were ported. Both now compare with `lab/tp/expected-ported/<build>/`: the Go
  reference's outputs at 26f6d86, unchanged, but for the snapshot check's, which are fad1436's. M4 (345b912) moved the
  snapshot's stash gate, as its commit says; the answers are the same, and 03ccb41 on top of it leaves the bytes alone.
  `GATES_REF=base` still compares with the old ones.
- **A failing test no longer passes behind its expected output** in `gates.sh`: its pipelines end in `sed` or `grep`, whose
  exit status hid the test's. The two velocity tests, which fail in the lab builds as Rust's do, are named and
  judged by their output.
- `gates.sh` has a regrow-digest step (`digest`), and `rust-gates.sh` exits 1 when a check fails or differs; it exited 0.
- **`rust-gates.sh` judges what `rust/test.sh` reports.** Its `sanity` and `stress` steps printed that script's verdicts and
  passed whatever they said, so a clippy failure in a lab build, or a stress run that skipped every race run for want of
  a ThreadSanitizer build, exited 0. Now the checks no listed failure touches must pass, a race run's failing tests must
  equal the list's for its mode, and a ThreadSanitizer report or a skipped run fails. In `regression` a failing test fails
  behind its expected output, but for the two velocity tests in the lab builds, as in `gates.sh`.
- `go/verify/run.sh` compares flood sizing and the answer digest with this branch's outputs (`go/verify/expected-lab/`), as
  `go/test.sh` does.
- **The harness replay has this branch's versions.** It replays every version of the library in the history, and 44 of the
  lab's had no stored output, so `run.sh` and `test.sh regression --full` could not pass here. Both now compare with
  `go/verify/expected-lab/harness.txt`: `main`'s 122 blocks, which came out byte for byte the same, and the 44. A block names
  its commit, so a commit that changes the Go library gets its block in the next one.
- **The replay of the bug fixes runs whole again.** `go/verify/replay.sh fixes` copies a test file into the commit with the
  bug and the one with the fix, and six of its 30 cases no longer built there: the current files use names that came
  after those commits. Each now takes its file as of its fix, as seven cases did before. Four of the six fail on `main`
  for the same reason.
- **CI builds `bench/h2h`**, which no job did: the `linux` job in `rust.yml`, the default build and the lab's.
- **CI runs the lab builds**: a `lab` job in `go.yml` and `rust.yml` runs these gates in `tfdrip` and `tfdrip,tfregrow`. Both
  passed on CI's x86-64 Linux at bd3f053.
- **CI runs the Rust lab builds on arm64** (macOS): the `lab-macos` job in `rust.yml` runs `rust-gates.sh modes regrowdigest` in both
  builds. `modes` is `sanity`'s suite runs without `rust/test.sh`, which needs bash 4 where macOS has 3.2; it judges the
  failures by the same list and fails if the plain run skipped `TestCAS2`, so a pass means `CASPAL` was used. The job's
  results are CI's, from the commit that adds it on. Go's lab builds have run as arm64 code under the emulator only.

### Left as they are

- The four drip-log tests that fail in the lab builds (`TestConformance`, `TestMerge`, `TestUnitOfMatchesDivision`,
  `TestCountsLastTouchWhole`) test what the drip log changes on purpose.
- `touch` reads word0 again for the drip log after its count. A touch at the same tick in between can pair its newer log with
  the older register. By reading, not by a test: only `Count` reads the log, `Upper` never does, and the pair counts at most
  that other touch, whose event is real.
- Whether `dripForget` is still needed after a hot entry's count, now that a touch is one swap: open. No test tells the
  two apart in the `tfregrow` build.
- No model covers S3 to S5 (the vector scan, the one-step, the full-line bits).
- The fuzzer's tallies that the fixes moved beyond the saturated ones (one case: folded, low and evictions) were not traced
  to a fix each.
- `TestCheckAndTouchMatchesTouchSeen` depends on its fixed key (above).

## The bar in Rust, the merged build

The early fetch and the shorter hash were read on two floods only, so no reading of the bar held them. This one does.

### The rule

Written before the reading and committed after it, word for word:

> **The bar in Rust again, on the merged build. Written before the run (2026-12-30 16:10:43)**
>
> - Arms: rs-merged, sha256 1a8828156de742ef05c6683651350225a65e7227a8582164de262be0240fd5a7: bench/h2h of this branch with
>   main merged, --features lab, rustc 1.99.1 (rust/src is tree 1b22a37e6f51a81eb833f4c41ab07fa6b9df880e); the exact map, pinned (lab/tp/pinned.txt).
> - The build has not been read. Its machine code (.text) equals, byte for byte, that of fad1436 built the same way and
>   in the same place, the lab before the merge. The early fetch's reading was of another binary with the same change, on
>   heavy2x and heavy4x alone, and neither reached 1.00.
> - Run once, from ~/lab-tp, 12 threads, 12 alternating pairs a flood, all six floods, by lab/tp/set.sh.
> - The bar: met only if the median ratio of every one of the six floods is at least 1.00, on these 12 pairs alone.
>   Nothing is pooled with an earlier reading. The geometric mean, the ranges and the pairs at or above 1.00 are
>   reported and judge nothing.
> - Read once, no rereading. A stop at quiet.sh or pinned.sh before the first pair is no reading; a stop after it is
>   reported as a failure and not run again without the user's word.
> - Host: Ryzen host, kernel 6.18.58.1-microsoft-standard-WSL2, Windows power plan Balanced, on AC. Antigravity not running.

The branch's `rust/src` differs from the tree the rule names by one comment in a test. That tree was never committed, so no
clone has its hash.

### Against the map, the merged build (12 pairs a flood, t12)

Read once.

| flood | median | range | pairs at or above 1.00 | bar |
|---|---|---|---|---|
| heavy1x | 1.0392 | 0.9838-1.2410 | 11 | met |
| heavy2x | 0.9466 | 0.8789-1.0342 | 1 | short |
| heavy4x | 0.8857 | 0.8515-0.9682 | 0 | short |
| heavy8x | 0.9943 | 0.9231-1.1035 | 5 | short |
| heavy16x | 0.9845 | 0.5657-1.2542 | 3 | short |
| light16x | 1.2384 | 1.1186-1.3670 | 12 | met |

G 1.0092, reported only. **The bar is not met**: heavy2x, heavy4x, heavy8x and heavy16x are short, heavy4x by 11%.
heavy8x and heavy16x are within 2% of 1.00. Medians by order:

| flood | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x | G |
|---|---|---|---|---|---|---|---|
| Clepsydra first, 6 pairs | 1.0276 | 0.9476 | 0.9093 | 1.0248 | 0.9674 | 1.2513 | 1.0158 |
| map first, 6 pairs | 1.0410 | 0.9267 | 0.8749 | 0.9652 | 0.9926 | 1.2333 | 0.9995 |

heavy2x, heavy4x and heavy16x are short in both orders; heavy8x falls on either side of 1.00 by order. Two of heavy16x's
pairs read far below the rest (0.5657 and 0.7049, Clepsydra's rate down and the map's not); they are kept, and the cause is not known. R3's
reading (R2's build) had heavy16x at 1.0579. The two readings are of different builds in different sets, so the differences
between them say nothing of the changes. Raw lines: `lab/tp/readings/merged-map.txt`.

## A cheaper search in a full table

Under a flood larger than the table most new keys' cuckoo searches fail, so whatever a failing search does besides
searching is paid at nearly every first touch. Three changes, made and measured in Rust first (`rust/src/cuckoo.rs`,
`rust/src/linebits.rs`) and then ported; down to *In Go and C++* this is about the Rust build:

- `claim_at` stops calling `relocate` once the search budget is spent. The call only returned false.
- The search pressure is stored only when it moves. It rests at 65,536 in an overfull table and at 7 or less in one with
  room, and there every search stored the value it had read, which passed the line between cores at every first touch.
- The entries' alternate lines are prefetched before the search instead of loaded into a discarded sum.

**The bar has not been read again**, and the speed below is not a reading of it.

### Answers

- One thread: the same, byte for byte, on all six floods, with `lto=fat` too. The builds compared had one fixed hash key
  written in, since a filter without `Config::key` draws its own.
- The first change is the same in every build and mode: `relocate` returns false on a spent budget before it counts,
  writes or runs a hook.
- Under threads the second differs on purpose. A search that ends at the value it read used to write that value over a
  newer one from another core; now the newer one stays (`TestPressureStoredWhenItMoves`). The pressure is a moving
  average that was always updated without a swap, and it only sets how long a search tries.
- The third drops a read of shared words whose value went nowhere; the search reads the lines itself.
- Nothing in the models, the specification or `docs/paper/05-concurrency.md` rests on the pressure's store or on these loads
  (`docs/paper/03-design.md` describes the loads, which are the reference's). In ConstantTime whether the store happens
  depends on the pressure alone, on which the search's length depended already, not on the key.
- ThreadSanitizer can't judge the last two: the store is atomic and a prefetch is no access. Its runs below are a
  regression check.

### Gates

| gate | default | `tfdrip` | `tfdrip,tfregrow` |
|---|---|---|---|
| `rust-gates.sh` sanity: clippy, rustfmt, rustdoc, doctests, smoke, the suite in four modes | pass | only the listed failures | only the listed failures |
| the ten deterministic outputs, the tallies; the regrow digest in the lab builds | equal | equal | equal |
| the stress tier: racy regressions 300 times, three 60 s soaks, 1e9 fuzzer operations, two 5 min concurrent fuzzers | pass | pass | pass |
| ThreadSanitizer: the suite in four modes, a 20 s soak | pass, no report | only the listed failures, no report | only the listed failures, no report |
| the suite as arm64 code (qemu-user, `-cpu max`, `TF_SHORT=1`), four modes | only the emulator's two huge-page tests | not run | the listed failures and the emulator's two |
| ConstantTime's timing (`TestTimingLeak`, 3 µs pad, 3 runs of each build): the largest KS distance, without the change and with it | 0.021, 0.020 | not run | 0.015, 0.016 |

The stress and race runs of the default and `tfregrow` builds were before `TestPressureStoredWhenItMoves` was added, the
`tfdrip` build's after; the library is the same. With the pressure stored after every search again that test fails.

The two huge-page tests fail under the emulator as they did in the merged build's gates. `TestCTPadEndIsDithered`, whose
clock reads can be too slow there, failed in two of the arm64 runs, both with other runs on the machine; those two modes,
run again alone, passed it.

### Speed

Ryzen host, 12 threads, no map runs in between (see below). Each round runs every build once over the floods, in an order
shuffled per round; a cell is the median of the nine per-round ratios.

| against the build without the change | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x |
|---|---|---|---|---|---|---|
| a second copy of that build | 1.0025 | 0.9995 | 0.9903 | 1.0053 | 0.9981 | 1.0002 |
| the change | 1.0743 | 1.0689 | 1.0501 | 1.0625 | 1.0596 | 1.2092 |
| the change and `lto=fat` | 1.1699 | 1.1292 | 1.1352 | 1.1357 | 1.1282 | 1.2208 |

The change is ahead in 8 or 9 of the 9 rounds on every flood. By part, each against the step before it:

| part | heavy2x | heavy4x | heavy8x |
|---|---|---|---|
| no call on a spent budget | 1.0326 (7 of 9) | 1.0375 (9) | 1.0547 (9) |
| the pressure stored when it moves | 1.0165 (8) | 1.0293 (9) | 1.0128 (9) |
| prefetches for loads | 1.0253 (9) | 1.0207 (8) | 1.0086 (6) |

The prefetches were measured on a build that also held two changes since dropped (a short path for a repeat in the same
tick, and leaving the search's loops early), neither separable from noise; on heavy8x their own gain is not either.
Reading the overflow table before the 16-byte swap and prefetching the victim's stash set gave nothing either (0.98 to
1.01 in `parts.txt`: `v-prescan`, `v-stashpf`) and are not in.

`bench/ab.sh` against ebdb4ad, 8 alternating rounds, ratio of the medians (under 1 is faster); one thread, but for
CheckAndTouchParallel:

| benchmark | default build | `tfdrip,tfregrow` |
|---|---|---|
| InsertNearFull | 0.78 | 0.74 |
| CheckAndTouchMissInsert | 0.80 | 0.80 |
| InsertSaturated | 0.82 | 0.81 |
| InsertSteady | 0.88 | 0.85 |
| CheckAndTouchParallel | 0.91 | 1.00 |
| CheckAndTouchHit, CheckAndTouchHitHot, CheckAndTouchBatch, TouchAndCount, VelocityCount | 0.98 to 1.01 | 0.99 to 1.02 |
| ContainsAbsent, VelocityCountHot | 1.00, 1.01 | not run |

CheckAndTouchParallel's first arm scattered in the default build (its fastest runs are equal), so 0.91 is not a gain.

The prefetches by themselves, against the same change with the loads put back (default build, 10 alternating rounds,
median of the per-round ratios, under 1 is faster):

| benchmark | table | ratio |
|---|---|---|
| InsertNearFull | about 5 MB | 0.78, faster in 10 of 10 |
| InsertSteady | about 20 MB | 0.87, faster in 10 |
| InsertSaturated | about 5 MB | 1.00, faster in 5 |
| InsertNearFull | about 0.6 MB, which fits the last-level cache | 0.95, faster in 10 |
| InsertSaturated | about 0.6 MB | 1.01, faster in 2 |

So at one thread the prefetches make the gain where searches still find room and the other two parts where they fail. On a
table that fits the cache the prefetches cost these two benchmarks 1% at most.

What taking a part out altogether gives, which changes the answers: the most that work on it could gain.

| taken out | heavy4x | heavy2x |
|---|---|---|
| the overflow read on repeat hits, and its prefetch | 1.24 | 1.15 |
| the overflow add | 1.30 | 1.18 |
| the stash put | 1.49 | 1.34 |
| the relocation search | 1.08 | 1.09 |
| SipHash, for a multiply hash | 1.09 | 1.06 |
| the decay step | 1.01 | 1.00 |

These nest and don't add up: without the add or the stash the overflow table stays empty, and the read on hits goes too.
Ratios of medians of 7 runs.

### In Go and C++

The same three changes in `go/cuckoo.go`, `go/linebits.go` and `cpp/src/cuckoo.cpp`. The rule was written before the runs:
`lab/tp/search-cost/ports-rule.txt`. In short: one thread, 8 rounds, every build once a round in a shuffled order, a figure
the median of the per-round ratios; the port holds in a language if none of the four first-touch benchmarks reads above
1.03 and their geometric mean is under 1.00, none of the other eight reads above 1.05, and in Go no flood at 12 threads
reads under 0.97.

| against the same build without the change (under 1 is faster) | Go, default | Go, `tfdrip,tfregrow` | C++, default |
|---|---|---|---|
| InsertNearFull | 0.859 | 0.885 | 0.852 |
| CheckAndTouchMissInsert | 0.885 | 0.890 | 0.803 |
| InsertSaturated | 0.960 | 0.944 | 0.756 |
| InsertSteady | 0.904 | 0.909 | 0.853 |
| their geometric mean | 0.901 | 0.907 | 0.815 |
| CheckAndTouchHitHot | **1.166** | 0.980 | 0.993 |
| the other seven | 0.986 to 1.015 | 0.988 to 1.023 | 0.997 to 1.006 |
| a second copy of the build without the change, all twelve | 0.987 to 1.004 | 0.994 to 1.004 | 0.995 to 1.006 |
| **the rule** | **does not hold** | holds | holds |

Go at 12 threads on the floods, `tfdrip,tfregrow`, no map runs, median of 9 rounds (over 1 is faster):

| | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x |
|---|---|---|---|---|---|---|
| a second copy of the build without the change | 1.001 | 1.007 | 1.010 | 1.001 | 1.003 | 1.010 |
| the change | 1.048 | 1.048 | 1.052 | 1.064 | 1.041 | 1.072 |

By part, each against the step before it, the geometric mean of the four first-touch benchmarks:

| part | Go, default | Go, `tfdrip,tfregrow` | C++ |
|---|---|---|---|
| no call on a spent budget | 0.974 | 0.971 | 0.958 |
| the pressure stored when it moves | 1.004 | 1.014 | 0.980 |
| prefetches for loads | 0.915 | 0.917 | 0.863 |

No part is a loss by the rule (slower than 1.02 in 7 of 8 rounds of a benchmark). The nearest is the pressure's store in
Go on InsertSaturated: 1.023 (5 of 8) and 1.027 (6 of 8). What it is for, a line not passed between cores, can't show at
one thread, and it was not measured apart at 12 in Go.

**In Go's default build a hit on a small hot table reads 17% slower**, 66.2 ns to 77.2, in all 8 rounds. Only `claimAt`,
`warmLine` and `warmAltsUnlessFull` differ between the two binaries, and a hit calls none of them; its own functions have
the same instructions, moved by 32 or 160 bytes. So both trees were linked again with the linker's function order shuffled, by
a rule written before the run (`layout-rule.txt`, in the folder below):

- CheckAndTouchHitHot, 12 orders of each tree: with the change over without it, the median is 0.997 (0.846 to 1.175). The
  tree without the change reads 62.1 to 83.0 ns by the order alone. By that rule the 17% is where the code lies.
- The first-touch benchmarks, 6 orders, one round: medians 0.862 (InsertNearFull), 0.883 (CheckAndTouchMissInsert), 0.950
  (InsertSaturated) and 0.904 (InsertSteady), geometric mean 0.899, so the gain is not. One order of InsertSaturated read
  1.226; with one round each, whether that is the order or the run can't be told.

The verdict above stays: the binary that Go's default link makes of this tree, on this host, has the slower hit. Any other
change to the package moves the code again, for better or worse.

Gates, with the change (the lab build is `tfdrip,tfregrow`; `tfdrip` alone had the first row only):

| gate | Go, default | Go, lab build | C++, default |
|---|---|---|---|
| the suite in its modes, the deterministic outputs, the digest (`gates.sh`; `cpp/test.sh` sanity and regression) | pass | only the listed failures | pass |
| racy regressions 300 times, three 60 s soaks, 1e9 fuzzer operations, two 5 min concurrent fuzzers | pass | pass | pass |
| the race detector or ThreadSanitizer: the suite (C++ in four modes), a 20 s soak | pass, no report | only the four listed failures, no report | pass, no report |
| arm64 code (qemu-user, `-cpu max`, short), with and without the 16-byte swap | only the emulator's two huge-page tests | the four listed failures and the emulator's two | pass |
| 32-bit x86, short; `go vet` for arm, arm64, macOS and Windows | pass | `go vet` only, passes | not run |
| UndefinedBehaviorSanitizer, short, four modes | | | pass |

`go/test.sh regression --full` passes 16 of its 17 checks, the harness replay and its 166 blocks among them. The 17th, the
replay of the bug fixes, failed on six cases that did not build (*The gates' scripts*), none of them by this change. With their
files pinned the whole replay, run again in three parts, reproduces all 30 of its cases.

ConstantTime's timing (`TestTimingLeak`, 3 µs pad, 3 runs of each build): the largest KS distance is 0.013 with the change and
0.013 without it, over Go's two builds and C++.

Raw lines, in `lab/tp/search-cost/`: `ports-go-default.txt`, `ports-go-lab.txt`, `ports-cpp-default.txt` and
`ports-flood.txt`; `p0` is the tree without the change, `p0c` its copy, `p1` to `p3` the steps. `layout-hit.txt` and
`layout-first.txt`: tree, benchmark, order, round, ns/op. `ports-timing.txt`.

### A restore checks the search pressure

The C++ and Rust ports check what a snapshot's words index or hold before they use it, but took any search pressure. One
above 1, which only a crafted stream has, wrapped the search's budget, and a Rust build with overflow checks panicked. Both
now refuse it, and a refused restore clears the pressure with the rest (`TestSnapshotRefusesWildIndices`). Go still accepts
it, as it does the others of its kind. `main`'s ports have the same gap. Rust's sanity and regression steps, tallies and regrow
digest are as before in all three builds. So is its stress tier: the default build passes, both lab builds fail only the listed
tests, and ThreadSanitizer reports no race in any of them.

### A map run changes the runs after it

Either arm's rate can depend on what ran just before by more than this change is worth. Medians, Mops/s, of the build
without the change and of the pinned map:

| | in the merged build's reading (alternating pairs) | no map runs | 12 s of idle before every run | right after a map run of the same flood |
|---|---|---|---|---|
| Clepsydra, heavy16x | 40.7 | 48.8 | 48.2 | |
| the map, heavy4x | 56.6 | | 46.3 | 58.8 |

The first column is the reading's, a day before the others. It fits a map run that slows a Clepsydra run after it on
heavy16x (on the other floods Clepsydra's three rates lie within about 5%) and speeds up a map run after it, so
neither order of the arms can be taken as neutral. With the 12 s of idle all six floods read above 1.00 (heavy4x
1.072), on every flood but heavy16x because the map slows down; with Clepsydra idle before its run and the map right
after one of its own, heavy4x reads 0.887, heavy2x 0.975 and heavy8x 0.952. Six pairs each, for diagnosis: neither is
the bar's method. This is a possible cause of the order effect in R3's reading, which was left open there.

By the run just before, in the alternating readings themselves (medians; a flood's first pair left out, since another
flood ran before it), the effect is on the map and not on Clepsydra:

| rate after a map run / rate after a Clepsydra run | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x |
|---|---|---|---|---|---|---|
| Clepsydra, the merged build's reading | 1.021 | 0.998 | 1.015 | 1.013 | 1.020 | 0.996 |
| the map, the merged build's reading | 0.989 | 1.027 | 1.054 | 1.045 | 1.024 | 1.017 |
| Clepsydra, R3 | 1.000 | 1.002 | 0.995 | 1.110 | 0.999 | 1.145 |
| the map, R3 | 0.990 | 1.065 | 1.054 | 1.302 | 1.212 | 1.366 |

So heavy16x's lower rate in the reading is not the work of the run just before it: either it lasts longer than one run
or it was that day's. In a pair of these readings both arms follow the same kind of run, so each median mixes the two
states evenly. The
mechanism is not known; memory handed back to the host between runs (free page reporting in the WSL guest) would
fit, and was not tested.

Raw lines, in `lab/tp/search-cost/`: `candidate.txt`, `parts.txt`, `prefetch.txt`, `ceilings.txt`, `pause-12s.txt`,
`after-map.txt`; `bench-ab.txt`, `prefetch-1t.txt` (`C` the change, `L` with the loads; `small`: InsertSteady's table is the
same in both) and `timing.txt`. Builds of `bench/h2h --features lab`: `rs-base` is ebdb4ad's (sha256
9bcb0630dcf252d4a325e1004ddad68434811cd0fe8d0c36828642c6a8b11918), `v-final` the change's
(c274b48edb5549d181b4b7d20081779e41d5f8c1f7b997b908484d19b51d518e), `v-stack+b2` the one the prefetches were measured on.

### Looks at the map

The change was run against the map before any rule for a reading was written: six alternating pairs a flood, in the
reading's shape. These are not a reading and can't stand for one; they are here because they were seen.

| median of 6 pairs, against the map | heavy1x | heavy2x | heavy4x | heavy8x | heavy16x | light16x |
|---|---|---|---|---|---|---|
| the change | 1.178 | 0.867 | 0.960 | 1.133 | 1.100 | 1.480 |
| the change and `lto=fat` | 1.283 | 1.080 | 1.013 | 1.114 | 1.158 | 1.420 |

Without `lto=fat` two floods are under 1.00, so nothing here suggests that the bar is met. Raw lines: `look-map.txt`,
`look-map-lto.txt`, in the same folder.

### Left open

- Whether the bar's build may use `lto=fat`.
- The bar's next reading. Its pairs are to be warmed: an uncounted run of the same arm right before each timed one
  (`TP_WARM=1`, `pair.sh`), so that each arm is read in the state its own runs leave. Its rule is `lab/tp/warm-rule.txt`; no
  run of this kind has been made.
- The port does not hold by its rule in Go's default build (CheckAndTouchHitHot, *In Go and C++*), for where the code lies.
- No arm64 hardware and no Windows has run the change: there it compiles and passes clippy.

## A review of the cheaper search and the merge (2027-01-01)

Made after the sections above, which are left as they were written.

### Corrections

- **"No arm64 hardware and no Windows has run the change"** (*Left open*) no longer holds. At 7e4c9d0 the checks on
  GitHub ran the Rust port's default build in four modes on x86-64 Windows and on arm64 macOS, its lab builds on arm64
  macOS (`lab-macos`: the modes and the regrow digest), and the C++ suite on x86-64 Windows (MSVC). Go's change has run
  on neither Windows nor arm64 hardware, and C++'s not on arm64 hardware.
- **"In ConstantTime whether the store happens depends on the pressure alone"** (*Answers*) is wrong. It depends on whether
  the search succeeded too: at the resting 65,536 a failed search stores nothing and a successful one stores. The value
  stored before the change already differed by the outcome, so the store carries no new input, and the timing test above
  read no difference.
- **Not measured**: Go's default build and C++ at 12 threads. Only Go's `tfdrip,tfregrow` build ran the floods.
- **"`main`'s ports have the same gap"** (*A restore checks the search pressure*): `main` refuses the pressure too, since
  27aaeb0.

- **"`go/test.sh regression --full` passes 16 of its 17 checks"** is superseded: at 7e4c9d0 it passed 17 of 17 in one run
  (the Ryzen host under WSL), and so did `main` at dcd3074.

### Checks run again

- Each commit from ae71891 to 7e4c9d0, and `main`'s 27aaeb0 and dcd3074, alone: the short suite of every language it
  touches (Go and Rust in the default and `tfdrip,tfregrow` builds, C++ by `ctest`). The default builds and C++ pass; the
  `tfdrip,tfregrow` builds fail only the tests the expected-failure lists name.
- After the fixes below, on the Ryzen host under WSL: the whole suite under ThreadSanitizer in all four modes, the soaks, the
  fuzzers and the racy regressions (300 runs each), for the Rust port (`main`'s, the lab's default and `tfdrip,tfregrow`) and
  C++ (`main`'s and the lab's). No race report; the `tfdrip,tfregrow` build fails only what its list names. The lab's default
  ran through `rust-gates.sh stress`; the others ran one test per process, several at once. The counter sums were changed
  after the lab's race runs; its sanity and regression tiers ran on the final code.
- The C++ suite built for x86-64 Windows (Clang, libc++, mingw) passes on Windows in all four modes, and its snapshot tests
  pass on arm64 under emulation. GCC and MSVC have not built the new test lines.
- `gates.sh` (`tfdrip,tfregrow`: `equal digest suites`, with a stray `TF_FUZZ_CASE` set) and `rust-gates.sh`'s `sanity`,
  `regression`, `stress` and `perf` steps ran for real with the changes below, and pass. The perf step (against 8b3ba44, limit
  1.20) is a gate, not a speed reading.

### Found and fixed

- A restore in the C++ and Rust ports accepted a slot or stash word with the busy tag, and a hot entry whose newest or
  saturated unit was past `MaxTick`'s. Restored, the first hangs a later touch, which waits for a move that never ends; the
  others overflow the sums made with them (a Rust build with overflow checks panics). Both ports refuse all three, and
  `TestSnapshotRefusesWildIndices` has the cases. Go accepts such a stream as before: a snapshot is trusted input.
- C++ subtracted a snapshot's wall time from the present one as signed integers, which a crafted time near the bottom of
  `int64` overflows (undefined in C++). It wraps now, as Go and Rust do.
- The lab's Rust port summed a count's places (`evictions_sum` and the rest) with checked additions: a restored count near
  the top of `u64` panicked a build with overflow checks at the next sum. It wraps now, as Go and C++ do. `main` keeps each
  count in one place and has no such sum.
- A sweep found these: values written into a snapshot's words with the check words recomputed, each restored filter then
  driven by touches, counts, conditional touches, batches, evictions by new keys, decay, merges and a second snapshot.
  Every word took 15 fixed values and 12 single-bit changes, then two to eight random words changed at once. On the fixed
  code it finds nothing in `main`'s and the lab's C++ (built to trap undefined behaviour) or in the Rust port (`main`'s, and
  the lab's default and `tfdrip,tfregrow`): about 98,000 cases each. A `Resizable` cannot be restored, so no resize is reached.
- `rust-gates.sh` could judge an earlier run's output files: a `rust/test.sh` that died before its runs left them in
  place. Each of its `test.sh` steps now starts from an empty folder.
- `gates.sh` dropped a fixed list of inherited `TF_` variables, not all of them: an inherited `TF_FUZZ_CASE` made the
  fuzzer run one case and pass. The saved commands of the runs above set none.
- `rust-gates.sh`'s perf step passed when `rust/test.sh perf` died before giving a verdict. It fails now.
- `gates_empty_test.sh` has all three cases, and they fail on the scripts as they were.
- Nothing asserted that a refused restore clears the search pressure: with that line gone C++'s test still passed, and
  Rust's failed only by overflow in a debug build. `TestSnapshotRefusesWildIndices` asserts it in both.
- Both ports' READMEs said a refused restore leaves the filter empty. It empties the table, the stash and the hot entries;
  the overflow table and the repeat log may keep what the stream had.

### Where the evidence is

The folders under `~` that this notebook names (`~/lab-tp-out`, `~/lab-sp-out` and the rest) were deleted on 2027-01-01
in a cleanup of test folders. Their contents, without cargo and CMake build folders, are kept outside the repository
(`wsl-test-folders-2027-01-01.tar.xz`). The pinned map runner and the six floods were restored, and `lab/tp/pinned.sh`
accepts them. Every build this notebook names by sha256 is in that copy, and its hash matches. Of the other paths under
`~` that the two branches cite, two cargo target folders are only in the system backup of 2026-12-26 (a build makes them
again), and those in neither were gone before that date, removed by the runs that made them (`lab/w16.sh`'s query
folders, `go/verify/tla.sh`'s temporary folders) or were never files (a CI path, wildcards). No cited file is known to be
lost. Other programs built in the skipped build folders may exist nowhere. The logs of the check
tables above are there too. The `tfdrip,tfregrow` race run of the cheaper search's first table has no line judging its
failures against the list; judged from its saved outputs, they are the listed ones, with no ThreadSanitizer report.
