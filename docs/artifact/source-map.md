# Source map of the Go implementation

Every file of `go/`, by category. Go builds a package from one directory and requires a package's white-box tests (which reach its unexported fields and test hooks) to sit in that same directory, so the library and its tests share `go/`'s root; everything that can stand on its own is a package of its own under `go/internal/`, and the tooling sits under `go/verify/`. The verification scripts also rely on this: `verify/replay.sh` treats the non-test `.go` files of the module's top directory and of `internal/cpu` and `internal/siphash` as "the library", and copies test files into older commits by name ([reproducing.md](reproducing.md#replays)).

## Library: `go/` (package `temporalfilter`)

| File | What it holds | Paper |
|---|---|---|
| `filter.go` | `Config`, `Filter`, `New`, `Result`, the clock and the hashes, every public single-key operation and every counter | [§4.1](../paper/04-operations.md#41-operations) |
| `slots.go` | the slot words' layout, the claim stripes and their move counts, lookups (`locate`, `find`), fingerprint, tag and line arithmetic | [§3.1](../paper/03-design.md#31-table-and-slot-layout), [§5](../paper/05-concurrency.md) |
| `touch.go` | the touch and count paths: `touch`, `count`, the stable lookup, the overflow read (`addSketch`), realign and its 16-byte CAS | [§4.1](../paper/04-operations.md#41-operations), [§5.5](../paper/05-concurrency.md#55-sixteen-byte-cas) |
| `cuckoo.go` | a first touch's placement: `miss`, the cuckoo search and the eviction policy (`claimAt`), install, relocation, abandon | [§3.3](../paper/03-design.md#33-placement) |
| `stash.go` | the eviction stash and the wait room: put, wait, recall, the Background placer goroutine | [§3.3](../paper/03-design.md#33-placement), [§3.4](../paper/03-design.md#34-background-placement) |
| `ctclock_windows.go`, `ctclock_other.go` | the clock ConstantTime's pads are spun out on: the performance counter on Windows, Go's own elsewhere (changes 132) | [§3.8](../paper/03-design.md#38-constant-time-mode) |
| `ct.go` | ConstantTime's pads, and the placement steps the pads and the Background placer both run | [§3.8](../paper/03-design.md#38-constant-time-mode), [§3.4](../paper/03-design.md#34-background-placement) |
| `batch.go` | the batches: prefetched chunks of keys, each touched from the slot found | [§4.1](../paper/04-operations.md#41-operations) |
| `decay.go` | the decay sweep: `ContinuousDecay` and its inline steps | [§3.9](../paper/03-design.md#39-reclaiming-slots) |
| `register.go` | the velocity register: packing, advance, spill, the onset, the estimate, `unpoint` (D29), `bump` (the usual counts, with `bumpFull`; `bumpSlow` every case, S88), `swap2` (both words of a slot at once: the count, A50; A51, A54) | [§3.7](../paper/03-design.md#37-the-velocity-register) |
| `hot.go` | hot entries: promotion, the lock-free add, demotion pinned to word0's unit (`demoteSlot`), reclaim, one reference per entry (`hotDrop`, `hotHold`, `hotForget`, A53) | [§3.6](../paper/03-design.md#36-hot-entries) |
| `ghost.go` | the overflow ghost table: two buckets, floors, epochs | [§3.5](../paper/03-design.md#35-the-overflow-table) |
| `overflow.go` | the count-min overflow sketch the ghost table replaced, kept for the experiments | [record/decisions.md](../record/decisions.md#overflow) |
| `merge.go` | `Merge`: one quiescent filter's keys added to another | [§4.1](../paper/04-operations.md#41-operations) |
| `snapshot.go` | snapshots: `WriteTo` and `ReadFrom`, the format's seven sections and their CRC32C check words (version 3; version 2 read and converted), the built-in clock's re-anchoring | [§4.1](../paper/04-operations.md#41-operations) |
| `resize.go` | `Resizable`: a filter whose Capacity changes, the old filter read beside the new for a horizon, keys moved on their next touch | [§4.1](../paper/04-operations.md#41-operations) |
| `touchif.go` | `TouchIfUnder`, `TouchIfUnderAt`: a touch only while the key is under a limit, serialized per key by 64 stripes; for a limit of 16 or less, buzz entries decide (A45, A46) | [§4.2](../paper/04-operations.md#using-the-trust-flags) |
| `buzz.go` | buzz entries: an exact log of a key's admitted conditional touches, given on a refusal in doubt, for limits of 16 or less (A46) | [§4.2](../paper/04-operations.md#using-the-trust-flags) |
| `go.mod` | the module, `github.com/scooter-sensei/clepsydra/go`: Go 1.24.7 at least, toolchain go1.27.3 | — |

## Internal packages: `go/internal/`

| Package | Files | What it holds |
|---|---|---|
| `cpu` | `cas2_amd64.go`, `cas2_amd64.s`, `cas2_arm64.go`, `cas2_arm64.s`, `lse_linux_arm64.go`, `lse_darwin_arm64.go`, `cas2_other.go`, `prefetch_asm.go`, `prefetch_amd64.s`, `prefetch_arm64.s`, `prefetch_other.go` | the platform primitives: `CAS2` (LOCK CMPXCHG16B on amd64, with a CPUID probe for CX16; `CASPAL` on arm64 Linux and macOS, where the system reports it [A56]; `HasCAS2`; a stub elsewhere) for realign [A33] and the other steps on both words of a slot [D29, A51, A54], and `PrefetchLines` (`PREFETCHT0` on amd64, `PRFM` on arm64, plain loads elsewhere) for the batches [S48] |
| `siphash` | `siphash.go`, `siphash_test.go`, `batch.go`, `batch_amd64.go`, `batch_amd64.s`, `batch_other.go`, `batch_test.go` | SipHash-2-4 behind `Config.Key`, and its reference vectors; `Key.HashUint64s`, 8 keys at once on AVX-512F (`hash8x`, `cpuHasAVX512F`), else the scalar hash [S74] |
| `workload` | `churn.go` | the scorecard's churn stream, shared by `cmd/tfbench` and the placement test |
| `registersim` | `doc.go`, `registers_experiment_test.go` | the standalone simulation of the linear, dyadic and Laplace registers [D12] |
| `ecm` | `ecm.go`, `ecm_test.go` | the ECM-sketch (Papapetrou et al. 2012), the head-to-head's competitor at equal memory: exponential histograms in a count-min array, level minima from the paper's invariant 1 for every range, checked against exact counts [D20] |

## Command: `go/cmd/h2h/`

The head-to-head harness ([head-to-head.md](head-to-head.md)): `trace.go` (part 1's flood traces, their format and generator; `gen -mid` adds light floods of 4- and 8-event keys), `clep.go` (the Clepsydra arm's five passes), `ecmarm.go` (the ECM-sketch under the floods: its passes and its sizing), `timing.go`, `tsc.go`, `tsc_amd64.s`, `tsc_other.go` (RDTSCP and the log-linear latency histogram, as `bench/h2h` has them), `report.go` (scores every arm's answers, summarizes the passes), `accsum.go` (one acc pass's answers scored on one line, for readings that pool rounds), `velocity.go` (part 2: the scorecard's velocity workload with the key count as a parameter, Clepsydra and the ECM-sketch at equal memory), `main.go`. The industry arms are the Rust crate `bench/h2h/` at the repository's root (`pingora-limits` and DashMap, pinned in its `Cargo.lock`).

## Command: `go/cmd/tfbench/`

`main.go` (flags, the scorecard row, appending to [the scorecard history](../record/scorecard-history.md)), `accuracy.go` (the deterministic accuracy harness, `-exact`), `speed.go` (the speed columns) and `speed_stub.go` (built with `-tags accuracyonly`, so the harness runs on library versions without the speed code's API).

## Tests: `go/*_test.go` (package `temporalfilter`)

| Category | Files |
|---|---|
| Smoke and unit | `smoke_test.go` (every public operation once, three configs), `filter_test.go`, `register_test.go` (`TestBumpAsBumpSlow` and `TestFullBucketRace`: the hit path's short counts, S88), `disp_test.go` (the displaced bit), `batch_test.go`, `ghost_test.go`, `hot_test.go`, `background_test.go`, `ctwait_test.go` (ConstantTime's waiting keys), `merge_test.go` (`Merge`, D24), `snapshot_test.go` (D27; `TestSnapshotCross` with `SNAP_OUT`/`SNAP_IN` across builds; `TestSnapshotV2` restores `testdata/snapshot-v2.bin`, a version 2 snapshot 0df8d1d wrote, D29), `resize_test.go` (D28), `touchif_test.go` (A45), `buzz_test.go` (A46; `TestBuzzReading` with `TF_EXP=1`), `hashbatch_test.go` (`HashUint64s` equals `HashUint64`, D25), `mass_exp_test.go` (`TF_EXP=1`: `mass` from word1 equals the view's, S76) |
| Conformance | `conformance_test.go` (`spec/vectors/`, `-update` regenerates them) |
| Regression of fixed bugs | `regress_test.go`, `dup_test.go`, `reloc_race_test.go`, `abandon_test.go`, `read_race_test.go`, `restore_test.go`, `lost_test.go`, `movecopy_test.go`, `restorewait_test.go` (A37), `mirror_test.go` (A39), `hotdrop_test.go` (A40, A53, A54), `merge_stash_test.go` (D26), `floorrace_test.go` (A48), `floored_test.go` (A49) |
| Concurrency races on hooks | `gaprace_test.go` (A21), `roomrace_test.go` (A20, A24), `split_race_test.go` (971dc4a, 64ebd85, A23), `sweep_race_test.go` (A26), `install_race_test.go` (A27), `tagstripe_test.go` (A28–A30, A51, A52), `hotspill_test.go` (A32, A38), `stash_race_test.go` (A6), `cas2_test.go`, `cas2_other_test.go` (realign both ways, A33), `slotunit_race_test.go` (demote, stamp and unpoint pinned to word0's unit, D29) |
| Fuzzers and soak | `fuzz_test.go` (`TestFuzzUpper`), `fuzzconc_test.go` (`TestFuzzConcurrent`), `soak_test.go` (`TestStressSoak`), `tagamp_test.go` (the tag amplifier, `TF_CFUZZ_TAGS`, `TF_STRESS_TAGS`) |
| Attacks | `attack_test.go` |
| Deterministic experiments (`verify/expected/`) | `placement_test.go` (the placement oracle, D8–D11), `rate_test.go` (A15), `velbound_test.go` (D18), `velinfo_test.go` (D19), `secexp_test.go` (A9–A11), `floodexp_test.go` (A14) |
| Speed and host probes | `bench_test.go` (the benchmarks), `cycles_linux_test.go`, `cycles_other_test.go` (`cycles/op`), `throughput_test.go` (S37, S53), `inserttail_test.go` (S38, S45, S61), `timing_test.go` (S28, S41), `ctexp_test.go` (S33, S36), `hostprobe_test.go` (S42, S43), `sweeplat_test.go` (`TF_EXP=1`: the overflow sweep's stalls, call by call; S79, E36) |

## Scripts and verification: `go/test.sh`, `go/bench.sh`, `go/verify/`

| Path | What it holds |
|---|---|
| `test.sh` | the five test tiers, the entry point every implementation provides ([conformance](../specification/conformance.md#test-tiers)) |
| `bench.sh` | race tests, then a scorecard row |
| `verify/run.sh`, `isolated.sh`, `replay.sh`, `experiments.sh`, `tla.sh` | every claim check, offline isolation, replays of recorded results, reverted experiments, model checks ([reproducing.md](reproducing.md)) |
| `verify/ab.sh`, `lrab.sh`, `speed.sh` | speed A/B, placement-randomized A/B, the speed report ([measuring-speed.md](measuring-speed.md)) |
| `verify/h2h.sh` | part 1 of the head-to-head: both runners, the traces, the rotated rounds, the ECM-sketch supplement, the report ([head-to-head.md](head-to-head.md)) |
| `verify/lib/` | `lib.sh` (tree export, import rewriting) and `checks.sh` (the checks behind `run.sh` and `test.sh`), sourced by the scripts |
| `verify/expected/` | the golden outputs the deterministic checks must match byte for byte |
| `verify/experiments/` | reverted experiments as git patches, and the deleted lab branches' notebooks, tools and raw readings (`lab-notebook-*.patch`) ([experiments.md](experiments.md)) |
| `verify/testdata/` | older versions of `ghost_test.go` and `restore_test.go`, and `mirror_test.go` without its read check, that the bug replays need |
| `verify/tla/` | the TLA+ models of the slot protocol and of a stash set (`StashSet.tla`, A44); `verify/tla/experiments/` holds `HotCells.tla`, `DispBitmap.tla` and `SpilledBit.tla`, models of experiments not adopted (E23, E46, E53) |

## Ports: `cpp/`, `rust/`

Each port translates the library file by file, so each `.go` file above has one counterpart in each: their READMEs' architecture tables map them ([C++](../../cpp/README.md#architecture), [Rust](../../rust/README.md#architecture)), and each keeps the reference's function names, test names and claim tags. Each port's `test.sh` provides the five tiers and compares its regression outputs with `go/verify/expected/`.
