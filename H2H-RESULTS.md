# Head-to-head lab 2026-11

Branch `lab/h2h-2026-11` from `main` (c0000a1). Goal: the head-to-head's floods (docs/artifact/head-to-head.md, part 1) faster on the Ryzen host at the same bytes per key, with no answer worse. Every rule below was committed before any reading of its arm.

## Host

Ryzen host (docs/README.md#hosts): AMD Ryzen 5 4600H under WSL2, 12 threads, 7.6 GB, Go 1.24.7 (`GOTOOLCHAIN=local`), `perf` with hardware counters. The traces are the paper's (`h2h gen -n 262144`, the hashes of docs/artifact/head-to-head-ryzen.md), at full scale.

## What the floods spend, before any arm

Instruments, added on this branch: `h2h split` replays a trace on one thread and times each op by RDTSCP, apart for a record's first op (the key's first touch in the record) and its repeats (the same key, the same tick: lines already cached); `TF_LAB_CEIL` (not committed: a scratch build) removes one part of the path to read its ceiling.

At c0000a1, one thread, mean ns per op (the RDTSCP pair adds ~30 ns):

| flood | first touches | repeats | share of the time in repeats |
|---|---|---|---|
| heavy1x | 1,220 (571,554) | 120 (6.19 M) | 51% |
| heavy4x | 1,990 (1.50 M) | 181 (24.7 M) | 60% |
| heavy16x | 2,494 (5.20 M) | 229 (98.7 M) | 63% |
| light16x | 1,632 (5.20 M) | 101 (19,000) | 0% |

Ceilings (one run each, mean ns; first / repeat):

| removed | heavy4x | heavy16x | light16x |
|---|---|---|---|
| none | 2,035 / 181 | 2,527 / 219 | 1,550 / – |
| the overflow read on a hit | 2,072 / **113** | 2,445 / **112** | – |
| the register's estimate on a hit | 2,049 / 153 | 2,515 / 184 | – |
| the overflow read on a first touch | 1,902 / 189 | 2,335 / 226 | 1,518 |
| the cuckoo search (evict at once) | **1,590** / 184 | **1,952** / 217 | **1,072** |

Hardware counters, heavy4x `t1` with and without the overflow read on a hit (24.7 M repeats): the read costs **268 cycles, 700 instructions and 134 loads per repeat**, 0.49 branch misses and 0.11 L1 misses. A repeat's overflow read is instruction-bound, its lines in L1. The repository's overflow benchmarks (`TouchOverflowLive`, `CountOverflowLive`) cycle 32,768 keys, a working set past L2: they time the memory, not the decode, which is why E43 and E45 (15.5% fewer instructions) read no fewer cycles there.

Profile, light16x, 12 threads: `claimAt` allocates on every eviction (its three `defer`s sit inside its retry loop, so they are heap defers and their closures escape: `newobject`, `deferproc`, `newdefer`, about 7% of the CPU on one thread); the shared `pressure` word is stored on every search (3% at 12 threads).

## Gates

For every arm: `./test.sh sanity`; `TF_EXP=1 go test -count=1 -run '^TestAnswerDigest$' -v . | grep '^cell ' | diff - verify/expected/answer-digest.txt`; `go run ./cmd/tfbench -exact | diff - verify/expected/exact.txt`. An arm that keeps answers byte for byte must pass them with no diff; an arm that changes answers reports every cell and line that moves.

## Method for readings

- Speed: one binary per arm (`go build -o … ./cmd/h2h`), 6 pairs of `h2h run -pass t1` (or `t12 -threads 12`) on one trace, base and arm alternating, the order reversed on even pairs; the reading is the time ratio arm/base per pair. Nothing else of this lab runs meanwhile.
- `h2h split`: 3 pairs, the mean per class.
- Accuracy (arms that change answers): `h2h run -pass acc` on each of the six traces, 3 rounds per arm (the keyed hash differs per process), pooled; false-allow and false-deny with Wilson 95% intervals; rule 1 of the head-to-head (no probe with at least 4 events has `Upper` below the truth).

## Arms and their rules

### H0: the eviction without heap defers

The eviction tail of `claimAt` (victim stripe, eviction count, move count, install, stash) moves into a function of its own with no loop, so its three defers are open-coded and nothing escapes. Answers identical.

