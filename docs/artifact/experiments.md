# Reverted experiments as re-runnable patches

Every `*.patch` in `go/verify/experiments/` is a plain `git diff` against **fbe6968** (Go 1.24.7; the module was then at the repository root, as
`github.com/scooter-sensei/temporalfilter`), except
`lockfree-dup-repair-70546b2.patch` (applies to **70546b2**) and
`insert-saturated-bench-b3e9aa5.patch` (adds 378bc37's saturated-insert
benchmark to **b3e9aa5**, for the speed comparison in `verify/speed.sh`).

```sh
git clone /mnt/project-files/temporal-filter tf && cd tf && git checkout fbe6968
git apply verify/experiments/<name>.patch     # or: verify/experiments.sh, verify/ab.sh
```

The experiment code was recovered from the project thread, which
recorded the edits as Python and heredoc scripts. Each patch's notes say where
the code was ported to HEAD and how. ("HEAD" in these notes means fbe6968.)
The raw logs of the checks below were not kept; `verify/experiments.sh`
re-runs every deterministic one and `verify/run.sh` compares the result with
`verify/expected/experiments.txt`.

Each patch was applied to a fresh worktree at fbe6968 and checked with
`git apply`, `go build ./...`, `go vet ./...` and `go test -short -count=1 ./...`.
Nine patches were also run with `go test -race -short -count=1 .`
(see the race check section at the end). No speed benchmarks were run. Any
ns/op in the notes are the numbers first recorded, given as context only.

## Status

| patch | applies / builds / vet | `go test -short ./...` | deterministic result |
|---|---|---|---|
| oldest-first-eviction | yes | **FAIL (intended)**: TestSprayCannotEvictRepeatOffender; also TestTouchRacingRelocationKeepsCounts (hot keys evicted) | spray test FAILs, "offender 0: count 0"; tfbench spray 0% (HEAD 100%) |
| branchless-find | yes | pass | `find` codegen: 4 SETEQ (HEAD 0) |
| cas2-cmpxchg16b | yes (amd64 asm; arm64 vet/build ok) | pass | none; speed only |
| reciprocal-clock | yes | pass (adds TestNsToTicksMatchesDivision) | none; speed only |
| rdtsc-clock | yes (new pkg `internal/clockbench`) | pass (no tests, benchmarks only) | none; speed only |
| homing | yes | pass | alt-line share 37.3% → 30.2% (steady), 33.5% → 23.9% (re-touch) |
| thp-madvise | yes | pass | AnonHugePages 307200 kB with patch, 0 kB without (on this host) |
| reloc-prefetch | yes | pass | none; speed only |
| spill-counts | yes (ported from 68eee6c) | pass | audit: 5883 lines exact, 0 over, 0 under; tfbench row identical to HEAD |
| register-46 | yes | **FAIL (intended)**: TestHeavyHitterSpill "1000 hits counted as 876" | static FPR 7.00e-09, vel MAE 0.085 |
| register-44 | yes | **FAIL (intended)**: TestHeavyHitterSpill "1000 hits counted as 627" | static FPR 0.00e+00, vel MAE 0.088 |
| piecewise-linear | yes | pass | vel MAE 0.083 (HEAD 0.081) |
| eight-slot | yes | pass | FN 1.15x 0.000% (HEAD 0.051%); static FPR 2.90e-08 (HEAD 1.80e-08) |
| lockfree-dup-repair | yes (port; stripe lock removed) | **FAIL (intended)**: TestConcurrentFirstInsertNoDuplicates (duplicates are reduced, not removed) | nondeterministic: mean 196 dup slots vs 1112 with no lock (60 runs) |
| lockfree-dup-nolock-control | yes | **FAIL (intended)**: same test | control for the row above |
| lockfree-dup-repair-70546b2 | yes, **on 70546b2** | **FAIL (intended)**: same test | original code: mean 102 vs 1592 (60 runs) |
| contention-bench | yes | pass | none; speed only |
| dyadic-h32 (extra, for item 15) | yes | pass (one test fixture made geometry-independent) | vel MAE per window 0.204 0.065 0.057 0.045 **0.038**, mean 0.082 |

Nothing was unrecoverable. Two deviations from the original code are described
at lockfree-dup-repair and spill-counts.

## HEAD reference row (`go run ./cmd/tfbench -quick`)

`-quick` skips the speed columns, so they print as 0. The accuracy columns are
deterministic: single-goroutine churn with seeded PCG, unkeyed hashes, and a
probe count summed across workers. HEAD matches the baseline its
first run printed for the same columns.

```
vel MAE  1s: 0.227
vel MAE  5s: 0.058
vel MAE 15s: 0.051
vel MAE 30s: 0.044
vel MAE 60s: 0.024
| when (UTC) | rev | FN 1.0x | FN 1.1x | FN 1.15x | FP churn 1.15x | static FPR | spray | B/key | vel MAE | hit cold | batch | hit hot | insert | insert sat | velocity | parallel | str | str coarse | change | hit DRAM |
| 10-08 16:06 | fbe6968 | 0.000% | 0.000% | 0.051% | 0.00e+00 | 1.80e-08 | 100% | 18.8 | 0.081 | 0 | 0 | 0 | 0 | 0 | 0 | 0.0 | 0 | 0 | | 0 |
```

One `-quick` run took 13–21 s on this 4-vCPU host.

## Speed A/B recipe (for the speed claims, run later and one at a time)

This is how the comparisons were first run: build test binaries for
the base and the experiment, then interleave runs and compare the minimum and
the spread.

```sh
R=/path/to/temporal-filter
git -C $R worktree add /tmp/ab-base fbe6968
git -C $R worktree add /tmp/ab-exp  fbe6968 && git -C /tmp/ab-exp apply /path/to/out/<name>.patch
(cd /tmp/ab-base && go test -c -o /tmp/base.test .) && (cd /tmp/ab-exp && go test -c -o /tmp/exp.test .)
for r in 1 2 3 4 5 6; do for v in base exp; do
  /tmp/$v.test -test.run '^$' -test.bench '<REGEX>' -test.benchtime=<T> | grep ^Benchmark | sed "s/^/$v /"
done; done
```

For each patch, `REGEX` and `T` below are the values the original A/B used.
`go test -run '^$' -bench '<REGEX>' -benchtime <T> -count N .` in each tree,
compared with benchstat, works too.

---

## 1. oldest-first-eviction.patch (deterministic)

