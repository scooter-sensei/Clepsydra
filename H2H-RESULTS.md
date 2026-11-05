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