Rule: (1) the gates pass with no diff; (2) light16x `t1`: ratio ≤ 0.98 in at least 5 of 6 pairs; (3) heavy16x `t1`: no more than 1 of 6 pairs above 1.02.

### H1: entry-free hits (original)

The overflow table holds two kinds of thing for a key: its own entries (its dropped histories, matched by fingerprint) and the floors (anonymous counts of histories that left a full bucket). E53 skipped the whole read for keys installed with nothing in the overflow table, but a floor at the install might hold the key's own history, so floors set its bit, and under a 16x flood every bucket has one: 99.1% of keys carried the bit and nothing was skipped.

The two kinds are separable. While a key is in the table no history of its own can enter the overflow table: only a spill writes there, and a key is spilled only from the stash or an eviction without a stash, never while it holds a slot (its claim stripe orders a returning key's recall after a spill from its stash set: the spill runs under the set's lock, and the recall reads the set under it). So every entry that matches a resident key's fingerprint after its install is another key's: reading it adds only noise. A floor may hold the key's own history from before its install and is kept.

The change: word0's bit 45 (E53's, `spillBit`; MaxTick 2^46 − 1 → 2^45 − 1, 1.1 years at 1 µs) is set at the install if the key's history came back from the stash or the wait room, or the overflow read before the install found an entry of its own (a fingerprint match: `Count > 0`; a floor alone does not set it). A touch or count of a key found in the table or the stash with the bit clear reads its two buckets' floors only (two words, no entry decoded); with the bit set, or a key in neither, the whole read as before. ConstantTime reads everything, as before.

What it can change: answers of resident keys lose other keys' fingerprint matches (Count, Upper, Seen, Degraded can only fall, never below the key's own truth); MaxTick halves.

Rule: (1) sanity, `go test -race -short`, the soaks (`TF_SOAK`) and the fuzzers (`TF_FUZZ=1e8`, `TF_CFUZZ=2m`) pass; (2) accuracy: rule 1 of the head-to-head holds on every flood; false-allow 0; false-deny's interval not above the base's on any flood; (3) heavy16x `t1`: ratio ≤ 0.83 (1.20x) in 6 of 6 pairs; heavy4x ≤ 0.95 in at least 5 of 6; heavy1x and light16x no more than 1 of 6 above 1.03; (4) heavy16x `split`: repeat mean ≤ 0.70 of the base's. The gates' diffs are reported (answers move by design).

### H2: SWAR matching in the regime where it pays (E43 re-read)

`overflow-swar-all-paths.patch` (E43), unchanged: each word's three fingerprints matched at once. E43 and E45 were read on a memory-bound benchmark; the flood's repeats are instruction-bound (above).

Rule: (1) the gates pass with no diff; (2) heavy16x `t1`: ratio ≤ 0.93 in 6 of 6 pairs; (3) heavy1x, heavy4x and light16x no more than 1 of 6 pairs above 1.02.

### H3: the first touch's misses together

On a touch whose line scan missed (a first touch), before the claim stripe: prefetch the key's two overflow buckets (if the overflow table may hold a live entry) and its stash set (if the stash may), so their misses overlap the stash recall, the search and the eviction instead of following them. When the search pressure is at its top (≥ 15/16), the victim is chosen before the search and its stash set prefetched, so the stash write's miss overlaps the search's. E42 prefetched the buckets right after hashing on every touch, hits included, on a KVM guest; this does it on misses only. Answers identical.

Rule: (1) the gates pass with no diff; (2) heavy16x `split`: first-touch mean ≤ 0.92 of the base's, repeat mean ≤ 1.02; (3) light16x `t1`: ratio ≤ 0.95 in at least 5 of 6 pairs.

### H4: the saturation shortcut on the Ryzen host (E32 re-read)

`saturation-shortcut.patch` (E32), unchanged: while the search-pressure EWMA reads 15/16 or more, a first touch evicts without searching; 1 in 16 still search. E32 read 1.1–1.6x on the one-event flood on a KVM guest whose noise put its bar out of reach.

Rule: (1) sanity passes; the gates' diffs reported; (2) accuracy as H1's (2); (3) light16x `t1`: ratio ≤ 0.85 in 6 of 6 pairs; heavy16x ≤ 0.95 in at least 5 of 6.