**Claim** (the related-work survey's §3.1, now [paper §3.3.1](../paper/03-design.md#331-velocity-aware-eviction)): "`TestSprayCannotEvictRepeatOffender` sprays 20× capacity of one-off keys. All 50 offender keys keep their exact count of 20. The same test **fails with the old oldest-first policy**. Insert latency is unchanged (~230 ns)."

**Change:** the eviction victim score in `claim` becomes `ts` (oldest timestamp only) instead of `mass<<48 | ts`. This is the edit as first made (a sed edit).

**Measure:**
```sh
go test -count=1 -run '^TestSprayCannotEvictRepeatOffender$' -v .
go run ./cmd/tfbench -quick        # spray column
```
**Result (deterministic):**
```
=== RUN   TestSprayCannotEvictRepeatOffender
    filter_test.go:322: offender 0: count 0 after spray, want 20
--- FAIL: TestSprayCannotEvictRepeatOffender (0.07s)
FAIL
```
tfbench -quick: `| 0.000% | 0.000% | 0.050% | 0.00e+00 | 1.80e-08 | 0% | 18.8 | 0.081 |`. Spray is **0%** versus 100% at HEAD. Everything else is unchanged, except FN 1.15x at 0.050% versus 0.051%.

**Side effect (not deterministic):** `TestTouchRacingRelocationKeepsCounts` also fails, because hot keys get evicted during its 98%-load fill. Over 30 standalone runs it lost counts in 30 of 30 (median 1786 lost, max 8736). HEAD lost counts in 2 of 30 (max 21). That was the test's own flaw at the time (claims X14), since fixed.

The "insert latency unchanged" part is a speed claim: REGEX `CheckAndTouchMissInsert$`, T `1s`.

## 2. branchless-find.patch (speed)

**Claim:** "Branchless 4-way fingerprint compare in find: hot hits ~10% faster, but cold lookups ~15% slower (the slot index becomes data-dependent, so the CPU can't run ahead on a predicted branch). Reverted."

**Change:** `find` builds a 4-bit match mask from four `>>47 == fpd` compares (SETEQ, no branches), then walks the set bits checking tags. It is ported to HEAD's displaced-bit compare. HEAD's `b2u` helper moves from bench_test.go to filter.go; it is the same function.

**Measure (speed):** REGEX `CheckAndTouchHit$|CheckAndTouchHitHot$|TouchAndCount$|VelocityCount$`, T `500ms`, 6–8 interleaved rounds. Hot means HitHot; cold means Hit and VelocityCount.

**Deterministic check (codegen):**
```sh
go build -gcflags=-S . 2>&1 | awk '/\(\*Filter\)\.find STEXT/{f=1;next} /STEXT/{f=0} f' | grep -c SETEQ
```
This prints 4 with the patch and 0 at HEAD.

## 3. cas2-cmpxchg16b.patch (speed)

**Claim:** "One CMPXCHG16B for both slot words instead of two 8-byte CASes: 19 vs 15 ns on this Xeon. Reverted."

**Change:** this adds `cas2` (LOCK CMPXCHG16B) and a CPUID CX16 probe in Go asm (cas2_amd64.s/.go; non-amd64 stub `hasCAS2 = false`). The hit path in `touch` then updates both words with one 16-byte CAS. Ported to HEAD: the new word0 keeps the displaced bit, and the tag check precedes the CAS. The patch also adds the original microbenchmark (cas2_bench_amd64_test.go, which keeps its original names `BenchmarkZZTwoCAS` and `BenchmarkZZCAS2`).

**Measure (speed):**
- The 19 vs 15 ns claim, within the patched tree, needs no base:
  `go test -run '^$' -bench 'ZZTwoCAS|ZZCAS2' -count 4 .`
- The hit path, base against patch: REGEX `CheckAndTouchHit$|CheckAndTouchHitHot$|CheckAndTouchParallel$|TouchAndCount$`, T `1s`, 3 rounds.

## 4. reciprocal-clock.patch (speed)

**Claim:** "Reciprocal division for the built-in clock and `Ticks`: no change in the string path. The clock read itself (~38 ns in this VM, lfence/rdtscp-ordered) stops later work from overlapping, so the division was hidden."

**Change:** the patch adds `resInv` and `nsToTicks` (multiply-high by a precomputed reciprocal, with a one-step fixup). The built-in clock and `Ticks` use them. It also adds the original exactness test `TestNsToTicksMatchesDivision`, which passes.

**Measure (speed):** REGEX `CheckAndTouchString$`, T `1s`, 4 interleaved rounds. The cost of the clock read itself is measured in rdtsc-clock below (`BenchmarkTimeSince`).

## 5. rdtsc-clock.patch (speed, benchmarks only)

**Claim:** "Raw RDTSC clock: 19 ns vs 37 ns and doesn't block overlap (~20 ns saving on the string path), but needs TSC calibration and trust in invariant TSC across cores and VM migrations. Not done; CoarseClock already removes the clock cost."

**Change:** this adds the new package `internal/clockbench`: an RDTSC asm function plus the original microbenchmarks (`TimeSince`, `Nanotime` via linkname, `MaphashString`, `RDTSC`, and `MissNanotime`/`MissRDTSC`/`MissNoClock`, which pair the clock read with a random load from a 256 MB table). The filter is not touched. The original lived in a separate, uncommitted module; it moved into the repo here. The 256 MB table is now allocated on first use (with `b.ResetTimer`) instead of at package init, so `go test ./...` doesn't pay for it.

**Measure (speed):**
```sh
go test -run '^$' -bench . -count 2 ./internal/clockbench
grep -o -w "constant_tsc\|nonstop_tsc\|tsc_known_freq\|rdtscp\|hypervisor" /proc/cpuinfo | sort | uniq -c
cat /sys/devices/system/clocksource/clocksource0/current_clocksource
```
The original numbers were RDTSC 19–20 ns against Nanotime about 37 ns, and MissRDTSC 42–44 ns against MissNanotime 64–66 ns, against MissNoClock 6.4 ns.

## 6. homing.patch (speed, plus a deterministic alt-line share)

**Claim:** "Sending displaced entries home: at insert (before using the alternate line) and on hits found in the alternate line. Under churn, keys in their second line drop from 37% to 30% (inserts only) or 33% → 24% (with re-touches), but no measurable hit gain on the L3-resident table, inserts +15 ns, and hits on full tables +18 ns from failed attempts. Reverted."

**Change:** the patch makes two moves.
- In `claim`, when the primary line is full, a displaced entry in it is sent back to its own primary line (one cuckoo step, budget 4) before the alternate line is used.
- In `touch`, a key found in its alternate line is moved home if its primary line has room (budget 1).

It also adds the original alt-share tests as `alt_fraction_test.go` (`TestZZAltFractionSteady` and `TestZZAltFractionRetouch`). Both apply to HEAD without porting changes. To test claim-time homing alone, as one of the original A/B runs did, delete the `touch()` hunk.

**Measure (deterministic):**
```sh
go test -count=1 -run 'ZZAltFraction' -v .                    # with the patch
git apply --include=alt_fraction_test.go homing.patch          # baseline: the test file only, on clean HEAD
go test -count=1 -run 'ZZAltFraction' -v .
```
**Result:**
```
patch:  steady: 200000 live, 30.2% in alt line, relocations 271784
        retouch: occupancy 0.80, 23.9% of live keys in alt line, relocations 358972, evictions 0
HEAD:   steady: 200000 live, 37.3% in alt line, relocations 233163
        retouch: occupancy 0.80, 33.5% of live keys in alt line, relocations 253334, evictions 0
```
These are identical to the numbers first recorded.

**Speed:** REGEX `HitChurned|InsertSteady|CheckAndTouchHit$`, T `1000000x`, 5 interleaved rounds.

## 7. thp-madvise.patch (speed, plus a host-dependent grant check)

**Claim:** "Transparent huge pages (madvise) for tables ≥ 8 MB: granted (AnonHugePages matched the table), but no clear change on the 600 MB table either (hit 206–229 vs 196–246 ns). Reverted."

**Change:** `alignedWords` aligns tables of 8 MB or more to 2 MiB and calls `madvise(MADV_HUGEPAGE)` on them (huge_linux.go; huge_other.go is a no-op). It also adds the original probe as `thp_probe_linux_test.go` (`TestZZTHP`). The probe is skipped under `-short` because it builds a 300 MB table.

**Measure:**
```sh
cat /sys/kernel/mm/transparent_hugepage/enabled          # was "always [madvise] never" here
go test -count=1 -run ZZTHP -v .                         # with patch; baseline: git apply --include=thp_probe_linux_test.go
```
**Result on this host:** the patch reports `Rss: 312772 kB`, `AnonHugePages: 307200 kB`, table 301 MB. The baseline reports `Rss: 312720 kB`, `AnonHugePages: 0 kB`.

**Speed** (needs about 1 GB of RAM, not `-short`): REGEX `HugeHit|HugeAbsent|HugeBatch`, T `2000000x`, 3 interleaved rounds.

## 8. reloc-prefetch.patch (speed)

**Claim:** "Issuing all eight relocation candidates' alternate-line loads before the cuckoo search: no measurable change in steady or saturated inserts (the 1M-key benchmark table is mostly L3-resident; misses are cheap)."

**Change:** in `claim`, before the iterative-deepening search, the patch loads word0 of each candidate's alternate line for all 8 candidates and sinks the results with `runtime.KeepAlive`. It applies to HEAD unchanged.

**Measure (speed):** REGEX `InsertSteady|InsertSaturated`, T `1000000x`, 5 interleaved rounds. The hugeKeys DRAM table is the setting the claim says was missing; there is no DRAM insert benchmark at HEAD.

## 9. spill-counts.patch (speed, plus a deterministic sanity row and a concurrent audit)

**Claim:** "Per-line spill counts (skip the alternate line when nothing homed at the primary line is displaced; exact under a concurrent audit). Absent lookups ~10% faster, but steady inserts +15% and near-full inserts +15% from the extra counter traffic, and alternate-line hits wait on one more load. Reverted; the displaced bit it needed was kept (item 13). Patch: `results/experiments/spill-counts.diff`." (that original diff against 68eee6c was dropped in the cleanup; git history keeps it)

**Change:** the original spill-counts diff, ported from 68eee6c to HEAD. It adds an 8-bit per-line count of displaced entries homed at that line (packed 4 per uint32). `locate` skips the alternate line when the count is 0. The counts are maintained in `claim` (free slot and eviction), `relocate` (copy, replace, withdraw, return home) and `sweepLine`, using the original rules: count before a displaced copy can exist, uncount only after it is gone, saturate at 255.

**Porting notes:** HEAD already has the displaced bit, so `locate` keeps HEAD's displaced-bit matching and adds the spill skip. HEAD's `install` writes both words (register first), so the original's separate word1 CAS inside `place` is folded into `install`. The concurrent audit test written with it (`spill_test.go`, `TestSpillCountsNeverUnderCount`) is included, with its two-line search switched to HEAD's `findAny`. The original diff still applies cleanly at 68eee6c (`git apply --check` ok).

**Deterministic and correctness checks:**
```sh
go test -count=3 -run 'TestSpillCountsNeverUnderCount|TestDisplacedBitTracksLine' -v .
go run ./cmd/tfbench -quick
```
- The audit passes on every run with `lines exact 5883, over-counted 0`. Relocation and eviction counts vary from run to run; the line counts did not.
- The tfbench -quick row is identical to HEAD: `| 0.000% | 0.000% | 0.051% | 0.00e+00 | 1.80e-08 | 100% | 18.8 | 0.081 |`.

**Speed:** REGEX `ContainsAbsent$|CheckAndTouchMissInsert$|CheckAndTouchHit$|VelocityCount$|InsertSaturated|InsertNearFull`, T `300ms`, 6 interleaved rounds. Then REGEX `InsertSteady`, T `1000000x`, 4 rounds, and REGEX `Latency`, T `500ms`, 4 rounds (alternate-line hits waiting on one more load).

## 10. register-46.patch and register-44.patch (deterministic)

**Claim** ([record/decisions.md](../record/decisions.md#decided)): "46-bit register + 14-bit tag: FPR 1.8e-8 → 7e-9, vel MAE 0.081 → 0.085, per-key count cap per horizon 1000+ → ~876." and "44-bit register + 16-bit tag: FPR → 0 seen (~1e-9 expected), vel MAE 0.088, cap ~630."

**Change:** this is the transform first applied to a scratch copy. `regBits` becomes 46 (or 44) and `tagBits = 64 - regBits - 4`. The tag is taken from hash bits `48-tagBits..47`, and `primary` uses the bits below the tag. The epoch moves to `regBits`. Bucket widths become {5,5,6,7,7,8,8} for 46 bits and {5,5,6,7,7,7,7} for 44 bits.

**Intentionally failing test:** `TestHeavyHitterSpill` fails in both, because the per-key cap drops below the test's 1000 events. That failure is the cap measurement.

**Measure:**
```sh
go run ./cmd/tfbench -quick
go test -count=1 -run '^TestHeavyHitterSpill$' -v .
```
**Result (full rows; speed columns are 0 under -quick):**
```
HEAD       | 10-08 16:06 | fbe6968  | 0.000% | 0.000% | 0.051% | 0.00e+00 | 1.80e-08 | 100% | 18.8 | 0.081 | 0 | 0 | 0 | 0 | 0 | 0 | 0.0 | 0 | 0 | | 0 |
register-46| 10-08 16:10 | fbe6968+ | 0.000% | 0.000% | 0.055% | 0.00e+00 | 7.00e-09 | 100% | 18.8 | 0.085 | 0 | 0 | 0 | 0 | 0 | 0 | 0.0 | 0 | 0 | | 0 |
register-44| 10-08 16:10 | fbe6968+ | 0.000% | 0.000% | 0.062% | 0.00e+00 | 0.00e+00 | 100% | 18.8 | 0.088 | 0 | 0 | 0 | 0 | 0 | 0 | 0.0 | 0 | 0 | | 0 |
vel MAE 1s/5s/15s/30s/60s: HEAD 0.227 0.058 0.051 0.044 0.024 | 46: 0.227 0.058 0.053 0.057 0.031 | 44: 0.227 0.058 0.053 0.057 0.045
```
These match the rows first recorded exactly.

**Count cap:**
- TestHeavyHitterSpill reports `1000 hits counted as 876` for 46 bits and `1000 hits counted as 627` for 44 bits. HEAD passes.
- Derivation (sum of bucket maxima, plus 5000 same-instant hits read back over 60 s, from a throwaway test that was not kept; `tfbench -exact` re-measures the limits, claims D7):
  - HEAD [5 5 6 7 8 8 9]: 1273, read back as 1247 (the read-back depends on the burst's phase: 770–1,273 over 64 phases, claims D7).
  - 46 bits [5 5 6 7 7 8 8]: 889, read back as 876.
  - 44 bits [5 5 6 7 7 7 7]: 633, read back as 627.

## 11. piecewise-linear.patch (deterministic)

**Claim:** "Piecewise-linear density in the cut velocity bucket: slightly worse than uniform. Reverted."

**Change:** in `estimate`, the one bucket the window edge cuts is integrated with a piecewise-linear density instead of a uniform one. The slope comes from the neighbouring buckets' densities and is clamped so the density stays non-negative and the bucket total is preserved. This is the original `partial()` function, verbatim.

**Porting note:** the original targeted the older `estimate`, which re-bucketed to now. At HEAD, `estimate` works from the register's own epoch, so the bucket spans are now computed at that epoch. To check the restructure, running it with the uniform rule reproduced HEAD's per-window MAE exactly before `partial` was swapped in.

**Measure:** `go run ./cmd/tfbench -quick`

**Result:** vel MAE **0.083** against HEAD 0.081. Per window (1s/5s/15s/30s/60s): 0.234 0.058 0.054 0.046 0.024, against HEAD 0.227 0.058 0.051 0.044 0.024. The other columns are identical to HEAD. When first measured, against the older estimator, it was 0.239 0.067 0.076 0.048 0.024 against uniform 0.227 0.066 0.070 0.047 0.024.

## 12. eight-slot.patch (deterministic FN and FPR; speed for the rest)

**Claim:** "8-slot (128-byte) buckets: 0 misses at 98% load and 3x cheaper near-full inserts, but ~10% slower everywhere else. Reverted. Re-tested on DRAM: near-full inserts 2945 → 464 ns and steady inserts slightly faster, but DRAM hits 208 → 227 ns, absent keys 127 → 200 ns …, saturated inserts 514 → 793 ns, and ~2x false positives. Still not worth it."

**Change:** this is the port used for the DRAM re-test. `slotsPerLine = 8` (a 128-byte bucket made of two cache lines, aligned to 128 B by the existing `alignedWords`), and `warm` loads both 64-byte lines of each bucket. The original commit 4103013 also set relocDepth 4 and relocBudget 1000. Those were relocation settings under test at the time, and that port did not carry them, so they are not included here.

**Measure:** `go run ./cmd/tfbench -quick`

**Result:**
```
eight-slot | 10-08 16:12 | fbe6968+ | 0.000% | 0.000% | 0.000% | 0.00e+00 | 2.90e-08 | 100% | 18.8 | 0.081 | ...
```
- FN at 1.15x is **0.000%** (HEAD 0.051%), so the "0 misses at 98% load" part holds.
- Static FPR is **2.90e-08** against 1.80e-08, about **1.6x**. The "~2x" in the claim was stated, not measured, in the DRAM re-test.

**Speed** (not `-short`; the Huge benchmarks build a 600 MB table): REGEX `Huge|CheckAndTouchHit$|CheckAndTouchHitHot$|InsertSteady|InsertSaturated|InsertNearFull|VelocityCount$|ContainsAbsent$`, T `1000000x`, 3 interleaved rounds.

## 13. lockfree-dup-repair (complete in the project thread; nondeterministic result)

**Claim:** "Lock-free duplicate repair (in-flight marker + lower index wins): cut duplicates 10x but can't be made symmetric. Replaced by the stripe lock."

The project thread holds the complete code: three edits on top of 70546b2, before the stripe lock existed. Replaying those edits on 70546b2 reproduces the diff printed then, byte for byte. Three files:

- **lockfree-dup-repair-70546b2.patch** is the original, applied to **70546b2**, not HEAD. It has the in-flight marker (`install` zeroes word1 before publishing word0, and `find`/`dup` match fp with word1 == 0), a claim-time scan for a racing insert of the same key, `claim` returning -1 on a lost slot, and a post-claim `dup` check where the higher index yields. It also adds the `dup_test.go` of that time.
  ```sh
  git checkout 70546b2 && git apply lockfree-dup-repair-70546b2.patch
  ```
- **lockfree-dup-repair.patch** is the port to HEAD. It removes the stripe lock from `touch` and adds the same-key scan in `claim` (which gains a `tg` parameter), the `dup` helper, and the higher-index-yields step.
  - **Deviation:** there is no in-flight marker. HEAD's `install` publishes the new key's register in word1 *before* word0. So the state "fp visible, word1 not yet written" that the marker covered cannot occur, and matching `word1 == 0` would be dead code.
  - Claim returning -1 on a lost slot is already in HEAD.
- **lockfree-dup-nolock-control.patch** is HEAD with the stripe lock removed and no repair. It is the control for the 10x comparison.

**Intentionally failing test:** `TestConcurrentFirstInsertNoDuplicates` fails with all three patches. They reduce duplicates but do not remove them.

**Measure (nondeterministic; depends on scheduling):** build each variant with `go test -c`, then run it 60 times:
```sh
for r in $(seq 60); do ./x.test -test.run TestConcurrentFirstInsertNoDuplicates -test.count=1 -test.v | grep -o 'slots used [0-9]*'; done
```
**Result on this host** (duplicate slots per run, out of 20000 keys and 8 writers):
```
lf-nolock (HEAD, no lock)      runs=60 mean=1112 median=1187 p90=2493 max=2591 runs_with_dups=39
lf-port   (HEAD port)          runs=60 mean=196  median=176  p90=434  max=552  runs_with_dups=50
lf-orig-base (70546b2)         runs=60 mean=1592 median=2471 p90=2736 max=2775 runs_with_dups=48
lf-orig   (70546b2 + original) runs=60 mean=102  median=106  p90=197  max=227  runs_with_dups=53
```
- The original cuts duplicates about 16x by mean (23x by median). The first measurement saw 1889–2648 against 149–230.
- The HEAD port cuts them about 6x.
- The stripe lock at HEAD gives 0.

## 14. contention-bench.patch (speed)

**Claim:** "Hot-key contention (a check, not a change): 4 goroutines on 1 key run at 10 ns/op aggregate, 16 keys at 16 ns, 16K keys at 22 ns. Same-tick touches skip the word0 CAS and full registers skip the word1 CAS, so a bot storm doesn't ping-pong the line. Touch elision isn't needed."

**Change:** this appends the original `benchContended` (RunParallel on 1, 16 or 16K keys with a shared clock that advances every 64 ops) to bench_test.go. The benchmarks are renamed from `BenchmarkZZ*` to `BenchmarkContended1`, `BenchmarkContended16` and `BenchmarkUncontended` (16K keys).

**Measure (speed):** `go test -run '^$' -bench 'Contended|Uncontended' -cpu 4 -count 2 .`

## 15. Pure dyadic register (H/32): does the register simulation reproduce it?

**Claim:** "Pure dyadic register (H/32, widths to 32 units): same mean MAE as the H/24 geometry but 60s error 0.040 vs 0.024."

**No.** `registers_experiment_test.go` (now `go/internal/registersim/`) is a standalone simulation. It has its own float model, 5 traffic shapes × 40 trials, and its own estimator. It compares linear, dyadic H/16, dyadic H/32 and Laplace registers, and it has **no H/24 geometry row**, so it cannot show H/32 against H/24. Its output for reference (`go test -count=1 -run '^TestRegisterExperiment$' -v ./internal/registersim`, full table in `verify/expected/register-experiment.txt`):
```
mean over all traffic x windows:
  linear 6x8 (H/5)                   0.154
  dyadic 6 buckets (H/16 near now)   0.122
  dyadic 7 buckets (H/32 near now)   0.108
  laplace 3x16                       0.268
  laplace 4x12                       0.232
```
The claim came from swapping the geometry constants in register.go and running `tfbench -quick`. **dyadic-h32.patch** does exactly that, with the values first used: `geomUnits = 32`, logStep {0,0,1,2,3,4,5}, off {0,1,2,4,8,16,32}, bits {5,5,6,6,7,8,11}. It also changes one test fixture: `TestUnitOfMatchesDivision` hard-coded the smallest legal horizon as 48 µs (2×24 units), which `New` rejects at 32 units. It now uses `2 * unitsPerHorizon * time.Microsecond`, which is 48 µs at HEAD, so the test is unchanged there.

**Result (deterministic, `go run ./cmd/tfbench -quick`):**
```
dyadic-h32 | 10-08 16:12 | fbe6968+ | 0.000% | 0.000% | 0.059% | 0.00e+00 | 1.80e-08 | 100% | 18.8 | 0.082 | ...
vel MAE 1s/5s/15s/30s/60s: H/32 0.204 0.065 0.057 0.045 0.038 (mean 0.082) | HEAD H/24 0.227 0.058 0.051 0.044 0.024 (mean 0.081)
```
Mean MAE is the same within 0.001, and the 60 s error is **0.038 vs 0.024**. The 0.040 first recorded was measured with the older estimator (before commit a477d31). HEAD's estimator gives 0.038, the same value measured after that change.

## Race check

`go test -race -short -count=1 .` in the patched worktrees passed for all nine patches it was run on: cas2-cmpxchg16b, homing, spill-counts, branchless-find, eight-slot, reciprocal-clock, thp-madvise, reloc-prefetch and piecewise-linear. It was not run on the patches that fail a test on purpose, nor on the benchmark-only or geometry patches. The race detector cannot see the asm CAS in cas2-cmpxchg16b.

## Note on HEAD itself

`TestTouchRacingRelocationKeepsCounts` is slightly flaky at HEAD on this shared host. It failed in 5 of 30 standalone runs in one batch and 2 of 30 in another, losing 2 to 21 counts, and once 1116. Changes item 16 says 0 of 20. Take this into account when a patch's verify log shows this test failing.

## Later experiments (patches against their own commits, not run by experiments.sh)

| Patch | Applies to | What it does | Where it is measured |
|---|---|---|---|
| pad-modes-and-sip13 | 150fac4 and later | sleep, adaptive and yield ConstantTime pads; SipHash-1-3 | [paper §6.6](../paper/06-security.md#66-evidence-timing), claims S30, S31 |
| ct-shadow-and-prefetch-toggle | 9314d89 and later | shadow work in ConstantTime (each path also runs the other's, read-only), `TestCTProfile` (pad sweep), `TF_NOPF=1` to skip the alternate-line prefetch | [paper §6.6](../paper/06-security.md#66-evidence-timing), claim S33 |
| no-alt-prefetch | 9314d89 and later | removes the alternate-line prefetch from `claim` (speed A/B) | claim S35 |
| spillmin4 | 9314d89 only | SpillMin default 4 instead of 1; it is commit ae0b5ad | claim S35 |
| sum-floors | 3b5a427 | ghost floors add the counts that leave instead of keeping the largest (declined) | [record/decisions.md](../record/decisions.md#decided), claim A12 |
| trace | 9be2f39 and later | debugging trace under build tag `tftrace`: installs, evictions, relocations, abandoned moves, sweeps, register resets, stash puts and takes, spills and ghost writes go to a ring of 2^23 records keyed by identity, and the soak's first low answer dumps that key's records (`traceDump`). Without the tag it compiles away (`traceOn = false`) | claims A16 (how the soak's unflagged lows were traced). Checked in a full export of 9be2f39 (with `spec/vectors`): applies, `go vet` with and without the tag, `go test -short` passes with and without it |
| ct-pad-dither-probe | 17f14d9 | `TF_DITHER=<ns>`: a random, key-independent end for ConstantTime pads (the committed dither of the next commit, made switchable); `TF_CTDUMP=<dir>`: TestCTPads writes each mode's raw seen and unseen timings; `TestSpinPeriod` times one spin iteration and a dither draw | claim S41 |
| level-prefetch-and-thp | the commit that adds it (per-candidate batching) | `TF_PF2=1`: once the search's first level fails, load all 32 second-level lines together (slower: S42); `TF_THP=1`: tables of 8 MiB or more 2 MiB-aligned and advised huge (granted, insert classes within 3%: S43); TestInsertTail logs the table's AnonHugePages | claims S42, S43 |
| two-phase-warm | 8cd2f4e | batch `warm` loads every key's primary line, then the alternate line of each key its primary doesn't hold, so displaced keys don't wait on a second miss (row 8) | claim S47: about 9% slower (not adopted) |
| row8-batch-c4c58bb | c4c58bb | the two-phase warm switchable (`TF_WARM2=1`); tables of 8 MiB or more 2 MiB-aligned and advised huge (`TF_THP=1`); PREFETCHT0 in amd64 assembly (`prefetch_amd64.s`) with `TF_PF=1` (prefetch primaries), `2` (both lines of every key), `3` (prefetch primaries, touch keys found there first, then prefetch the rest's alternate lines and touch them last); and `TestRow8` (TestThroughput's batched line, repeated `TF_REPS` times, with the displaced share and AnonHugePages). Applies, vets and passes the batch tests in every arm | claim S47 |
| background-stripe-placer-c4c58bb | c4c58bb | Background's first design: a first touch whose lines are full waits in the eviction stash, and the placer goroutine holds the key's claim stripe through its whole search; `TF_BG=1` forces it on, `TF_BG_DEPTH` sets the deepest search done inline (default 0, one move) | claim E17 |
| background-one-move-inline | the commit that adds Background | Background inserts search one step inline and wait only for longer paths | claim E18 |
| background-room-lock-per-set | the commit that adds Background | one wait-room lock per set (up to 4,096) instead of 64 striped locks | claim E19 |
| background-no-settle | the commit that adds Background | mutation: a key found in neither the table nor the wait room is taken as absent whatever moved meanwhile (the commit's move check off) | claim A19: `TestBackgroundConcurrentCounts` fails |
| background-keep-expired | the commit that adds Background | mutation: a touch that finds its key's wait-room entry expired leaves it there | claim A19: fuzz case 54 fails |
| batch-arms | ed4e271 | `TF_BATCH` picks CheckAndTouchBatch's arm on the committed batch (ordered, 32-key chunks): `loads` (the batch before ccf23af: load every primary line, touch in order), `prim` (prefetch the primaries), `both` (prefetch both lines of every key), `split` (keys found in their primary line touched first, each key's order kept), `inter` and `interhint` (S47's arm 3, without and with the slot handed over), `orderednohint`, `orderednoalt` (the committed arm without the slot handed over, or without the alternate-line prefetch); `TF_CHUNK` sets the chunk (at most 64). `cmd/batcharms` times one arm in a program that imports the library alone. Checked: applies to an export of ed4e271, vets, `go test -short` passes | claims S48, E20 |
| trace-concurrent | 0779e1e | debugging trace for the concurrent fuzzer and the soak, under build tag `tftrace` (without it, it compiles away): touches, misses, wait-room waits, takes and placements, evictions, stash puts and takes, relocations, sweeps, spills, recalls (with the set's wait bit), hot-entry allocations, adds, demotions, reclaims and resets go to a ring of 2^24 records (~940 MB) tagged by run; a failing case of `TestFuzzConcurrent`, or the soak's first low answer, dumps the records naming its key or its wait-room set, and the set's ways. Run with `go test -tags tftrace -run TestFuzzConcurrent` and `TF_CFUZZ_CASE`. Checked: applies to 0779e1e, vets with and without the tag, `go test -short` passes with and without it (first made on 1ea1686; the sweep's record moved with 2408705) | claims A24, A25, A26 (how cases 1068, 4509 and 1426 were explained), A22 |
| cas2-count | 326a1f9 and later | experiment E21: bump's count as one LOCK CMPXCHG16B over both slot words, from word0 and the register as read (`cas2_amd64.s`, with a CPUID probe for CX16; other architectures keep `strayed`), so a count can't land in a same-tag newcomer. `TestCountIntoHeldSameTagSlotLooksAgain` skips: its premise, a count landing in another key's register, is gone. Checked: applies to exports of 326a1f9 and of the tree with A32, vets; `go test -short` passed plain, `TF_BG=1` and `TF_CT=1` | claims E21, S51 |
| trace-concurrent-6b3cb39 | 6b3cb39 (A32) and later | trace-concurrent, ported to A32, with three more records: `recall-miss` (a recall that returns nothing, and why: the stash gate, no entry of the identity in its set, or its entry expired), `stash-over` (a put that overwrites a way holding another identity, as expired or as the lightest, spilled), `over-exp` (an insert that takes a slot over an occupant it read as expired). Touches, hits and hot adds, the most frequent records, are left out unless `TF_TRACE_ALL=1`: with them, case 9787 failed once in 2,300 traced runs (with A32's spill half), against once in about 200 untraced; without them, once in 1,100 (two hunts at once). Checked: applies to 6b3cb39, vets with and without the tag, `go test -short` passes with and without it | claims A32 (how the stash's in-place overwrite was found) |
| no-evict-move-exclusion | d0ac628 and later | the eviction/move exclusion dropped (`moveCount.evicting`, the eviction's back-off while a move of the victim's stripe is under way, the victim scan's skip of such slots, the relocation's two checks; `noexcl.py`, not committed): with copies hidden until the hand-off `Relocate.tla` holds without it. On a6f7ea6: `go test -short` hung in `TestEvictionDuringMoveKeepsHistory/source` (a hook test that holds a move open while it runs an eviction, which now waits for that move instead of backing off: the test's premise is the exclusion), `TF_BG=1` and `TF_CT=1` pass; the racy tests 0, 0, 1, 0 of 300 (TestAbandonedMoveKeepsCounts: its log was lost to `replay.sh stress`'s shared directory, since fixed); the concurrent fuzzer with tags shared 8 ways 10 min 0 of 1,605 cases; soaks with tags shared 8 ways 0 unflagged; test binaries MissInsert, InsertSaturated and Hit 0.97, the rest 1.00–1.01. Not adopted (the rule, written before: every check clean) | [paper §8.2](../paper/08-limitations.md#82-open-problems) |
| placer-factors | dfca83c and later (`patch -p1` or `git apply` in `go/`) | two switchable variants of the Background placer and `TestPlacerFactors` (`TF_EXP=1`), which times unseen-key inserts at 85% load under each, interleaved by table: `HackSpin`, the placer spinning through its idle naps instead of sleeping; `HackNoCount`, callers leaving the shared wait count (`deferred`) alone, the placer finding work and deciding to exit by the wait bits (`anyWaitBit`); both; and the placer run by hand between timed inserts. The room pointer also moves off the line of the room's first lock stripe. Checked: applies to dfca83c's `go/`, vets. Neither variant recovers the hand-run placer's share; spinning made the tail much worse. Not adopted | claims E27, S61 |
| hot-add-ceiling | d0ac628 and later | a hot entry's add in its own unit returns without its CAS (counts nothing): the most per-core cells could gain. Measured: 1.23x Zipf throughput at 12 goroutines, 1.47x at 6 | claims S53 |
| hot-cells | d0ac628 to 30cd90d (later trees renamed `release` to `putFree`) | experiment E23, not measured: per-core cells for a contended hot entry's bucket 0. An add whose CAS of bucket 0 fails twice takes the lock path, which gives the entry a block of 8 one-line cells from a pool of 32 (a lock-free bitmap); later adds pick a cell at random. Each cell's word is bucket 0's protocol (count, closed bit, generation); a writer's lock closes every cell before it reads or changes anything, `load` sums them, `store` folds them into bucket 0, unlock reopens them with the next generation; the block goes back when the entry is freed or its unit advances. `cells_test.go`: 12 goroutines on one hot key across three unit boundaries read the exact count, and about 3% low with the cells left open under the lock. `HotCells.tla` (in `verify/tla/experiments/`): the protocol holds in 12 configurations, up to 11.8 M states, and each guard undone breaks an invariant ([record/decisions.md](../record/decisions.md#scaling)) | claims S53 |
| stash-dup-probe | a9eb39e and later | a probe of the stash's same-identity rule (`stashprobe.go`): after every write of a stash or wait-room entry, the other entries of its set with its identity (within a horizon of each other, or not; the written one older; in the wait room), and every get that returns an entry while a newer one of its identity sits later in the set; `TestStressSoak` and `TestFuzzConcurrent` log the counts. `stashPutAs` and `stashWait` stop at the first free, expired or own way, so an expired way of the key's identity later in the set survives a put into an earlier one; a get finds the newer first. On 5ef42da plus the working tree of then: 94.1 M writes over soaks with tags shared 8 ways (plain, Background, ConstantTime, 60 s) and the concurrent fuzzer (10 min unamplified, 10 min with tags shared 8 ways): 18,493 left a second entry of one identity in a set, every one more than a horizon older than the other; none in the wait room; no get returned an older entry | [paper §8.2](../paper/08-limitations.md#82-open-problems) (a stash model) |
| ct-dither-calibrated | a9eb39e and later (`patch -p1` in `go/`; `git apply` on the reorganized tree, whose comments it was rebased onto) | an arrangement of the working tree (b2): the first ConstantTime `New` times the pad's spin (the fastest of 8 runs of 32 iterations) and widens the dither from 128 ns to the power of two at or above three iterations where that is wider (`spin.go`; a slow clock: ~566 ns a read under qemu-user, 0.5–1.5 µs on HPET or acpi_pm); the draw `rand.Uint64() & ditherMask`. Natively 128 ns; under qemu 1.34–1.57 µs, and `TestCTPadEndIsDithered`, which fails there without it, passes. Not adopted (by its rule): placement-randomized, b2/head read 0.993–1.018 on the plain benchmarks with every interval including 1.00, but upper bounds up to 1.052, over the 1.03 written down | claims S41, S54; [record/decisions.md](../record/decisions.md#constanttime) |
| hot-path-adjacent | ade33ce to 30cd90d (later trees changed `slotWords` and `locate`; `git apply` in an exported `go/`, as `verify/lrab.sh` does) | experiment E26: `slotWords`, `locate`, `locateBoth`, `find` and `farAhead` moved to right after `touch` in `filter.go`, so the hit path's code there is contiguous (profile-guided code positioning by source order), to cut op-cache conflicts (claims S58). No logic changes: `./test.sh sanity` and `regression` pass with it. Reading M9 (16 layouts, cycles/op): placement's sd rose on HitCached, HitHot, TouchAndCount and VelocityCount, HitHot 1.049 slower, TouchAndCount and VelocityCount 0.949 and 0.962. Not adopted |
| batch-size-gate, batch-small-bench | 63b118d and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | experiment E29: the three batch calls skip `warm` on tables whose words take 2 MiB or less (ConstantTime keeps it), and `BenchmarkCheckAndTouchBatchSmall` (a 1 MiB table); batch-small-bench is the benchmark alone, the base arm | claims E29 |
| overflow-line-hint | 63b118d | experiment E30: a 2-bit slice stamp per primary line of the main table in the overflow table (`lines/256` bytes), set by every add with the entries' epoch rule and cleared by `advance`'s sweep; a read skips the overflow table while its line's stamp is dead (ConstantTime always reads). Moves answers (fingerprint matches with other keys' entries) | claims E30 |
| bfs-search, bfs-search-wide | 63b118d and later | experiment E31: `claimAt`'s iterative-deepening search replaced by a read-only breadth-first search over the same pressure-scaled budget, each line scanned once, its path then run back to front by `relocate` restricted to that path (the copy, hand-off and move counts unchanged); bfs-search-wide doubles the budget (1,000) and allows depth 4 | claims E31 |
| saturation-shortcut | 63b118d and later | experiment E32: with the search-pressure EWMA at 15/16 or more, `claimAt` skips `warmAlts` and the search and goes straight to the eviction choice, but for 1 in 16 inserts (by 4 fingerprint bits), which still search; skipped inserts leave the pressure alone | claims E32 |
| doorkeeper, doorkeeper-degraded, doorkeeper-no-overwrite | 63b118d | experiment E33: 32-bit doorkeeper entries (24-bit fingerprint, 8-bit Horizon/2 slice), one 64-byte bucket per 32 slots, allocated on first use and engaged while the search pressure reads saturated; a first touch with no stash history and no entry is kept out of the table (Seen false, Count 1), its second goes in counting the first. doorkeeper-degraded adds the kept-out path's Degraded; doorkeeper-no-overwrite never overwrites (a full bucket sends the key down the normal path) and looks the entry up whenever the doorkeeper exists | claims E33 |
| median-binomial, median-mixture | 63b118d and later | experiment E34: `estimate`'s cut bucket contributes the median of Binomial(n, p), or of an even mixture of Binomial(n, p) and all-or-none, instead of n·p (both n·p above 1,000 events) | claims E34 |
| split-now-register | 63b118d and later | experiment E35, registersim only: the shipped register's geometry as a model (`aligned 7`), and a variant with bucket 0 split into two half-unit 4-bit buckets paid for by 7-bit floating-point counters in buckets 5 and 6 (`aligned 8`); `TestAlignedSteady` (evenly spaced events at 100–700 per horizon, the 60 s count's worst error) | claims E35 |
| incremental-sweep, sweep-latency-test (and -v1 of each) | 63b118d and later (also 2ca617b, unchanged; on main as b5208fb, reverted by 2cdbde9, S79) | experiment E36: `advance`'s clearing becomes a helper; during a slice every `add` sweeps the next 4 buckets of a shared cursor, and a one-slice move of the epoch sweeps what the cursor hasn't reached (a longer move still sweeps everything); `TestLabSweepLatency` (`TF_LAB=1`) times every `TouchAt` of a flooded 1M-key filter. The -v1 pair is the first reading's (all calls timed) | claims E36 |
| time-to-count | 63b118d and later | experiment E37: `TimeToCountAt(h, n, now)`, a cumulative scan of the register at its own epoch (the newest bucket's first event at the last touch, the others spread uniformly; in older buckets the expected order statistics), and `TestLabTimeToCount` (`TF_LAB=1`) on tfbench's velocity workload | claims E37 |
| snapshot | 63b118d (filter.go has changed since: port it); adopted with a versioned, checked format as d03c19d (D27) | experiment E38: `WriteTo` and `ReadFrom` of a quiescent filter into one made by `New` with the same `Config` (a magic word, the shape, the clock anchor, the table, the decay cursor and counters, the stash, the hot table, the overflow table); the built-in clock gains an atomic offset; `TestLabSnapshot` (`TF_LAB=1`) | claims E38 |
| dispbitmap-all-lookups, dispbitmap-all-lookups-v1, contains-absent-big-bench | 63b118d | experiment E41: the displacement bitmap (one bit per line, set by `install`, cleared by the sweep under per-stripe clear counts) consulted by every lookup, inserts included; -v1 reads the clear counts before the bit. contains-absent-big-bench adds `BenchmarkLabContainsAbsentBig` (a Capacity-4M table, ~75 MiB) | claims E41 |
| overflow-prefetch, overflow-prefetch-v1 | 63b118d | experiment E42: when the overflow read is certain (the overflow table live and a count wanted, or ConstantTime), the key's overflow buckets are prefetched right after hashing, and the count batches' `warm` prefetches them beside the primary lines; -v1 prefetched on the hit path too | claims E42 |
| overflow-swar-all-paths, overflow-swar-count-flag, overflow-live-lab-bench | 63b118d | experiment E43: `ghost.estimate` matches each word's three fingerprints at once (`ghMatch`) on every path; -count-flag gives one `estimate` a flag that only counts set. overflow-live-lab-bench: the overflow benchmarks with keys hashed by `mix64`, for instruction counts | claims E43 |
| siphash-scalar, siphash-scalar-v1 | 63b118d and later | experiment E44: `internal/siphash` with the finalization written into each hash, the 8-byte path specialized and the tail read in one overlapping 8-byte load; -v1 indexes the message with an unsafe 8-byte load instead of the slice loop | claims E44 |
| overflow-swar-count | 63b118d and later (also cedeefd) | experiment E45: `ghost.estimateSWAR`, the three-to-a-word fingerprint match (`ghMatch`, `addMatches`), called by `addSketch` for counts only (`count`: CountAt, VelocityCountAt, Count, VelocityCount, the count batch); touches and ContainsAt keep `estimate`; `ghost_swar_test.go` holds the two scans equal | claims E45 |
| dispbitmap-reads | 63b118d and later (also cedeefd); on main as 24ea752, reverted by cbfb6e1 | experiment E46: B1b's bitmap and its upkeep (install sets a line's bit, the sweep clears it under per-stripe clear counts, `Bytes()` counts it, `DispBitmap.tla`, `disp_bitmap_test.go`), consulted by reads only (`locateRead` in `read`); inserts keep `locateAt` | claims A43, S73, E46 |
| wide-registers | 2ca617b | experiment E48: `TestWideRegisters`, a model of register.go's aligned geometries on tfbench's velocity workload (registers of 49–62 bits, identity the rest of 90; counters uncapped, `WIDE_CAPPED=1` capped as lab E9's); test code only | claims E48 |
| local-alt | 2ca617b | experiment E49: `TF_ALT` (64, 32768 or vacuum) makes `alt` an involution inside chunks of L lines (the last full chunk takes the remainder; vacuum: four fingerprint groups with Vacuum filters' ranges); `TestLocalAltPages` counts the distinct 4 KiB pages of each cuckoo search, `TestAltChunkInvolution` checks the function. Unset, the filter is unchanged | claims E49 |
| active-keys | 2ca617b | experiment E50: `ActiveKeysAt(window, now, sampleLines)`: keys whose last touch is within the window, a full scan of the table, stash and wait room or a strided line sample, scaled; `TestActiveKeys`, `BenchmarkActiveKeys` | claims E50 |
| work-counters, work-counters-sweep | 2ca617b; -sweep on 2ca617b + incremental-sweep | experiment E51: `workAdd(kind, n)` at every line, stash set, overflow bucket, hot entry, swept word and decay line a call touches, compiled away without the build tag `tfwork`; `TestWork` reports work per call (p50 to max) on tfbench's churn, a heavy16x trace (`TF_TRACE`), E36's sweep workload and unseen inserts with and without Background. -sweep counts incremental-sweep's swept words | claims E51 |
| backyard | 2ca617b + work-counters (build tag `tfwork`) | experiment E52: `TestBackyard`, a model of Iceberg-style placement on tfbench's churn stream (two lines with no moves, then a backyard of 8-slot buckets with two choices, a per-line overflow bit), against the filter's own counters on the same stream | claims E52 |
| spilled-bit | 2ca617b | experiment E53: word0's bit 45 (lastTouch 45 bits) set at install when `recall` or the overflow table finds history for the key, always under ConstantTime; touch, count and ContainsAt skip the overflow read for a key found with it clear. `verify/tla/experiments/SpilledBit.tla` models it | claims E53 |
| touchn | 2ca617b | experiment E54: `TouchNAt(h, n, window, now)`, n events at one tick through every counting path (register, bump, promotion, realign, hot entries, the first touch), and `TestWeightedRate` against exact counts | claims E54 |
| fine-entries | 2ca617b | experiment E55: `TestFineEntries`, a model of a side table of exact recent ticks for keys whose short windows matter, sized from 0.2 to 1.2 B per key, and an entry for every key | claims E55 |
| merge-all, merge-all-recall | 2ca617b; -recall on merge-all | experiment E56: `Merge` of hot entries (views summed, re-allocated), g's stash entries (merged as slots) and g's overflow table (entries copied bucket for bucket, floors maxed, epoch advanced); `TestMergeAll` at Capacity 512. -recall adds D26's recall to its install | claims E56 |
| colocation, colocation-small-stash | 2ca617b; -small-stash on colocation | experiment E57: `TestColocation`, an attacker's keys sharing one or both of a victim's lines (found by a perfect oracle, or built), against a control of the same volume; `N17_STASH=64` runs it with a 64-entry stash | claims E57 |
| decayed-rate | 2ca617b | experiment E58: `DecayedRateAt(h, tau, now)`, an exponentially decayed event rate from the register's buckets, and `TestDecayedRate` against the exact decayed rate | claims E58 |
| fitted-cut | 2ca617b | experiment E59: `TestFittedCut`, the cut bucket's fraction fitted per context cell on training data (`N20_ADDITIVE=1`: a correction added to the uniform fraction), scored on held-out data; `N20_MAWI` names the MAWI reader's records | claims E59 |
| spilled-bit-model | 8dd007a and later (`git apply --directory=go`) | the runner for experiment E53's model: `verify/tla.sh SpilledBit` (two sizes as designed, then each of four guards undone), the runner finding a model in `verify/tla/experiments/` when `verify/tla/` has none | claims E53. At 8dd007a with `TLC_WORKERS=1`: 7,694 and 6,206 states holding, as first read; each guard undone violates TouchNotLow (530–5,034 states) |
| lab-notebook-experiments-2026-11 | 8dd007a and later (`git apply` from the root) | the notebook of lab/experiments-2026-11, `LAB-RESULTS.md`: host, gates, noise bar, and for E1–E16 the design, the rule as committed before the reading, the readings and the verdict | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-speed-2026-11 | 8dd007a and later (`git apply` from the root) | the notebook of lab/speed-2026-11, `SPEED-RESULTS.md`: B1, B1c and S1–S7 the same way, and the passing ones written up in full | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-next-2026-11 | 8dd007a and later (`git apply` from the root) | the notebook of lab/next-2026-11, `NEXT-RESULTS.md` (N1–N21, the gap audit's arms, M1), with its tools and raw readings under `lab/`: `duet.sh` (E47), `cg.sh` and `cgm.sh` (cachegrind), `fd.sh` (strict false denies), `flood.sh`, `gates.sh`, `pads.sh`, `n2.sh`, `a6-repro.sh`, `common.sh`, `ledger.py`; the MAWI reader `lab/mawi` (its own module: E59's `N20_MAWI` records, §7.2's light sources); `lab/readings/`, each arm's raw output. Also three arm patches with no copy above: `next-n14b-resize-evict` and `next-n16c-size-all` (their cases are now `TestResize`'s and `TestSnapshotSize`'s) and `next-n2-b1c-bytes-nobitmap` (prepared, never run) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| scent-marks | f430207 (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio-2026-11's arms B1, B1b and B1c: a byte per line, "these four slots are live until unit U" (`marks.go`), written by an insert's scan of its own lines and a search's leaf scan, lowered by `install`, cleared by `abandon` and the sweep, read by cuckoo searches only, which skip loading a marked leaf and prefetch the unmarked first-level lines alone; `TF_MARKS=0` leaves the marks out (the base arm in the same binary), `2` also marks a full primary line when the insert lands in its alternate (B1b), `3` adds marked leaves that spend no search budget (B1c, which changes placements); `TestLabMarksWork` (`TF_LAB=1`) counts the distinct alternate lines a search touches on tfbench's churn stream, `BenchmarkLabInsertSteadyBig` is InsertSteady at Capacity 4M. Checked: applies to an export of f430207, vets; `tfbench -exact` differs from the expected file in the memory line alone (19.1 B per key), and `TestMemoryOnFirstUse` fails on the same bytes | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| fovea-model | f430207 and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio-2026-11's arm B3, test code only: `TestLabFovea` (`TF_LAB=1`), a model of one hot key offered Poisson traffic behind three strict limiters (admit while `Upper` is under the limit): an exact sliding log, the hot entry's buckets as they are, and the same with the newest 4 units kept as 32 sub-unit buckets (unit/8) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-bio-2026-11 | f430207 and later (`git apply` from the root) | the notebook of lab/bio-2026-11, `BIO-RESULTS.md`: for B1, B1b, B1c and B3 the analogy each mechanism was taken from, the mechanism, the rule and the readings, with the raw readings under `lab/` (`b1-work.txt`, `b1-bench.txt`, `b3-fovea.txt`) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| spike-model | 2959e45 and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio2-2026-11's arm B4, test code only: `TestLabSpike` (`TF_LAB=1`), a model of a register in timing mode (beside word0's last touch, the times of up to 5 older events as 8-bit offsets in steps of unit/10, converted to the counting register at a seventh event inside the horizon, back to timing mode when the slot expires) behind three strict limiters on the same Poisson traffic (an exact sliding log, the filter's `TouchIfUnderAt`, the model; 400 keys, 20 horizons), and on tfbench's velocity workload against the filter's `VelocityCountAt`, by window and by shape. Checked: applies to an export of 2959e45, vets, `go test -short` passes; the readings are the notebook's | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| larval-slots-model | 2959e45 and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio2-2026-11's arms B5 and B5b, test code only: `TestLabLarva` (`TF_LAB=1`), a placement model on tfbench's churn stream with the filter's own lines, primary and alternate lines, its search as written there (iterative deepening to depth 3, the pressure-scaled budget, eviction of the lightest) and two arms: every key a two-word adult (the filter's layout, read against the filter's own evictions and relocations on the same stream), and a key seen once a one-word larva that takes a whole pair at its second touch; `TF_LARVA_SPREAD=1` puts a new larva in an empty pair first (B5b), `TF_LARVA_MAXLOAD=1` stops after load 1.15. Checked: applies to an export of 2959e45, vets; at load 1.15 the adult arm reads 3,985 evictions and 927,332 relocations against the filter's 4,577 and 932,499 | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-bio2-2026-11 | 2959e45 and later (`git apply` from the root) | the notebook of lab/bio2-2026-11, `BIO2-RESULTS.md`: a table of the structure's parts against their counterparts in nature, for B4, B5 and B5b the analogy, the mechanism, the rule and the readings, the postulates B6 and B7, with the raw readings under `lab/` (`b4-spike.txt`, `b5-larva.txt`, `b5b-larva-spread.txt`, `b5-moves-split.txt`) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| despotic-placement | a3cf1ba and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio3-2026-11's arms B8 and B8b: `TF_DESPOT` bits (1 the cuckoo search's first step tried in the order of what a move does for reads: displaced entries first, the heaviest, then home entries, the lightest; 2 homing: a touch that leaves a displaced key with 2, 4, 8, ... events moves it to a free slot of its primary line; 4 the challenge: or to the slot of that line's lightest entry when it has at most half the events and room in its own other line), counters of searches, entries scanned, tries, homings and challenges, and `TestLabDespot` (`TF_LAB=1`), which replays tfbench's churn stream and an 80/20 variant (a fifth of the keys popular at birth, 80% of repeats among them) against the filter at loads 1.00 and 1.15 and reads the share of hits found in the alternate line, with a digest of every answer. Checked: applies to an export of a3cf1ba, vets; `go test -short` passes with `TF_DESPOT` unset, 2 and 6, and with 7 fails the conformance vectors' end counters (the order changes placements) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| chick-model | a3cf1ba and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio3-2026-11's arms B9 and B9b, test code only: `TestLabChick` (`TF_LAB=1`), a placement model with the filter's lines and search as in `TestLabLarva`, in which a key with 32 events in one unit gets wide counters either from a hot table of slots/128 entries (first come first served) or, the chick arm, as an extension in a second slot of its own line (a pair is pinned; the lightest plain line-mate is moved by a search step or evicted), on tfbench's churn stream at loads 1.00 and 1.15 with no heavy keys (S0), 1,000 heavy keys at 20-200 events/s (S1), and S1 after twice the hot table's entries in squatters at 14 events/s (S2); `TF_CHICK_BYTES=1` gives the chick arm 33/32 of the lines (B9b). Checked: applies to an export of a3cf1ba, vets | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-bio3-2026-11 | a3cf1ba and later (`git apply` from the root) | the notebook of lab/bio3-2026-11, `BIO3-RESULTS.md`: a table of parts not yet matched to their counterparts in nature, for B8, B8b, B9 and B9b the analogy, the mechanism, the rule and the readings, the postulates B10 and B11, with the raw readings under `lab/` (`b8-despot.txt`, `b8b-earned.txt`, `b9-chick.txt`, `b9b-chick-bytes.txt`) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| feeding-buzz | 145dd52 and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio4-2026-11's arms B12 and B12b, on the filter: `TF_BUZZ=1` (B12) or `2` (B12b) gives `TouchIfUnderAt` a side table of 64 B buzz entries, one per 128 slots, allocated on the first uncertain refusal (a refusal while the events certainly inside the window, the buckets wholly inside it and the last touch, are under the limit): the key's slot words and the ticks of the up to 16 events it then admits, in steps of Horizon/32768. While the slot is bit for bit what the entry's last admission left (the displaced bit aside) and the window starts after the tick the log may miss events before, the log decides; an admission must leave the slot as one event at now makes it from the words read, or the entry is dropped. B12 trusts a register with no bucket at 31, keeps 16 steps and gives a key two ways; B12b trusts any register that is not full, drops events a horizon old and gives a key eight ways (`buzz.go`, `lab_buzz.go`). `TestLabBuzz` (`TF_LAB=1`; `TF_BUZZ_SCENARIO` picks A–E or M) offers Poisson requests to an exact sliding log, the filter and the filter with the buzz, and fails on any admission with the limit already in the window; `TestLabBuzzConcurrent` from 8 goroutines on a shared clock. Checked: applies to an export of 145dd52 alone and with middle-ear, vets; `go test -short` passes unset and with `TF_BUZZ=2` | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| middle-ear | 145dd52 and later (`git apply --directory=go` from the root, or `git apply` in `go/`) | lab/bio4-2026-11's arms B13a and B13b, on the filter: `TF_EAR=1` sends every touch that starts a new unit through realign (both slot words by one CMPXCHG16B, or the hold without one), and a hot key's touch into a new unit and a demotion compare both words by one CMPXCHG16B (no demotion without it), so a register is always aligned to its last touch's unit; `TF_EAR=2` also gives the 4 epoch bits to the onset of the newest bucket's first event, in sixteenths of its unit (a hot entry keeps it in the top 4 bits of its bucket-0 word, which a snapshot carries), and `estimate` spreads that bucket's events from its onset to the last touch; `TF_EARPROBE=1` counts register decodes whose stored epoch is not the unit they are read against (`lab_ear.go`). `TestLabEar` (`TF_LAB=1`): that lag on tfbench's churn stream at load 1.15 and its velocity workload, the velocity error by window and shape per mode, digests of every answer's `Seen`, `Upper` and `Saturated` and of the strict limiter's decisions, and an indicative timing (3 interleaved rounds). Checked: applies to an export of 145dd52 alone and with feeding-buzz, vets; `go test -short` passes unset and with `TF_EAR=1`, and `tfbench -exact` with `TF_EAR=1` is identical to the expected file | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-bio4-2026-11 | 145dd52 and later (`git apply` from the root) | the notebook of lab/bio4-2026-11, `BIO4-RESULTS.md`: a table of the structure read as a sense organ, for B12, B12b, B13a and B13b the analogy, the mechanism, the rule and the readings, the postulates B14, B15 and B16, with the raw readings and the run scripts under `lab/` (`b12-buzz.txt`, `b12b-buzz.txt`, `labear.txt`, `ear1-*.txt`, `ear2-*.txt`, `buzz2-*.txt`, `run-b13-first.sh`, `run-rest.sh`) | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| sw-information | 8b3ba44 and later (`git apply` from the root) | lab/sw-2026-11's arms W1-W3, models (test code only): `TestShortWindowInformation` (W1) replays tfbench's velocity workload on seed (9, 9) and a held-out (3, 7) and scores models built from each key's exact event times with one estimator that reads a model as disjoint intervals with counts: the register with and without its onset (equal to the filter, checked), logs of the last m events quantized at r and age-limited or delta-coded, sub-unit counts of the newest units, and exponential traces read by a linear minimum mean-square-error estimate of the cut bucket's split; `TestShortWindowEncodings` (W2) encodings at 11-16 bits (fixed delta logs, shift registers of Rice- or gamma-coded gaps whose cut code bounds the next gap, two traces in b-bit floating point rounded by a hash of the tick); `TestShortWindowRobust` (W3) the unary log on tfbench's workload with every rate halved or doubled, Poisson keys at log-uniform rates, periodic keys and sustained traffic with bursts (`TF_SW_WORKLOADS`). All `TF_EXP=1`; `TF_SW_FILTER` keeps the models whose names hold it | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| drip-log-w4, drip-log-w4b | 8b3ba44 and later | lab/sw-2026-11's arms W4 and W4b as built (each with sw-information): the drip log behind the build tag `tfdrip`, 12 bits, 0 saying nothing; W4b makes a count at a later unit than its event say nothing and carries the log through a resize. Both failed their rules | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| drip-log | 8b3ba44 and later | lab/sw-2026-11's arm W4c (with sw-information): with the build tag `tfdrip`, word0 = fp(16), displaced, saturated, valid(1), drip log(11), last touch(34) (`MaxTick` 2^34-1); every event shifts its gap to the touch before into the log as a unary code in quanta of unit/16 (`next0`, in the CAS that moves the last touch; one push per touch, a retry pushing again only into a history from before it); a gap of 11 quanta or more sets the field to all ones and valid; a count at a later unit than its event, a summed history in `Merge` and a word written without the log clear the valid bit; `Count` reads a valid log with the register and onset when the window cuts a bucket (`dripCount`: logged events out of their buckets, counted by quantum, each bucket's other events spread below the bound the field's cut code gives). Without the tag nothing changes (`drip_off.go`). Checked: applies to 8b3ba44, vets with and without the tag | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| wrapped-last-touch-w5a, wrapped-last-touch | after drip-log | lab/sw-2026-11's arms W5a and W5b/W5c: -w5a reads every stored tick through `lastOf(w0, ref)` and writes it through `tsOf` (no behaviour change); the second (which contains -w5a) makes the `tfdrip` build's stored last touch wrap at 34 bits, read against the caller's tick, with `MaxTick` 2^46-1 for callers and Horizon at most 2^31 ticks: the decay cursor never skips ahead and sweeps the stash's and wait room's sets with its lines, a step 2^30 ticks behind its bound sweeps 64 lines, and a call 2^31 behind catches the whole table up first (`wrap.go`); `TestWrapAlias` (a key unseen a whole wrap later, idle, with other keys' calls, from the stash), `TF_TICK_OFFSET` for `TestAnswerDigest`, and `TestWrapTranslateDiverge` (`TF_EXP=1`: one digest cell at two offsets in lockstep). Checked: applies after drip-log, vets, `TestWrapAlias` passes | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-sw-2026-11 | 8b3ba44 and later (`git apply` from the root) | the notebook of lab/sw-2026-11, `SW-RESULTS.md`: each arm's rule, reading and verdict, W1 to W16; the raw readings and scripts are on the lab's branches under `lab/` | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |
| lab-notebook-tp-2026-12 | e6646c1 and later (`git apply` from the root) | the notebook of lab/tp-2026-12, `TP-RESULTS.md`: the rules, gates and speed readings of S0 to S6, the Rust port's R1 and R2, the bar's reading in Rust (R3), the early fetch and shorter hash, the merge of `main` into the lab, the bar's reading on the merged build, and the cheaper search in Rust, Go and C++; the raw readings are on `lab/throughput` under `lab/tp/readings/` and `lab/tp/search-cost/` | [below](#the-lab-branches-every-arm-and-where-it-is-recorded) |

## The lab branches: every arm and where it is recorded

Four branches carried experiments after 63b118d, each arm's rule committed before its reading:

- **lab/experiments-2026-11**: E1–E16, 43 commits (93b768c–9263915) from 63b118d.
- **lab/speed-2026-11**: B1, B1c and S1–S7, 30 commits (82fbbe5–c7d55f1) from 63b118d.
- **lab/next-2026-11**: N1–N21, the gap audit's arms and M1, 59 commits (f45141c–c02a974) from 2ca617b.
- **fix/merge-own-stash**: M1's fix as a pull request (c8b6d56, 0c02e0f) from 2ca617b; it went in as 1cb3c35.

The three labs ran on a 4-vCPU KVM guest of the Xeon host's description without performance counters (ns/op and cachegrind's instruction counts; [hosts](../README.md#hosts)); what was adopted was read again on the Ryzen host before it merged. The branches were deleted once every arm below was recorded, so their commits are no longer fetched: each notebook is in a `lab-notebook-*` patch (above), each arm's code in the patch named here, or in the tree where it was adopted. Arm names (E1, S2d, N14b) are the notebooks' own; claim ids (E28–E59, D, A, S) are this repository's.

**Where the later branches are.** The branches named from `lab/h2h-2026-11` on are no longer on GitHub under their own names; two branches there hold all their commits, so a commit named below can still be fetched (`git fetch origin`, then `git switch -c <name> <commit>`):

- `lab/parked-experiments`: `lab/h2h-*`, `lab/h4-2026-11`, `lab/bio*-2026-11`, `lab/sw-w5`, `lab/sw-w5b`, `agy/flood` and `agy-arm/*`. Its [PARKED.md](https://github.com/scooter-sensei/Clepsydra/blob/lab/parked-experiments/PARKED.md) gives each one's last commit. It joins their histories without their code, so it is not to be merged into `main`.
- `lab/throughput`: `lab/sw-2026-11` (last commit e6646c1), `lab/sw-w16-reading` (796cb76), `lab/tp-2026-12` (6da44ad), `lab/tp-r1ref` (b2b003c), `lab/tp-rust` (7c23e4b), and the stages `lab/tp-s0` (c9f221c), `lab/tp-s1` (9704568), `lab/tp-s2` (417b37a), `lab/tp-s3` (51ca6d8), `lab/tp-s4` (e7fcace), `lab/tp-s5` (c9d7394) and `lab/tp-s6` (c4baa6a).

**lab/experiments-2026-11**

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| E1 ConstantTime's dither on a `tsc` clock | not adopted: that clock needs no fix | E28 | — (ct-dither-calibrated is the fix) |
| E2 Go 1.27.3 | adopted (cedeefd) | D23 | `go.mod` |
| E3 a size gate for the batch's lookup pass | not adopted | E29; §8.2 | batch-size-gate, batch-small-bench |
| E4 a per-line overflow hint | not adopted | E30 | overflow-line-hint |
| E5a, E5b breadth-first cuckoo search | not adopted | E31 | bfs-search, bfs-search-wide |
| E6, E6b a saturation shortcut | not adopted | E32 | saturation-shortcut |
| E7, E7b, E7c a first-touch doorkeeper | not adopted | E33 | doorkeeper, doorkeeper-degraded, doorkeeper-no-overwrite |
| E8 median estimators for the cut bucket | not adopted | E34 | median-binomial, median-mixture |
| E9 finer buckets near now, approximate old ones | not adopted | E35 | split-now-register |
| E10 accuracy on real traffic (MAWI) | report | §7.2; the MAWI row of [claims' not-reproducible table](claims.md#not-reproducible) | — |
| E11, E11b an incremental overflow-table sweep | not adopted; read again on the Ryzen host, failed again | E36, S79 | incremental-sweep, sweep-latency-test (and -v1 of each) |
| E12 `TimeToCount` | not adopted | E37; §8.3 | time-to-count |
| E13 `Merge` | adopted (cedeefd) | D24 | in the tree (`merge.go`) |
| E14 snapshot and restore | not adopted (size 2.16% over `Bytes()`, bar 1%); N16's format adopted | E38, D27 | snapshot |
| E15 a SIMD fingerprint compare | unmeasurable: a bound | E39 | — |
| E16 interleaving a batch's keys (AMAC) | unmeasurable: a bound | E40 | — |

**lab/speed-2026-11**

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| B1 the displacement bitmap on every lookup | not adopted | E41 | dispbitmap-all-lookups (and -v1), contains-absent-big-bench |
| B1c the bitmap on reads only | adopted (24ea752), reverted (cbfb6e1) and held for the user | S73, A43, E46; §8.4 | dispbitmap-reads |
| S1, S1b prefetching the overflow buckets | not adopted | E42 | overflow-prefetch (and -v1) |
| S2 SWAR overflow match on every path | not adopted | E43 | overflow-swar-all-paths, overflow-live-lab-bench |
| S2c, S2d SWAR overflow match on counts only | S2c failed its rule; S2d adopted (140823d), reverted on the Ryzen host (c305232) | S75, E45 | overflow-swar-count-flag (S2c), overflow-swar-count (S2d) |
| S3 the overflow add word by word | adopted (562c1df) | S77 | in the tree |
| S4 eviction scoring without the view | failed its rule (miss-inserts −0.08% in instructions, −0.05% in the library's own, against −3%) | S76 | — |
| S4b S4 under a rule without MissInsert (written after S4's reading) | adopted (c2c8c0f) | S76 | in the tree |
| S5 bounds checks and inlining | adopted (9946855) | S72 | in the tree |
| S6, S6b a scalar SipHash rewrite | not adopted | E44 | siphash-scalar (and -v1) |
| S7 multi-lane SipHash (AVX-512) | adopted (8269430) | S74 | in the tree (`HashUint64s`) |

**lab/next-2026-11** (and fix/merge-own-stash)

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| N1 duet benchmarking | not adopted | E47 | `lab/duet.sh` (notebook) |
| N2 the speed candidates stacked | not run: 2ca617b had adopted them | S72–S78 | next-n2-b1c-bytes-nobitmap (notebook), never run |
| N3 the batch size gate again | not run: it needed N1's wall-clock bar | E29; §8.2 | — |
| N4 14 freed bits, counters capped | void: the capped model is not the filter | E48 | — |
| N4b the same, counters uncapped | worth building: a decision left to the user | E48; §8.4 | wide-registers |
| N5 page-local alternate lines | not adopted | E49 | local-alt |
| N6 `ActiveKeysAt` | not adopted | E50 | active-keys |
| N7 work counters; E11b in work units | counters not adopted; E11b a candidate, failed on the Ryzen host | E51, S79 | work-counters, work-counters-sweep |
| N8 backyard placement, simulated | not worth writing | E52 | backyard |
| N9 a per-key spilled bit | not adopted | E53 | spilled-bit, spilled-bit-model |
| N10 weighted touches (`TouchNAt`) | not adopted | E54 | touchn |
| N11 a conditional touch | adopted (4579f36) | A45, S81 | in the tree (`TouchIfUnder`) |
| N12 fine entries for short windows, simulated | not worth building | E55 | fine-entries |
| N13 MAWI's light sources | report | §7.2; claims' MAWI row | `lab/mawi` (notebook) |
| N14 resizing | adopted (50e9f5a) in the scope N14b and N14d set | D28, S81 | in the tree (`Resizable`) |
| N15 `Merge` of hot entries, stashes and overflow tables | not adopted | E56 | merge-all |
| N15b N15 with the stash recall | not adopted | E56 | merge-all-recall |
| N16 a checked snapshot format | adopted (d03c19d) | D27, S80 | in the tree (`WriteTo`, `ReadFrom`) |
| N17 a co-location attack | report | E57 | colocation |
| N18 a stash model in TLA+ | the premise holds; it found D24's `Merge` defect | A44 | in the tree (`StashSet.tla`) |
| N19 `DecayedRateAt` | not adopted | E58 | decayed-rate |
| N20, N20b a fitted cut fraction | not adopted | E59 | fitted-cut |
| N21 an AVX-512 overflow-table scan | not run: cachegrind can't decode AVX-512 and N1 gave no wall-clock bar | §8.3 | — |
| M1 `Merge` keeps f's stashed history | adopted (1cb3c35, from fix/merge-own-stash) | D26 | in the tree |

The gap audit re-ran N14–N20 against their specification and gave each gap that needed evidence an arm with its own rule:

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| N14b grow and shrink into sizes that evict | narrowed N14's claim: a grow from a filter that had evicted carries its losses for a horizon (4,412 unflagged lows, all in the transition) | D28 | `TestResize`'s grow from 1,280 (next-n14b-resize-evict in the notebook) |
| N14d a shrink that evicts | holds | D28 | `TestResize`'s shrink to 1,280 |
| N16b N16's clock line, 3 runs | holds: the line is wall-clock by design | D27 | — |
| N16c the size with every section | void: the overflow table was never allocated (single-touch histories are shed under SpillMin 4) | — | next-n16c-size-all (notebook) |
| N16f N16c with SpillMin 1 | holds: +0.006% | D27 | `TestSnapshotSize` |
| N17b N17 over 10 seeds | holds | E57 | colocation |
| N17c N17 with a 64-entry stash | 19.7% of the victim's reads Degraded and 22 unflagged lows: a contract question left to the user | E57; §8.4 | colocation-small-stash |
| N18c StashSet again | holds: the holding runs' state counts identical | A44 | — |

The audit's other arms were proposed and not run; each gap is stated where its claim is:

| Arm | What it would read | Stated in |
|---|---|---|
| N14c | a lock-free `Resizable` whose move recalls the new filter's stash, fed by 4 goroutines | D28's scope; [record/decisions.md](../record/decisions.md) (resizing) |
| N16d | 100,000 structured mutations of a snapshot with its check words recomputed: refused, or restored consistent | D27 (a snapshot is trusted input) |
| N16e | a big-endian restore (`GOARCH=s390x` under qemu) | D27 |
| N17d | the draws a timing attacker needs, on a host with a usable wall-clock bar | E57 (no timing oracle measured) |
| N18b | StashSet with ConstantTime's parked keys and `putBack` | A44 (not modelled) |
| N19b | `DecayedRateAt` with hot keys read through their entries and evicted keys through the overflow table | E58 |
| N20c | the fitted cut trained on three or more trace days and more seeds | E59 |

**lab/h2h-2026-11** (from c0000a1)

The head-to-head lab: the floods of [head-to-head.md](head-to-head.md) faster on the Ryzen host at the same bytes per key, with no answer worse, each arm's rule committed before its reading (6a41545; H6's 0eec769). Its notebook (`H2H-RESULTS.md`, every reading in `lab/`) is on `lab/h2h-2026-11`, each arm on a branch of its own (`lab/h2h-H0` … `lab/h2h-H6`) and their combination on `lab/h2h-stack`. The commits are kept, on `lab/parked-experiments`, while H1, H4 and H6 wait for decisions ([paper §8.4](../paper/08-limitations.md#84-decisions-left-to-the-user)).

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| H0 the eviction without heap defers | passed its rule; adopted (2883df8) | S83 | in the tree (`evict`) |
| H1 entry-free hits (word0's bit 45 marks a key with its own overflow entries) | passed its rule; held: it halves `MaxTick`, needs a new snapshot version, and no model covers its invariant as built (E53's `SpilledBit.tla` models E53's bit) | the notebook | lab/h2h-H1 |
| H2 SWAR overflow match on every path (E43 re-read) | failed its rule | the notebook | lab/h2h-H2 |
| H3 a first touch's misses prefetched together | failed its rule | the notebook | lab/h2h-H3 |
| H4 the saturation shortcut (E32 re-read) | passed its lab rule; read again on main after H0 by the rule of 42d417f (with the regression and stress tiers, ConstantTime and nine floods): speed, accuracy, ConstantTime and stress hold, the regression clause fails outside the defaults; not adopted. It moves ConstantTime's and Background's answers too (their placers search through it), and the keys that still search under saturation are a fixed 1/16 by fingerprint | E32 | lab/h2h-H4; lab/h4-2026-11 (ac468fd) |
| H5 no stores of unchanged shared words | failed its rule | the notebook | lab/h2h-H5 |
| H6 Bloom buckets instead of floors | passed its rule; not adopted as built: its summary sums for any member, Bloom false positives included, the policy declined for floors ([decisions](../record/decisions.md#decided)), and its rule's floods held no light flood of keys at or over `SpillMin`; a max summary is the next arm | the notebook | lab/h2h-H6 (v4) |
| the stack (H0, H1, H4, H6 v4) | reported, not judged; not mergeable as built: its snapshot version is unchanged though word0 and the overflow table's format change | the notebook | lab/h2h-stack |

**lab/bio-2026-11** (from f430207)

Mechanisms taken from biology, each arm's rule committed before its reading, but for B1b and B1c, whose rules were written after B1's work reading and say so. It ran on the WSL2 guest of the Ryzen host without performance counters: its ns/op are 3 interleaved rounds in one test binary (B1's rule named 8), indicative only; the deterministic readings (answers, counters, lines touched) are what the verdicts rest on. Its notebook and code are the three patches above, and its commits are on `lab/parked-experiments`. No arm has a claim id: none was read by the claims' own checks.

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| B1 scent marks on full lines (a bee's fading mark on an emptied flower) | failed its rule: answers and counters identical to the base, a search's distinct alternate lines 8.21 → 5.07 at churn load 1.00 (1.62x, under the 2x asked), 2.04x at 1.10 and 3.05x at 1.15, but InsertSteady 1.20, a 4M-key InsertSteady 1.33, MissInsert 1.08 and InsertSaturated 1.14 of the base (InsertNearFull 0.94; hits and counts 1.00–1.01), for 18.8 → 19.1 B per key. The base's eight first-level loads overlap; a mark's own load and branch ahead of each line load stop that | the notebook | scent-marks (`TF_MARKS=1`, the default with the patch) |
| B1b the primary line marked too when an insert lands in its alternate | failed its rule: 1.71x at load 1.00 | the notebook | scent-marks (`TF_MARKS=2`) |
| B1c marked leaves spend no search budget | failed its rule as written (more lines per search than B1b at load 1.15, 26.96 against 21.20); evictions at load 1.15 4,577 → 1,238 with 0 missed and 0 false seen, in 2.41x fewer lines than the base, but InsertNearFull 1.31, InsertSaturated 2.08 and MissInsert 1.85 of the base: in a saturated table every leaf is marked and the search never spends its budget | the notebook | scent-marks (`TF_MARKS=3`) |
| B3 a fovea for hot entries (a model) | passed its rule, worth building: a strict limiter admits 0.81–0.92 of what an exact log admits on a 1 s window and 0.94–1.00 on 5 s (the hot entry as it is: 0.41–0.52 and 0.50–0.64, inside paper §4.2's 30–65%), and at 0.8x the limit denies 8–15% of requests while under it at 1 s and under 1% at 5 s (50–51% and 36–37%); no arm admitted past a limit. One key, no entry protocol, no memory reading (a second line per hot entry), and limits under 31 a unit never promote a key today: those rows need promotion on an uncertain denial | the notebook | fovea-model |

**lab/bio2-2026-11** (from 2959e45)

More mechanisms taken from biology, both arms models read by deterministic counts (nothing is timed), each arm's rule committed before its reading, but for B5b, whose rule was written after B5's reading and says so. It ran on the WSL2 guest of the Ryzen host. Its notebook and code are the three patches above, and its commits are on `lab/parked-experiments`. No arm has a claim id: none was read by the claims' own checks.

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| B4 spike timing for sparse keys (a neuron that fires rarely codes by spike times, one that fires fast by rate; a model) | passed its rule, worth building: with the window at the horizon and limits of 3, 5 and 6, a strict limiter admits 0.998–1.000 of what an exact log admits (the filter: 0.834–0.931) and denies 0.1–0.6% of requests while under the limit (11.1–43.4%); a 30 s window with limit 3 reads 0.997–0.998 (0.833–0.883); no arm admitted past a limit. Velocity error 0.0779 → 0.0777, no window above the base, the sparse shape 0.0460 → 0.0141. Timing mode ends at a seventh event inside the horizon: "5 in 10 s" on a 60 s filter reads as the base (0.68–0.80), and 0.998–0.999 only on a filter whose horizon is 10 s (the base there 0.839–0.916). The rule's void clause (the base admitting 0.90 or more) named no offered load: the base is under it at 2x and over it at 0.8x (0.916–0.931); read as not void. One key's register: no slot protocol (the offsets anchored to the epoch, a touch rewriting up to five of them), and the hot index loses its top bit | the notebook | spike-model |
| B5 larval slots (a frog builds the adult only for the larvae that survive; a placement model) | failed its rule (clause 3): the model is the filter's to load 1.15 (evictions 0, 0, 3,985 against 0, 0, 4,577; relocations within 1%), 68.3% of live keys are larvae, the table at load 1.00 is 55.8% full in words (84.8% as adults), no eviction to load 1.50 (the first at 1.75), and unseen touches that search fall 22.6% → 0.4% at load 1.00 and 56.9% → 1.3% at 1.15; but 60.5% of second touches at load 1.00 need a move, against the 15% of the rule (0.17% a search, 3% allowed) | the notebook | larval-slots-model |
| B5b a new larva takes an empty pair first | failed its rule (clause 3): 25.7% of second touches at load 1.00 need a move (34.3% at 1.15), clauses 0–2 as B5. Reported, not judged: 74.1% of second touches grow in their own pair, 10.4% move inside their own line, 15.3% to their other line (B5: 39.4%, 45.6%, 14.9%). Not read: a word that changes kind under the slot protocol, the hit path telling a larva from an adult, a larva's 35-bit time | the notebook | larval-slots-model (`TF_LARVA_SPREAD=1`) |

Two postulates are written in the notebook and were not run: B6, an arena for hot entries (a refused key can prove only 31 events a unit, the rate that already holds an entry, so a contest for entries needs a few entries with a tenure of one unit, counted exactly, from which the heavier occupant swaps in), and B7, growth by segments (the line index keeps hash order, so a table could grow a stretch at a time if `alt` were an involution inside a stretch, E49's chunks).

**lab/bio3-2026-11** (from a3cf1ba)

A third set of mechanisms taken from biology, each arm's rule committed before its reading, but for B8b and B9b, whose rules were written after the reading of B8 and B9 and say so. B8 and B8b ran the filter itself and count placements and answers; B9 and B9b are placement models. Nothing is timed. It ran on the WSL2 guest of the Ryzen host. Its notebook and code are the three patches above, and its commits are on `lab/parked-experiments`. No arm has a claim id: none was read by the claims' own checks.

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| B8 despotic placement (dominants hold the good sites, the ideal despotic distribution) | failed its rule (clauses 1 and 2): answers identical to the base at load 1.00, but hits found in the alternate line 0.1988 → 0.1827 on the 80/20 stream (half asked) and 0.2192 → 0.2243 on the churn stream (1.02 allowed), at 8% more entries scanned a search | the notebook | despotic-placement (`TF_DESPOT=1`) |
| B8b earned territory (a territory is contested once the claimant has shown what it is) | failed its rule (clause 1): hits in the alternate line 0.85 (homing), 0.74 (and the challenge) and 0.66 (and B8's order) of the base on the 80/20 stream at load 1.00 (half asked), 0.93-0.96 on the churn stream; the challenge costs 0.09-0.13 moves a hit (5% allowed); answers identical, no key missed. 34% of homing tries find a free slot, because a full primary line mostly stays full: the second line is paid on first repeats of cold keys (0.6 hits a key), which have no history to rank | the notebook | despotic-placement (`TF_DESPOT=2`, `6`, `7`) |
| B9 the cuckoo chick (a chick takes a nest-mate's place where it hatched; a placement model) | failed its rule (clause 3, and clause 4 by 5 keys): no promotion refused under squatters, heavy events counted whole 0.16 → 1.00, no eviction at load 1.00 on S1; but at load 1.15 on S1 33,037 evictions against the table arm's 16,022 (1.10 allowed), because the table arm holds a hot table's 1/32 of bytes more | the notebook | chick-model |
| B9b the chick at equal bytes | failed its rule (clause 4, by 6 keys): 1.0000 whole on S2, evictions at load 1.15 1 against 16,022 (S1) and 42,467 against 48,190 (S2), but on S2 at load 1.00 6 plain keys are evicted (none allowed). The gain at load 1.15 is mostly the bytes: with no heavy keys 33/32 of the lines alone take evictions 3,985 → 0. Not read: the slot protocol for a pair, the paths that must learn `fp = 0`, the stash and overflow entry of a history with wide counts, demotion | the notebook | chick-model (`TF_CHICK_BYTES=1`) |

Two postulates are written in the notebook and were not run: B10, a reclaimer with a deadline (a call that finds the pass older than a quarter of the timestamp's range sweeps more lines, older than three eighths finishes the pass before it answers: the guarantee paper §8.3 needs to free 14 bits a slot, with no ticker), and B11, a snapshot that rebases (a restore subtracts a base that is a multiple of two horizons from every timestamp, so a lineage of snapshots stops ageing toward `MaxTick`).

**lab/bio4-2026-11** (from 145dd52)

A fourth set of mechanisms taken from biology, each arm's rule committed before its reading, but for B12b, whose rule was written after B12's reading and says so; B12b's rule was in the tree before its reading but committed after the reading began (a commit step failed unnoticed), its text unchanged, as the notebook records. Every arm ran the filter itself, none a model: the verdicts rest on deterministic counts, the test tiers and the concurrent checks, and the one timing is 3 interleaved rounds in one test binary, indicative only. It ran on the WSL2 guest of the Ryzen host. Its notebook and code are the three patches above, and its commits are on `lab/parked-experiments`. No arm has a claim id: none was read by the claims' own checks.

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| B12 the feeding buzz (a bat calls faster in the last moments of a strike: resolution bought where a decision turns on it) | failed its rule (clauses 2–6): no admission past a limit in any row, and on 10 s/3, 10 s/5, 30 s/10 and 60 s/16 0.983–0.993 of what an exact log admits offered 2x (the base 0.681–0.787), but 1 s/5 0.507 → 0.513, 5 s/10 0.594 → 0.710 and 60 s/6 0.834 → 0.798, from three faults of the entry: trusted only while no bucket held 31 (an older bucket reaches it in 12 s at 5 events/s), 16-bit steps read two horizons late, two ways a key | the notebook | feeding-buzz (`TF_BUZZ=1`) |
| B12b the buzz, mended | passed its rule, worth building: offered 2x, a strict limiter admits 0.988–0.999 of what an exact log admits for every rule of limit 16 or less on 1–60 s windows (the base 0.507–0.834), and offered 0.8x its false denials fall from 16–49% of requests to 0.1–3.4%; beside tfbench's churn stream at loads 1.00 and 1.15, 0.975–0.990; with 3.6 contested keys an entry, or one request in ten a plain touch, above the base in every row (0.638–0.877); no admission past a limit from one goroutine or eight, under the race detector too; nothing allocated before an uncertain refusal, 0.59 B per key after. Nothing past a limit of 16, nothing for `Count`; speed, `Resizable` and a model of the trust rule not read | A46; adopted (366f4c9) | feeding-buzz (`TF_BUZZ=2`); in the tree as `buzz.go` |
| B13a the middle ear, freed (when mammals got a second jaw joint, the old hinge's bones became the ossicles: parts a new joint had made idle) | sound by its rule: with both words moved together at every unit change, the register's 4-bit epoch is never read at a lag (172,374 decodes → 0 on the churn stream at load 1.15, 122,635 → 0 on the velocity workload); `tfbench -exact` byte-identical, the vectors and the short suite pass plain, with `TF_BG=1`, `TF_CT=1` and under the race detector, the soak (266 M operations) and the concurrent fuzzer (5 min) clean; a touch that starts a unit 1.05 of the base (indicative). Without a 16-byte CAS it does not demote (`TestHotDemotion` fails) and such a touch holds the slot (1.10) | D29; adopted with B13b (366f4c9), its demotion and pointer reset pinned to word0 | middle-ear (`TF_EAR=1`); in the tree (`realign`, `stamp`, `demoteSlot`, `unpoint`) |
| B13b the freed bits as the newest bucket's onset | passed its rule, worth building: velocity error 0.0779 → 0.0671 (1 s 0.2138 → 0.1671; the bursts shape at 1 s 0.4258 → 0.0868), no window above the base, D19's model of a 4-bit onset to the fourth decimal, at 18.8 B per key; `Seen`, `Upper`, `Saturated` and the strict limiter's decisions identical to the base's; the attack tests, the single-owner fuzzer (1.36e8 operations), the soak and the concurrent fuzzer pass; `TestConformance` fails on the vectors' pinned `Count`s (32 operations read 1 higher, within `Upper`). A format change: the vectors, snapshots across modes, and for a port the choice between a 16-byte CAS and a hold at every unit change. No model of the slot protocol without the epoch | D29; adopted (366f4c9) | middle-ear (`TF_EAR=2`); in the tree (`nextRegU`, `estimate`) |

Three postulates are written in the notebook and were not run: B14, an evergreen overflow table (each bucket stamped with the epoch it was last cleaned at, read against its own stamp and cleaned by the adds that load it, so moving the epoch is one store and the sweep's stall goes), B15, a reflex arc (a conditional touch of a key whose word1 is a register decided from the two words and committed by one 16-byte CAS from them, with no lock), and B16, disuse atrophy (the hot table's reclaim scan hands an idle heavy key's counts back to its slot as soon as they fit a register, instead of holding the entry for a horizon).

**lab/sw-2026-11** (from 8b3ba44)

The short-window lab: target 7's gap, which the record held to be one of information near now (D18, D19, E34, E59; the 1 s window 0.1671 of a 0.0671 mean), priced first as models and then built on the filter, each arm's rule committed before its reading; W4b's, W4c's and W5c's rules were written after the reading of the arm before them and say so. The models are deterministic; the filter's arms rest on `tfbench -exact`, the answer digest, the test tiers in every mode and the concurrent checks under the race detector; speed is 3 interleaved rounds in one binary, indicative only. It ran on the WSL2 guest of the Ryzen host. The branches are `lab/sw-2026-11`, `lab/sw-w5`, `lab/sw-w5b` and `lab/sw-w16-reading`; the notebook (`SW-RESULTS.md`, with each rule and reading) is the patch above and the raw outputs are on the branches (under `lab/` on `lab/throughput`). No arm has a claim id, no target status is changed, and nothing is adopted: the drip log is behind the build tags `tfdrip` and `tfregrow`.

| Arm | Verdict | Recorded as | Code |
|---|---|---|---|
| W1 what the short windows need, priced | report: read with the onset, the exact times of a key's last 5 events meet target 7 (0.0466; D19 priced 4 at 0.0582 without the onset), a delta-coded log of recent events does so at 14-15 bits (0.0482-0.0489 on two seeds), two exact exponential traces (0.25 s, 0.5 s) at 0.0474; sub-unit counts need 70 bits | the notebook | sw-information (`TestShortWindowInformation`) |
| W2 encodings at a fixed budget | passed its rule: a shift register of unary-coded gaps at unit/16 (156 ms), whose cut code bounds the next gap, reads 0.0435 at 12 bits (held-out 0.0429), 0.0405 at 15; fixed-width logs 0.0479-0.0512, two traces 0.0493 at 14 bits | the notebook | sw-information (`TestShortWindowEncodings`) |
| W3 the unary log on other rates | passed its rule: 0.57-0.79 of the filter's mean at 12 and 15 bits with every rate halved or doubled and on Poisson keys at log-uniform rates, no window worse | the notebook | sw-information (`TestShortWindowRobust`) |
| W4 the drip log on the filter (`tfdrip`, 12 bits in word0, `MaxTick` 2^34-1) | failed its rule: velocity 0.0438 on tfbench's workload and the default build unchanged, but a race left the log against the register (`TestSlotUnitRaces`), a resize dropped the log, and an event exactly on a window read at a touch's instant is placed to its quantum | the notebook | drip-log-w4 |
| W4b W4 mended | failed its rule: a touch whose count fails and retries pushed its event twice; and on sustained traffic with bursts inside it the filter kept almost none of the model's gain | the notebook | drip-log-w4b |
| W4c W4b mended again | passed as read, then revised: fails clause 5. Its test no longer read the log, and a probe that does (`TestDripPushOnce`) found a recalled history pushed twice (3 of 160,000 keys) | the notebook | drip-log |
| W4d the recalled history keeps its log | passed: target 7's metric 0.0450 on the filter (1 s 0.0592), at `MaxTick` 2^34-1 | the notebook | `lab/sw-2026-11` |
| W5a, W5b, W5c, W5d the wrapped last touch | W5a passed; W5b failed as written; W5c passed for runs under one horizon; W5d failed (clause 6). The wrap is set aside | the notebook | wrapped-last-touch-w5a, wrapped-last-touch, `lab/sw-w5b` |
| W6 fresh seeds | passed: 0.0445-0.0454 on 40 seeds (default 0.0661-0.0674) | the notebook | `lab/sw-2026-11` |
| W7, W7b every answer against a shadow under concurrency | both failed as written, on the burst shape; the spread shape holds | the notebook | `lab/sw-2026-11` |
| W8, W8b one push per touch, modelled (`DripPush.tla`) | passed | the notebook | `lab/sw-2026-11` |
| W9, W4e the hot restore's push | W9 found a double push on W4d; W4e mends it and passed | the notebook | `lab/sw-2026-11` |
| W10, W10b `Count` and the log checked under concurrency | W10 failed as written, a defect of its check; W10b passed | the notebook | `lab/sw-2026-11` |
| W11, W11b the hot restore's other legs | W11 failed as written on two legs, a defect of its probe; W11b passed | the notebook | `lab/sw-2026-11` |
| W12 the gain under lag and concurrency | passed: the gain holds to a lag of 10 ms; at a 1 s stall of 1% of events the metric reads 0.0502-0.0512 | the notebook | `lab/sw-2026-11` |
| W12b that loss split by the log's class | passed: dead logs carry 0.959-0.969 of it | the notebook | `lab/sw-2026-11` |
| W13 each touch's pushes counted | passed: no push twice in 27.9 billion fuzzer touches | the notebook | `lab/sw-2026-11` |
| W14 the gain under load | passed, all five clauses | the notebook | `lab/sw-2026-11` |
| W15 dead logs regrown (`tfregrow`) | passed: 0.0452-0.0456 at the 1 s stall; jitter of 1 s still reads 0.0900-0.0919 | the notebook | `lab/sw-2026-11` |
| W16 each guard of the log taken out | partial: the gate fails (`unpoint` unreached); `w4c`, `w4d`, `placed`, `forget`, `kill` caught; `bump` cut by a host restart; `promote`, `misscut`, `snap` not run | the notebook | `lab/sw-w16-reading` |

Where it leaves the weakness, at the same 16 bytes a slot: target 7's metric 0.0671 to 0.0450 on the filter with `tfdrip`, and 0.0452-0.0456 under a 1 s stall with `tfregrow`, at a `MaxTick` of 2^34-1 (4.8 hours at 1 µs). Jitter of 1 s reads about 0.09. Before the drip log could ship: `MaxTick`, the snapshot layout, the ports and specification, speed and TLA+ (W15's list). Target 7's status is the user's. Not read: MAWI.

**lab/tp-2026-12** (from e6646c1)

The throughput lab: the drip-log build (`tfdrip,tfregrow`) against the head-to-head's exact map at twelve threads, bar 1.00 on each of six floods. Branches `lab/tp-2026-12` (notebook `TP-RESULTS.md`, gates and raw readings), the stages `lab/tp-s0` to `lab/tp-s6`, the Go reference `lab/tp-r1ref` and the Rust port `lab/tp-rust`, all now part of `lab/throughput`; the notebook is the patch above. Nothing is adopted. Ryzen host.

| Stage | Reading (geometric mean over the six floods, t12) |
|---|---|
| S0-S2 huge pages, inlining, counters and locks off the hot path | each kept; stack 1.1286 of the base |
| S3-S5 vector overflow scan, one-step repeat, full-line bits | each kept; S5 0.7240 of the map |
| S6 the one-step takes emptied logs | kept, 1.1161 of S5; 0.8010 of the map |
| R1 the Rust port of the drip build | 0.8509 of the map |
| R2 S0-S2 in the Rust port | 1.1129 of R1, 0.9304 of it at one thread; 0.9825 of the map |
| R3 the bar, read once: R2's build against the map, 12 pairs a flood | **not met**: heavy2x 0.9423, heavy4x 0.8363 and heavy8x 0.9798 are under 1.00; heavy1x 1.0187, heavy16x 1.0579 and light16x 1.2543 are not. 1.0071 of the map |
| the overflow buckets fetched early and SipHash-1-3 inlined (64849ce; Rust only), on two floods | 1.0407 of the build before on heavy2x and 1.0363 on heavy4x, ahead in all 24 pairs; 0.9570 and 0.8787 of the map |
| the bar, read once more: the lab with `main` merged and the early fetch, against the map, 12 pairs a flood | **not met**: heavy2x 0.9466, heavy4x 0.8857, heavy8x 0.9943 and heavy16x 0.9845 are under 1.00; heavy1x 1.0392 and light16x 1.2384 are not. 1.0092 of the map |
| a cheaper search in a full table (d154c4c in Rust, 603fa24 in Go and C++): no call on a spent budget, the pressure stored when it moves, prefetches for loads; one thread's answers are the same | Rust, of the build before, median of 9 rounds a flood: 1.0743, 1.0689, 1.0501, 1.0625, 1.0596, 1.2092 (heavy1x to light16x). Go, the same way: 1.048, 1.048, 1.052, 1.064, 1.041, 1.072. First touches at one thread, geometric mean of four benchmarks' ns/op over the build before: Go 0.901, its lab build 0.907, C++ 0.815. By the ports' rule it holds in C++ and Go's lab build and **not in Go's default build**, where a hit on a small hot table reads 1.166: over 12 shuffled function orders the same ratio is 0.997, so that is where the code lies. The bar has not been read with it |

The bar is not met in either reading of it: it asks every flood's median to be at or above 1.00. Three were under it in R3, heavy4x by 16%, and four in the merged build's, heavy4x by 11%. The early fetch narrows heavy2x and heavy4x and closes neither; its own reading covers those two floods, so it is not a reading of the bar. An hour's soak of each language's lab build under its race detector passed before R3.

A run of the map changes the map's next run: in the merged build's reading the map is 2 to 5% faster right after a run of itself on five of the six floods, and Clepsydra within about 2% either way, so each median mixes two states. The bar's next reading puts an uncounted run of the same program before each timed one; its rule is `lab/tp/warm-rule.txt` on `lab/throughput`.

**agy/flood** (from 2743307): the 4x and 8x floods

An overflow table that falls from exact entries to a Bloom filter (`morph1c`), a cached "no overflow entry" bit per slot (`cert`), and an eviction shortcut (`empty`), written by another agent and reviewed here. Nothing is merged; the branches are `agy/flood` (its own report, `FLOOD-REVIEW.md`) and `agy-arm/*`.

| Mechanism | Review's finding | Recommendation |
|---|---|---|
| `morph1c` | innocent refusals at 8x flood fall from 98.98% to 0.78%, but offenders pushed out and returning are let past the limit unflagged (4,272 of 4,816 keys at 2x capacity of filler), and after one burst new keys can be refused for as long as traffic continues (99.9% at 2x capacity after an hour) | drop |
| `cert` | answers equal to base with the later fix; its slot check has no test. Speed with the fix, read once: 1.069 at twelve threads and 1.149 at one, but light16x's median 0.9856 is under its floor 0.9895, so its rule says dropped | the rule drops it |
| `empty` | answers equal, but the shortcut never fires after a filter's first window | drop as built |

**The biology labs' arms adopted** (366f4c9, from 0df8d1d)

Of the four labs' arms and postulates, the two that passed their rules on the filter itself and change what a caller gets were ported, without their switches, and read again on the filter as it merges: B12b as buzz entries (A46) and B13a with B13b as a register with no stored unit and an onset (D29). Each was read by the test tiers (sanity in every mode, regression, stress), the perf gate against 0df8d1d with four new benchmarks (S84), and a model of the slot protocol the lab had not written (`SlotUnit.tla`), which found that B13's reset of a hot pointer whose entry was reclaimed, a CAS of word1 alone, could leave a register a unit behind its last touch; the port pins it to word0 (`unpoint`), and without a 16-byte CAS it demotes under a hold, where the lab's arm did not demote. `TestSlotUnitRaces` then drove the model's three plain-CAS interleavings (demote, stamp, unpoint) on the filter: each guard undone fails its own case, by 16-byte CAS and by hold. The others were not ported: B1–B1c, B5, B5b, B8, B8b, B9 and B9b failed their rules; B3 (a fovea for hot entries) and B4 (spike timing) passed as models only, and B12b's logs give the strict limiter what B4 gave it for every limit up to 16 on the filter itself (B3's rows past 16 need promotion on an uncertain denial first); the postulates (B6, B7, B10, B11, B14–B16) have no reading, and are listed in [paper §8.3](../paper/08-limitations.md).