### H5: no stores of unchanged shared words

`claimAt` stores `pressure` after every search, the same value once it saturates; the overflow table stores `sat` on every saturated add. Store only when the value changes. Answers identical.

Rule: (1) the gates pass with no diff; (2) light16x `t12`: ratio ≤ 0.95 in at least 5 of 6 pairs; (3) `t1` of light16x and heavy16x no more than 1 of 6 pairs above 1.02.

### The stack

The arms that pass, together, against c0000a1: all six floods, `t1` and `t12`, 3 pairs each; `split` on heavy16x and light16x; accuracy as H1's (2). Reported against the head-to-head's competitors' medians in docs/artifact/head-to-head-ryzen.md (not rerun).

### H6: Bloom buckets instead of floors (original; accuracy)

Added before any reading of it (and before H0–H5's readings).

Why the 8x and 16x floods deny nearly everyone: when both of a history's buckets are full, a floor rises, and a floor covers every key whose fingerprint picks it, a third of the keys reading that bucket. Past ~4.5x the table's slots in heavy keys every bucket overflows, every floor reaches the flood's weight (21), and every key reads `Upper` ≥ 21: 98.99% and 99.89% of keys under the limit denied (docs/artifact/head-to-head-ryzen.md). A floor is a set-membership structure with a false-positive rate of 1/3. At 8x the overflow table holds about 10 bits per history it must keep (2.74 MB for ~2.1 M histories): a Bloom filter at 10 bits per element errs on about 1%.

The change: a bucket whose add finds both candidate buckets full converts (one of them, the one picked for the floor today) into a **Bloom bucket**: every live entry's fingerprint and the newcomer's set k = 4 positions (from the 14-bit fingerprint) in a 448-bit filter over words 1–7, and word 0 keeps one summary, the largest count and newest slice of everything in it (a floor's 7 bits) with bit 63 set. A later add to a Bloom bucket raises the summary, then sets its bits. A read of a Bloom bucket adds the summary to `Upper` (as a floor: never to `Count`) only if all k of the key's positions are set. The three floors go (entry 0's 21 bits now hold nothing in an entry bucket). A bucket stays a Bloom bucket until its summary's slice dies; the epoch sweep then clears it. Conversion is ordered against adds and reads by freezing: the converter sets bit 63 of word 0 (frozen while its low 21 bits are 0), then of each word (free in an entry bucket: three entries fill 63 bits), so every add's CAS on a frozen word fails and every read that sees word 0 frozen, or changed across its loads, loads again.

What it can change: `Upper` of keys whose history is in a converted bucket rises to the bucket's summary (as a floor's would); every other key reading a Bloom bucket gets the summary only on a false positive (~1.4% per bucket at 49 members, ~14% at 107, k = 4), instead of a third of them; `Count` of a converted history is lost (as a floored one's is); `Floored()` counts histories that went into a Bloom bucket.

Rule: (1) rule 1 of the head-to-head (no probe with at least 4 events reads `Upper` below the truth) holds on every flood, 3 rounds; false-allow 0; (2) false-deny at heavy8x ≤ 10% and at heavy16x ≤ 50%, pooled over 3 rounds, and on heavy1x, heavy2x, heavy4x and light16x not above the base's interval; (3) the fuzzer (`TF_FUZZ=1e8`), the soaks (plain, `-race`, Background, tags 8) and the concurrent fuzzers (2 minutes, plain and tags 8) pass; (4) sanity: every test that fails names a floor's semantics (three floors, a floor per fingerprint), and each is listed with why; any other failure fails the arm; (5) speed reported, not judged (heavy16x `t1`, 3 pairs).

## Readings

Written after the readings. Every arm was read against the same base binary (0eec769: c0000a1's library, this branch's instruments), each arm's binary built from its own branch off 6a41545 (`lab/h2h-H0` … `lab/h2h-H6`). Speed: 12:45–13:57 UTC, nothing else of this lab on the host, the load average 2.18 at the start (the gates had just finished). Every pair's line is in `lab/readings-main.txt`; every accuracy pass's in `lab/acc.txt`.

### Gates

| arm | sanity | answer digest (30 cells) | `tfbench -exact` |
|---|---|---|---|
| H0 | pass | identical | identical |
| H1 | pass | 13 cells move (count, contains, batches; not ConstantTime's); every cell's end state (evictions, folded, floored, the table's hash) identical | identical |
| H2 | pass | identical | identical |
| H3 | pass | identical | identical |
| H4 | pass | all 30 move (as E32's) | identical |
| H5 | pass | identical | identical |
| H6 | pass (no test failed: rule 4 holds with nothing to list) | 9 move | identical |

### Speed: time ratio arm/base per pair (min–max, geometric mean), one thread unless `t12`

| arm | flood | pairs | ratio | geomean | median seconds, base → arm |
|---|---|---|---|---|---|
| H0 | light16x | 6 | 0.764–0.825 | 0.793 | 8.71 → 6.88 |
| H0 | heavy16x | 6 | 0.938–0.958 | 0.947 | 33.71 → 32.03 |
| H1 | heavy16x | 6 | 0.732–0.739 | 0.735 | 33.62 → 24.74 |
| H1 | heavy4x | 6 | 0.720–0.733 | 0.725 | 7.19 → 5.21 |
| H1 | heavy1x | 6 | 0.915–0.970 | 0.948 | 1.32 → 1.25 |
| H1 | light16x | 6 | 0.949–0.982 | 0.969 | 8.37 → 8.14 |
| H2 | heavy16x | 6 | 0.932–0.942 | 0.938 | 33.52 → 31.53 |
| H2 | heavy1x | 6 | 1.022–1.105 | 1.047 | 1.29 → 1.34 |
| H2 | heavy4x | 6 | 0.985–1.016 | 0.998 | 7.12 → 7.10 |
| H2 | light16x | 6 | 0.966–0.986 | 0.976 | 8.23 → 7.99 |
| H3 | light16x | 6 | 0.933–0.962 | 0.951 | 8.09 → 7.69 |
| H4 | light16x | 6 | 0.622–0.655 | 0.640 | 8.04 → 5.16 |
| H4 | heavy16x | 6 | 0.863–0.864 | 0.863 | 33.44 → 28.85 |
| H5 | light16x `t12` | 6 | 0.913–1.033 | 0.977 | 1.79 → 1.75 |
| H5 | heavy16x `t12` | 6 | 0.966–1.051 | 1.006 | 5.16 → 5.21 |
| H5 | light16x | 6 | 0.986–1.010 | 0.999 | 8.08 → 8.11 |
| H5 | heavy16x | 6 | 0.951–0.971 | 0.962 | 33.46 → 32.24 |
| H6 | heavy16x | 3 | 0.919–0.923 | 0.922 | 33.38 → 30.81 |

`h2h split`, heavy16x, mean ns per op over 3 pairs (first touches / repeats): H1 2,574 / 228 → 2,519 / 148 (repeats 0.651); H3 2,545 / 228 → 2,341 / 224 (first touches 0.920, repeats 0.981).

### Accuracy: 3 rounds per arm, pooled (63,000 probes over the limit, 120,000 under it per heavy flood)

False-allow is 0 for every arm on every flood, and no probe with at least 4 events reads `Upper` below the truth in any arm (rule 1 of the head-to-head). False-deny, % [Wilson 95%], and the mean |estimate − truth| over every probe:

| flood | base | H1 | H4 | H6 |
|---|---|---|---|---|
| heavy1x | 0.003 [0.001, 0.009], 0.292 | 0.004 [0.002, 0.010], 0.292 | 0.007 [0.004, 0.014], 0.291 | 0.005 [0.002, 0.011], 0.292 |
| heavy2x | 0.083 [0.069, 0.101], 0.345 | 0.085 [0.070, 0.103], 0.344 | 0.084 [0.069, 0.102], 0.344 | 0.078 [0.064, 0.096], 0.345 |
| heavy4x | 0.276 [0.248, 0.307], 0.377 | 0.305 [0.275, 0.338], 0.381 | 0.257 [0.230, 0.287], 0.374 | 0.276 [0.248, 0.307], 0.379 |
| heavy8x | 98.966 [98.907, 99.022], 3.918 | 98.954 [98.895, 99.010], 3.914 | 99.000 [98.942, 99.055], 3.914 | **4.191 [4.079, 4.306]**, 6.517 |
| heavy16x | 99.885 [99.864, 99.903], 5.738 | 99.880 [99.859, 99.898], 5.747 | 99.869 [99.847, 99.888], 5.739 | **28.129 [27.875, 28.384]**, 7.068 |
| light16x | 0 [0, 0.002], 0.617 | 0 [0, 0.002], 0.617 | 0 [0, 0.002], 0.616 | 0 [0, 0.002], 0.617 |

H6's count error per probe class, heavy8x (base → H6): offenders 19.97 → 19.17, flood keys 9.84 → 17.92, base keys 1.06 → 1.00, never sent 0.058 → 0.001. A Bloom bucket keeps no member's own count: flood keys whose entry was converted read `Count` 0 (their `Upper`, the summary, still denies them), where the base kept 23 exact entries a bucket and floored the rest. Probes of one-event keys reading `Upper` below the truth (shed under `SpillMin`, rule 1's amended exception) rise from ~200 to ~19,000 a round at 8x: under H6 they are no longer covered by a floor.

### Mechanisms checked after the readings

- **H0.** Not garbage collection (3 GC cycles in the base's light16x run, 2 in H0's). `perf stat`, light16x `t1`, whole process: instructions 45.91 → 39.39 G (−1,254 an insert: the heap defers' `deferproc`, `newdefer`, `deferreturn`, `popDefer` and the three closures' allocation), L1 misses 142 → 120 M, dTLB misses 25.4 → 17.4 M (the allocations streamed through fresh memory), cycles 24.20 → 20.69 G.
- **H1.** The repeat's overflow read goes from 46 entries and two floors to two floors: 228 → 148 ns a repeat at 16x (the ceiling without any overflow read was 112).
- **H6.** Faster as well (0.92 at 16x): a read of a Bloom bucket tests four bits instead of decoding 23 entries.

## Verdicts

| arm | verdict | by its rule |
|---|---|---|
| H0 eviction without heap defers | **passes** | light16x 6 of 6 pairs ≤ 0.98 (0.764–0.825); heavy16x none above 1.02; answers identical |
| H1 entry-free hits | **passes speed and accuracy**; rule 1's stress checks below | heavy16x 6 of 6 ≤ 0.83 (0.732–0.739); heavy4x 6 of 6 ≤ 0.95; heavy1x, light16x none above 1.03; repeats 0.651 ≤ 0.70; false-deny intervals overlap the base's on every flood |
| H2 SWAR match (E43 re-read) | **fails** | heavy16x 0 of 6 ≤ 0.93 (0.932–0.942); heavy1x 6 of 6 above 1.02 (1.022–1.105) |
| H3 first-touch prefetch | **fails** | first touches 0.920 against ≤ 0.92 (2,341 / 2,545 ns, 0.92009); light16x 2 of 6 ≤ 0.95 against 5 |
| H4 saturation shortcut (E32 re-read) | **passes** | light16x 6 of 6 ≤ 0.85 (0.622–0.655); heavy16x 6 of 6 ≤ 0.95 (0.863–0.864); false-deny intervals overlap the base's |
| H5 no stores of unchanged shared words | **fails** | light16x `t12` 1 of 6 ≤ 0.95 (0.913–1.033) |
| H6 Bloom buckets | **passes rules 1, 2, 4 and 5**; rule 3's stress checks below | heavy8x 4.19% ≤ 10%; heavy16x 28.13% ≤ 50%; heavy1x, 2x, 4x, light16x within the base's intervals; false-allow 0; no `Upper` low with ≥ 4 events; sanity with no failure |

H3's first-touch reading misses its bar by 0.0001 and is recorded as failed: a rule that fails as written is not overridden (docs/artifact/method.md).

## H6's defect, found by the stack's gates

The stack's sanity run failed `TestGhostEpochRace` once (its ConstantTime pass: the unit suite again): a history read `Upper` 0 right after its add, at a tick where it was live. H6 alone had passed sanity and its stress checks (the race detector's short suite runs the test at 8 rounds). Amplified, 200 runs of the test (40 rounds each): base 0 failures, H6 v2 14, the stack 14. Every failure was in a one-bucket round.

Two causes, each fixed and each read by the same 200 runs:

1. **An add wrote into the filter's bits.** An add that scanned a bucket as an entry bucket loads the free slot's word again before its CAS; if the bucket had converted meanwhile, that word was Bloom bits, which (v2) left bit 63 clear, so the CAS took it as an entry word and succeeded, and the history went where no read decodes entries. v3: every word of a Bloom bucket keeps bit 63, which an add takes as "not an entry word" and looks again. 14 → 8 failures in 200.
2. **ABA on the summary.** A lab trace of every write to the bucket's word 0 (not kept) showed, at a failure: the newest add (slice 548) raised the summary to `7c` (count 31, slice 548 mod 4 = 0), and the next write was an add of slice 545 at epoch 546 that set it to `7d` (slice 545, dead), its CAS succeeding against `7c`. That add had loaded `7c` four slices earlier, when `7c` meant slice 544, passed its epoch check, and was descheduled (8 goroutines on 2 processors) while the summary went `7d`, `7e`, `7f`, `7c`. A saturated summary is count 31 and a 2-bit slice: four values, so the word repeats every four slices. A floor's word never did (entries 1 and 2 share it). v4: the summary keeps its slice mod 2^42 in bits 21–62 of word 0 (unused in a Bloom bucket), which reads and writes decode; the word doesn't repeat, and the summary's slice can only grow. 0 failures in 200 runs, then 0 in 600 more; `go test -race -count=20 -run '^TestGhost'` passes.

The accuracy readings above are v1's (the binary built at the readings' start); v2 read 4.38% [4.27, 4.50] at heavy8x and 29.37% [29.11, 29.62] at heavy16x (441 Bloom bits instead of 448). v4's, and its gates and stress checks, are below.

### H6 v4: gates, accuracy, stress

Sanity passes (9 digest cells move, `tfbench -exact` identical). Accuracy, 3 rounds pooled: false-allow 0 on every flood, no `Upper` low with at least 4 events; false-deny heavy1x 0.001% [0.000, 0.005], heavy2x 0.102% [0.085, 0.121], heavy4x 0.258% [0.231, 0.289], **heavy8x 4.411% [4.296, 4.528]**, **heavy16x 29.315% [29.058, 29.573]**, light16x 0; count error 0.291, 0.347, 0.376, 6.520, 7.068, 0.617. Stress (as H1's): the race detector's short suite, the four soaks, `TF_FUZZ=1e8` (0 answers low behind a live floor, against the base's 48,876 in the same 115 cases: a key whose second history goes into a Bloom bucket it is already a member of adds to the summary instead of taking the larger, which closes the floored-twice exception of paper §6.4; 8.16 M answers `Saturated`, against 3.91 M), both concurrent fuzzers and `replay.sh stress 100`: all pass. Speed, heavy16x `t1`, 3 pairs: 0.941–0.946 (v1: 0.919–0.923; the long slice's decode and bit 63 on every word).

## The stack

`lab/h2h-stack`: H0, H1, H4 and H6 v4 (H2, H3 and H5 failed their rules), with H1's floors-only read turned into a Bloom bucket's summary for its members (`floors` in ghost.go; a member's own history can be in a Bloom bucket only from before its install: an entry converted after it is another key's). Gates: sanity passes (30 digest cells move, as H4's alone), `tfbench -exact` identical; 200 runs of `TestGhostEpochRace` 0 failures; stress as H1's, all pass. Readings 3 pairs per flood and pass, base first on odd pairs (`lab/readings-stack.txt`, `lab/acc-stack.txt`).

| flood | `t1` ratio (geomean) | speedup | `t12` ratio (geomean) | speedup | median s, `t1` base → stack | `t12` |
|---|---|---|---|---|---|---|
| heavy1x | 0.648–0.729 (0.688) | 1.45x | 0.758–0.774 (0.766) | 1.31x | 1.43 → 1.00 | 0.23 → 0.18 |
| heavy2x | 0.621–0.629 (0.624) | 1.60x | 0.699–0.721 (0.708) | 1.41x | 3.18 → 1.98 | 0.50 → 0.35 |
| heavy4x | 0.566–0.573 (0.570) | 1.75x | 0.644–0.667 (0.658) | 1.52x | 7.21 → 4.09 | 1.11 → 0.74 |
| heavy8x | 0.596–0.603 (0.600) | 1.67x | 0.709–0.716 (0.714) | 1.40x | 15.97 → 9.57 | 2.44 → 1.75 |
| heavy16x | 0.617–0.621 (0.619) | 1.62x | 0.670–0.691 (0.680) | 1.47x | 33.79 → 20.87 | 5.18 → 3.56 |
| light16x | 0.490–0.501 (0.496) | 2.02x | 0.551–0.623 (0.597) | 1.68x | 8.08 → 4.00 | 1.81 → 1.12 |

`h2h split`, 2 pairs, mean / p99 / p99.9 ns: heavy16x first touches 2,564 / 5,280 / 37,415 → 1,494 / 2,976 / 20,363, repeats 230 / 296 / 576 → 154 / 240 / 296; light16x first touches 1,574 / 2,810 / 24,706 → 808 / 1,603 / 13,666.

Accuracy, 3 rounds pooled: false-allow 0 everywhere, no `Upper` low with at least 4 events; false-deny heavy1x 0.003%, heavy2x 0.083%, heavy4x 0.252% [0.225, 0.282], **heavy8x 4.487% [4.372, 4.606]** (base 98.966%), **heavy16x 29.075% [28.819, 29.333]** (base 99.885%), light16x 0; count error 0.291, 0.342, 0.376, 6.524, 7.063, 0.617 (base 0.292, 0.345, 0.377, 3.918, 5.738, 0.617).

Against the head-to-head's competitors (their medians in docs/artifact/head-to-head-ryzen.md, read at dfca83c on this host and not rerun here; the base itself reads faster than dfca83c did), in Mops/s, one thread / 12 threads:

| flood | the stack | `pingora-limits` | exact sharded map |
|---|---|---|---|
| heavy4x | 6.40 / 35.4 | 10.15 / 88.79 | 13.80 / 53.66 |
| heavy16x | 4.98 / 29.2 | 10.16 / 86.73 | 12.29 / 42.63 |
| light16x | 1.30 / 4.66 | 6.28 / 45.66 | 2.01 / 4.68 |

and the strict limit's false denies at heavy8x and heavy16x: the stack 4.5% and 29.1%, `pingora-limits` at equal bytes 100% and 100%, at 8x its bytes 69.1% and 96.9%, the exact map 0% at 61–120x the bytes.

## Decisions left to the user

- **H1** takes word0's bit 45: MaxTick 2^46 − 1 → 2^45 − 1 (2.2 → 1.1 years of the built-in clock at 1 µs; 1,115 years at the head-to-head's 1 ms). A snapshot format version would have to change with it (D27's word0).
- **H6** replaces floors by Bloom buckets: false denies past ~4.5x the slots fall from ~99% to 4.4% (8x) and 29% (16x), and the floored-twice exception closes, but the count error of flooded keys rises (heavy8x 3.92 → 6.52: a converted bucket keeps no member's own count, where floors kept 23 exact entries a bucket and covered a third of its keys). The overflow table's format changes with it (a port's ghost table; the conformance vectors still pass).
- **H4** is E32 re-read: its verdict reverses on this host (the one-event flood 1.56x, the 16x flood 1.16x; answers move in all 30 digest cells, false denies non-inferior).
- **H0** changes nothing a caller can see.

## Not built: directions these readings point to

- **Install-time recall instead of H1's bit.** A first touch that finds its own entries in the overflow table merges them into its register (at the slice's end, which keeps `Upper` a bound) and a spill merges into a matching entry by the larger count instead of the sum: safe for a fingerprint shared by two keys (the larger bounds each), and exact for one key, whose register then holds its earlier history. Every resident key then reads only the Bloom part, with no bit; reads of keys in the stash would skip entries too.
- **Staged Bloom buckets.** Convert one word at a time, keeping the heaviest histories as exact entries while the filter's members stay under ~8 bits each: about 3 points of heavy8x's count error back for about 2 points of false-deny (a model from H6's numbers, not read).
- **The Bloom part out of line.** The summaries and filters of the buckets a key reads, in a table small enough for L2, would let a resident key's touch skip the overflow table's two lines entirely; a cold hit with the overflow table live then costs one line, not three.
