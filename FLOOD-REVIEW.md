# Flood Review: Heavy 4x and 8x Flood Hardening (`agy/flood`)

## Summary (5 Sentences)

1. Branch `agy/flood` replaces the 64-byte 2-choice 3-floor overflow table with a 1-choice 256-byte exact-to-Bloom `MorphGhost` table (`fp:23 | cnt:7 | sl:2`, 63 exact entries per bucket morphing independently to a 2,036-bit `k = 6` Bloom filter), adds a 2-bit-per-slot ABA-free overflow certificate side table (`cert` + `floorPal[2]`), and adds a race-free 64-shard `emptyMask` / monotonic `liveFloor` eviction shortcut.
2. On the 262,144-key head-to-head traces over 5 alternated rounds (200,000 innocent probes, 105,000 offender probes), heavy 8x wrong denials fall **121×** from `98.983%` (`[98.938%, 99.026%]`) to **`0.819%` (`[0.780%, 0.859%]`)**, wholly below the 1.00% target, with `0` false allows, `0` unflagged `Upper < true` answers, and peak memory of `31.342 B/k` (`31.930 B/k` with `Hot` allocated, ≤ `32.0 B/k`).
3. Heavy 4x wrong denials drop from `0.272%` to `0.015%`, heavy 2x from `0.086%` to `0.000%`, heavy 16x from `99.877%` to `13.985%`, and light 16x stays at `0.000%`; in paired 5-round speed runs `agy/flood` beats baseline by `1.546x` / `1.460x` on heavy 4x (`t1` / `t12`) and `1.794x` / `1.671x` on heavy 8x (`t1` / `t12`) — **caveat:** external WSL load overlapped rounds 2–5 of `p4-morph1c.jsonl` (against the clean earlier `p4-h4h8.jsonl` baseline medians, heavy 4x `t12` is `0.940x`, while heavy 4x `t1` is `1.347x` and heavy 8x is `1.649x` / `1.282x`).
4. **What failed or regressed:** offenders lose their exact `Count` at 8x (`20.000` error, info-theoretically unavoidable inside ~10.5 B/k) **and** at 4x (`19.900` vs baseline's `0.060`), `38/200` offenders drop exact count at 3x (`attacks.txt`), returning keys (`mult=2`, 3x total distinct keys) show `119/500` unflagged `Upper < 22`, sustained multi-horizon floods (M6) still climb to `25.40%` at 2.5H, `heavy1x` `t1` dips to `0.957x`, and `TestConformance/overflow` (8 ops) and `TestSnapshotV2` (v3 → v4) intentionally change.
5. Phase 6 verified `cert`, `empty`, and `morph1c` and caught a real `certPal*` expiry bug in `TestFuzzUpper 3e8` (fixed by caching `certClean` only; post-fix `TestFuzzUpper 3e8` and `TestFuzzConcurrent` 2m plain/`tags=8` all pass), while no-flood `lrab.sh` remains unrun because external `~/lab-tp` jobs kept WSL at load 17.

---

## Baseline vs Final Results

Commits:
- Baseline: `2743307` (`~/agy-flood/h2h-base`)
- Final code tree: `cae4e76` on `agy/flood` (identical `go/` tree to `agy-arm/morph1c` `f9295e7`, `~/agy-flood/h2h-morph1c`)
- Prior 2-choice integration arm (for ablation & root-cause history): `agy-arm/combo` (`90eebe3`, `~/agy-flood/h2h-combo3`)

### Head-to-Head Flood Accuracy (5 alternated rounds, `N = 262,144`, `S = 308,408`, `L = 20`)

Source logs: `~/agy-flood/logs/p4-morph1c.jsonl`, `~/agy-flood/logs/p4-morph1c-acc.txt`.

| Flood | Arm | Innocent False-Deny (Wilson 95% CI) | False Allow | `upperlow` | `c0` err (true 20) | `c1` err (true `w`) | Peak `Bytes()` (`B/k`, no Hot) |
|---|---|---|---|---|---|---|---|
| `heavy1x` | `base` | `4/200000` (`0.002%` `[0.001, 0.005]`) | `0/105000` | `0` | `0.0000` | `0.0006` | `8,139,136` (`31.0483`) |
| `heavy1x` | `morph1c` | **`0/200000` (`0.000%` `[0.000, 0.002]`)** | `0/105000` | `0` | `0.0000` | `0.0000` | `8,216,112` (`31.3420`) |
| `heavy2x` | `base` | `172/200000` (`0.086%` `[0.074, 0.100]`) | `0/105000` | `0` | `0.0258` | `0.0130` | `8,139,136` (`31.0483`) |
| `heavy2x` | `morph1c` | **`0/200000` (`0.000%` `[0.000, 0.002]`)** | `0/105000` | `0` | `0.0000` | `0.0000` | `8,216,112` (`31.3420`) |
| `heavy4x` | `base` | `544/200000` (`0.272%` `[0.250, 0.296]`) | `0/105000` | `0` | `0.0596` | `0.0406` | `8,139,136` (`31.0483`) |
| `heavy4x` | `morph1c` | **`29/200000` (`0.015%` `[0.010, 0.021]`)** | `0/105000` | `0` | **`19.9000`** | `15.3468` | `8,216,112` (`31.3420`) |
| `heavy8x` | `base` | `197965/200000` (`98.983%` `[98.938, 99.026]`) | `0/105000` | `0` | `19.9440` | `9.8158` | `8,139,136` (`31.0483`) |
| `heavy8x` | `morph1c` | **`1637/200000` (`0.819%` `[0.780, 0.859]`)** | `0/105000` | `0` | **`20.0000`** | `18.2057` | `8,216,112` (`31.3420`) |
| `heavy16x` | `base` | `199754/200000` (`99.877%` `[99.861, 99.891]`) | `0/105000` | `0` | `19.9518` | `15.4326` | `8,139,136` (`31.0483`) |
| `heavy16x` | `morph1c` | **`27970/200000` (`13.985%` `[13.834, 14.138]`)** | `0/105000` | `0` | `20.0000` | `19.6087` | `8,216,112` (`31.3420`) |
| `light16x` | `base` | `0/300000` (`0.000%` `[0.000, 0.001]`) | `0/5000` | `0` | `0.0000` | `0.9366` | `5,397,760` (`20.5908`) |
| `light16x` | `morph1c` | `0/300000` (`0.000%` `[0.000, 0.001]`) | `0/5000` | `0` | `0.0000` | `0.9367` | `5,397,760` (`20.5908`) |

With `Hot` allocated (`w = 50` or `100` flood), `Bytes()` adds `154,240 B` (`0.5884 B/k`), giving `8,370,352 B` (**`31.9303 B/k`** ≤ `32.0 B/k`). Uncounted fixed per-filter/per-ghost shard arrays add `emptyShards` (`4,096 B`) + `bloomIn` (`4,096 B`) = `8,192 B` (`0.0312 B/k`, total `31.9616 B/k` with `Hot`, still `< 32.0 B/k`). Steady-state (no spill) remains `18.8 B/k` (`≤ 20.0 B/k`).

### Head-to-Head Flood Speed (5 alternated rounds, median `[min, max]`)

Source log: `~/agy-flood/logs/p4-morph1c.jsonl` (paired alternated order; **note:** external `~/lab-tp` jobs resumed on WSL during the later rounds of this run, increasing variance and lowering `base` medians relative to the earlier quiet `p4-h4h8.jsonl` run; both comparisons are shown honestly below).

| Flood | Pass | `base` (`p4-morph1c`) | `morph1c` (`p4-morph1c`) | Paired Ratio (Wins) | Ratio vs Clean `p4-h4h8` `base` |
|---|---|---|---|---|---|
| `heavy4x` | `t1` | `3.511` `[2.732, 3.977]` | `5.428` `[4.271, 5.949]` | **`1.546x` (5/5)** | `1.347x` (vs `4.031`) |
| `heavy4x` | `t12` | `15.472` `[11.269, 26.327]` | `22.592` `[10.284, 37.075]` | **`1.460x` (4/5)** | **`0.940x`** (vs `24.046`; r1 `28.04 vs 26.33 = 1.065x`) |
| `heavy4x` | `lat1` | `2.834` (`p99.9` `5984 ns`) | `4.014` (`p99.9` `4745 ns`) | `1.416x` (5/5) | — |
| `heavy4x` | `lat12` | `17.556` (`p99.9` `15559 ns`) | `22.928` (`p99.9` `27358 ns`) | `1.306x` (4/5) | — |
| `heavy8x` | `t1` | `3.382` `[3.055, 3.621]` | `6.065` `[5.321, 6.559]` | **`1.794x` (5/5)** | `1.649x` (vs `3.678`) |
| `heavy8x` | `t12` | `17.848` `[12.988, 20.336]` | `29.829` `[21.548, 37.350]` | **`1.671x` (5/5)** | `1.282x` (vs `23.272`) |
| `heavy8x` | `lat1` | `2.816` (`p99.9` `4873 ns`) | `4.298` (`p99.9` `3505 ns`) | `1.526x` (5/5) | — |
| `heavy8x` | `lat12` | `17.768` (`p99.9` `23596 ns`) | `25.374` (`p99.9` `18295 ns`) | `1.428x` (4/5) | — |
| `heavy1x` | `t1` | `5.506` `[5.146, 5.689]` | `5.270` `[4.661, 5.501]` | **`0.957x` (1/5)** | — |
| `heavy1x` | `t12` | `29.261` `[25.327, 34.444]` | `28.612` `[18.124, 36.468]` | `0.978x` (3/5) | — |
| `heavy2x` | `t1` | `4.337` `[3.846, 4.675]` | `5.378` `[4.612, 5.930]` | `1.240x` (5/5) | — |
| `heavy2x` | `t12` | `19.388` `[16.701, 28.132]` | `19.951` `[17.681, 36.426]` | `1.029x` (3/5) | — |
| `heavy16x` | `t1` | `2.962` `[2.808, 3.072]` | `6.064` `[5.682, 6.600]` | `2.047x` (5/5) | — |
| `heavy16x` | `t12` | `16.000` `[12.626, 21.499]` | `29.349` `[16.675, 34.962]` | `1.834x` (5/5) | — |
| `light16x` | `t1` | `0.569` `[0.474, 0.624]` | `1.077` `[0.947, 1.346]` | `1.892x` (5/5) | — |
| `light16x` | `t12` | `1.489` `[0.825, 2.872]` | `2.219` `[1.326, 3.625]` | `1.490x` (3/5) | — |

### Clean Ablation (`p4-h4h8.jsonl`, 5 rotated rounds on idle host)

| Arm | `heavy4x` fd | `heavy8x` fd | `heavy4x` `t1` / `t12` | `heavy8x` `t1` / `t12` | `lat12` `p99.9` (4x / 8x) |
|---|---|---|---|---|---|
| `base` (`2743307`) | `0.278%` | `98.995%` | `4.031` / `24.046` | `3.678` / `23.272` | `11.6` / `10.8 µs` |
| `empty` (`27f991e`) | `0.290%` | `98.986%` | `4.351` (`1.080x`) / `25.547` (`1.062x`) | `4.015` (`1.092x`) / `25.460` (`1.094x`) | `26.3` / `8.1 µs` |
| `cert` (`2310c6e`) | `0.282%` | `99.016%` | `5.177` (`1.284x`) / `29.117` (`1.211x`) | `4.329` (`1.177x`) / `22.723` (`0.976x`) | `13.5` / `32.8 µs` |
| `morph256` (`e5b5d60`) | `0.042%` | `0.882%` | `1.415` (`0.351x`) / `8.142` (`0.339x`) | `2.182` (`0.593x`) / `11.049` (`0.475x`) | `64.3` / `24.6 µs` |
| `combo3` (`90eebe3`, 2-choice) | `0.051%` | `0.831%` | `4.744` (`1.177x`) / `17.312` (`0.720x`) | `5.715` (`1.554x`) / `24.699` (`1.061x`) | `132.7` / `60.2 µs` |

Root cause of `combo3`'s `heavy4x t12` regression (`0.720x`, `p99.9 = 132.7 µs`): instrumented probe (`probe-t12.sh`) measured `morphs=2, maxUs=107,463.7 µs, maxQ=186,001, msRetry=379,854` on `heavy4x` and `maxUs=103,237.5 µs, maxQ=187,439` on `heavy8x` — a single cascading `disp=1` re-homing avalanche holding `morphSeq` odd for **107.5 ms**. Switching to 1-choice aligned 32-bit `MorphGhost` (`morph1c`) removed the cascade, `morphMu`, `morphSeq`, `ver[64]`, and 401 lines of code.

### Adversarial & Generalization Matrix (`TestMorphAdversarialMatrix`, `~/agy-flood/logs/morph1c-adv-matrix.log`)

- **Weights & limits at 8x** (0 false allows, 0 `Degraded` everywhere, `Bytes/N = 31.35` no Hot / `31.94` with Hot):
  - `w=4`: `L=5/20/100` → `0.00% / 0.00% / 0.00%`
  - `w=8`: `L=5/20/100` → `0.88% / 0.00% / 0.00%`
  - `w=21`: `L=5/20/100` → `0.82% / 0.94% / 0.00%`
  - `w=50`: `L=5/20/100` → `0.68% / 0.92% / 0.82%`
  - `w=100`: `L=5/20/100` → `1.20% / 0.88% / 0.66%`
- **Short windows after flood:** `t=31s win=1s`: `0.00%`; `5s/15s/30s/60s`: `0.80% / 0.98% / 0.86% / 0.82%`; `t=90.001s win=60s`: `0.00%`.
- **Multi-seed 8x (5 seeds, `capN=4096`):** `0.740%, 1.060%, 0.860%, 0.920%, 0.940%` (mean `0.904%`).
- **Mixed-weight floods (M5):** `1x_w100 + 7x_w4`: `0.78%` (`L=20`), `0.68%` (`L=100`); `0.1x_w21 + 8x_w4 L=20`: `0.00%`.
- **Returning keys (M4, `2×11 = 22, L = 20`, `capN=4096`):** `mult=2` (`3x` total distinct keys: 4,818 returning + 9,636 filler): **`119/500`** unflagged `Upper < 22` (`floored=4160`); `mult=6`: **`500/500`** (`floored=10688`).
- **Sustained multi-horizon flood (M6, `4x/slice` over 2.5H):** `0.00%` (slice 0) → `0.94%` (slice 1) → `4.56%` (slice 2) → `13.38%` (slice 3) → `25.40%` (slice 4).

### No-Flood Benchmarks (`verify/lrab.sh`)

**Not run (blocked by host quiet gate):** external `~/lab-tp` Rust stress suites and Go tests held WSL at load average `10–18` throughout the final window, so running `lrab.sh` would have produced invalid timings. Exact command to run once the host is idle (in a WSL clone `~/agy-flood/clone`):

```bash
NULL=1 METRIC=cycles/op verify/lrab.sh 'CheckAndTouchHit$|CheckAndTouchHitHot$|CheckAndTouchHitCached$|CheckAndTouchRepeatCached$|TouchAndCount$|VelocityCount$|ContainsAbsent$|InsertSteady$|MissInsert$|InsertSaturated$|Parallel$|Batch$' 6 2 2743307 agy/flood
```

---

## Mechanisms

### 1. `empty` (`9dde8db`, `agy-arm/empty` `27f991e`)
- **How it works:** Maintains a 64-shard count (`emptyShards[64]`) of `w0 == 0` slots, a 64-bit `emptyMask` (`bit b` set iff shard `b` may have an empty slot), and a monotonic lower bound `liveFloor` on the oldest live `lastTouch` (`MaxTick` when empty). When `mode == claimFull && emptyMask == 0 && now <= liveFloor + horizon`, `claimAtCert` skips scanning/cuckoo search and moves straight to eviction.
- **Correctness & concurrency:** Every clear of an `emptyMask` bit and every `incEmpty` holds `emptyMu` across re-checking `emptyShards[b] == 0`, preventing lost-set races with concurrent `decEmpty`. Audited all `words[` write sites (`install`, `abandon` unconditionally, `sweepLine` with rollback on CAS failure, `Resize.move`, `ReadFrom` via `emptyInit`). Guard mutation removing `incEmpty` in `abandon` fails `TestEmptyMaskMatchesTable`.
- **Closest prior work:** Approximate free-slot bitmaps / occupancy hints in concurrent hash tables; we found no prior use of a monotonic `liveFloor` paired with a shard-exact empty mask to short-circuit bounded cuckoo search on a temporal filter.
- **Own gain (5r clean):** `heavy4x` `1.080x` / `1.062x`, `heavy8x` `1.092x` / `1.094x`, `light16x` ~`1.89x`.
- **Weak points:** Adds 4,352 B of uncounted fields inside `Filter` (`0.016 B/k` at `N=262,144`). `liveFloor` only advances monotonically and never shrinks when an old key expires until `ReadFrom` recomputes it (still sound: it is a lower bound).

### 2. `cert` (`e9e95b0`, `agy-arm/cert` `2310c6e`)
- **How it works:** Adds a lazy 2-bit-per-slot side table `g.cert` (`0.294 B/k` at 85% load). When `miss` installs a slot with `src == 0` and no stale stash entry left behind (`!staleLeft`), it records `certClean` if `ghost.estimate` found no live entry or Bloom hit; slots with a live hit stay `certUnknown` and fall back to `ghost.estimate` (Phase 6 fixed a stale-expiry bug in the earlier `certPal0`/`certPal1` palette cache where an install-time Bloom `maxCnt` persisted after the bucket expired). Non-`ConstantTime` `TouchAt` hits skip `ghost.estimate` via `addSketchCert`. Also isolates `g.until` and `g.floored` on separate cache lines and uses single-write `install`.
- **Correctness & concurrency:** `addSketchCert` brackets `(w0a, w1a, cert)` with `m.done.Load()` before and `m.begun.Load() != b` after on the slot's tag stripe, eliminating same-tick ABA swaps. `tableGet`/`recall` return `staleLeft` (including the `stashUntil` bypass) so `miss` never certifies a slot while an expired stash entry remained. Guard mutations removing `m.done`/`m.begun` and `staleLeft` fail `TestCertNoSameTickABA` and `TestCertLaggingTableGetSafe` respectively. Does **not** break `TestConformance` (`cert-regression.log: PASS conformance`).
- **Closest prior work:** Negative-lookup caches / Bloom-skip certificates on main-table entries; we found no prior use of a 2-bit palette-encoded overflow certificate bracketed by tag-stripe move counters for a lock-free temporal filter.
- **Own gain (5r clean):** `heavy4x` `1.284x` / `1.211x`, `heavy8x` `1.177x` / `0.976x`.
- **Weak points:** Adds `77,104 B` (`0.294 B/k`) when the overflow table allocates. Only skips `ghost.estimate` for `window >= horizon` when `certPal*` is used (`window < horizon` falls back to `ghost.estimate`).

### 3. `morph1c` (`cae4e76`, `agy-arm/morph1c` `f9295e7`)
- **How it works:** Replaces the 64-byte 2-choice 3-floor ghost table with 256-byte (`32 × uint64`) 1-choice exact-to-Bloom buckets (`nb = 10,708` at `N = 262,144`, `2,741,248 B` = `10.457 B/k`). Every key maps to one home bucket `b0` and a non-zero 23-bit `fp`. Exact mode (`word0` bit 0 = 0) holds 63 aligned 32-bit entries (`fp:23 | cnt:7 | sl:2`: 1 in `word0` bits `32..63`, 2 per word in `words[1..31]`, exact up to 127). When all 63 slots hold live entries, the bucket morphs independently in place under `bMu[b0&63]` into a 2,036-bit Bloom filter (bits `12..2047`, `k = 6` positions hashed via `bits.Mul64` on `fp`) with header bits in `word0` bits `0..11` (`mode:1 | sat:1 | lastSlice:2 | maxCnt:7 | reset:1`). Bloom matches add `maxCnt` to `Upper` only (no fake `Count`, `Seen`, or `Degraded`).
- **Correctness & concurrency:** Because every exact entry lies wholly inside one aligned `uint64` word, there is no cross-word tearing, no `ver[64]` seqlock, no `morphMu`, no `morphSeq`, and no cascading re-homing. Morph sets `ghHdrReset` (bit 11) in `word0` before overwriting `words[1..31]` and publishes `bloom[0]` (`mode = 1, reset = 0`) last. Steady-state Bloom adds are lock-free/wait-free (CAS header first, then conditional `atomic.OrUint64` on the `k` bits), draining via `bloomIn[64]` + `resetting` before `advance` resets expired Bloom buckets under odd `advSeq`.
  - **TLA+ verification (`go/verify/tla/MorphGhost.tla`, `~/agy-flood/logs/morph1c-tla.log`):** `Variant="ok"` passes (306 states, 173 distinct, 0 errors); `noMorphBracket` violates `UpperNotLow`; `noReloadW0` violates `UpperNotLow`; `noBloomIn` violates `NoZombieBit`.
  - **Guard mutation (`~/agy-flood/logs/morph1c-guard-mutation.log`):** omitting `ghHdrReset` before writing `bloom[1..31]` fails `TestGhostFloorRace` (`50` low reads in `6.4M`).
  - **Epoch race (`TestGhostEpochRace`):** passes (`493,936` stops, `117,686` across an epoch move).
- **Closest prior work:** Adaptive/hybrid exact-to-sketch containers (e.g., adaptive cuckoo/Bloom bucket conversions, heavy-keeper/Elastic Sketch separation, split-block Bloom filters); we found no prior use of a fixed-byte 1-choice bucket with aligned 32-bit exact entries that morphs in place into a single 2,036-bit `maxCnt`-header Bloom filter using a transient header reset bit for lock-free concurrent readers.
- **Weak points:** Loses per-key exact counts once a bucket morphs (~`3x` slots in 1-choice 63-slot buckets); `ReturningKeysM4` (`Upper < 22` unflagged for keys spilled twice into the same morphed bucket); sustained multi-horizon floods (M6) saturate the Bloom filter; breaks `TestConformance/overflow` (8 ops) and v2 snapshot compatibility (`snapVersion = 4`).

---

## Debates Summary

### Phase 1–2 (Design Selection)
Proposed (10 ideas across 5 independent agents) and attacked by 3 independent attackers:
- **Rejected:**
  - `Seal+Bloom` (Ribbon+Bloom): ~21.6 MB scratch, ms pauses, 33.5% false-deny at 16x.
  - `SFBB` (folded `488 → 244+244` + `esc`): 13.1% FPR explodes `esc` 4.6×; 1-choice Mode 0 folds 21.6% at 4x.
  - `eG-CQF`: cannot fit counts in 7.3 b/key; 20–924 line cluster tail; breaks `ConstantTime`.
  - `WSB` (staged 2-choice Bloom): 3.9–7.6% FPR floor at 8x (fails `≤ 1%`).
  - `g.summary`: `31.87 B/k` (`32.46 B/k` with `Hot`, exceeds `32.0 B/k`).
  - `ghGroup` epoch sharding: epoch written only once per 30s; kept only `until`/`floored` cache-line isolation + `sat` guard.
  - P10 lock-decoupled eviction / coalescing / single-CAS `word0`: introduced bugs in `placeSet`, hot `hotAdd` drop, phantom `Floored()`, and overlapped excluded speed-lab items.
- **Selected for build:** `MorphGhost` (first 128 B 16b fp, then 256 B 18b fp after sim discovered hashing 14b `fp` adds +0.305% FP at 8x; then refined to 1-choice 256 B 23b fp after profiling exposed `combo3`'s 107.5 ms `morphSeq` avalanche), `cert`, and `empty`.

### Phase 5 (Final Debate)
The Do-Nothing Advocate argued to keep `2743307` unchanged (3x–4x count regression, M4 `119/500`, M6 `25.40%`, `+3066/-616` diff, `TestConformance/overflow` & `TestSnapshotV2` breaks, unported C++/Rust, `heavy1x t1 0.957x`, noisy `heavy4x t12`). The Judge voted to keep **`morph1c` + `cert` + `empty`** on `agy/flood` for outside review (correcting one factual error: `cert` alone passed `TestConformance`; only `MorphGhost` changes `TestConformance/overflow` and bumps snapshot v3 → v4).

**Strongest objection still standing (verbatim from Judge):**
> "`morph1c` trades 3x–4x offender count fidelity for false-deny suppression: 4x count error rises 0.060->19.900 (99.5% lost), 3x drops 38/200 offenders to low count and leaves 119/500 returning keys at unflagged `Upper<22` (`mult=2`), sustained M6 floods still reach 25.40%, `heavy1x` t1 dips to 0.957x (`lrab.sh` unmeasured), and `+3066/-616` Go lines across 23 files, snapshot v3->v4, `TestConformance/overflow` changes, and unbuilt C++/Rust ports impose high complexity and porting cost."

---

## Changed Expected Outputs (Line by Line)

`go/verify/expected/` was **not** modified. Expected differences against `2743307`:

1. **`TestConformance/overflow` (8 ops differ):** Bloom hits return `Upper` only (no `Count`/`Seen`/`Degraded`), and 1-choice bucket layout changes which keys collide/morph in the synthetic overflow test. First 5 differing ops:
   - `op 123 (mid:123, t=530)`: want `{Seen:true Count:2 Upper:2 Saturated:false Restored:false Degraded:true}`, got `{Seen:false Count:1 Upper:1 Saturated:false Restored:false Degraded:false}`
   - `op 315 (mid:123, t=1360)`: want `Count:4 Upper:4`, got `Count:2 Upper:2`
   - `op 405 (mid:21, t=1834)`: want `Count:5 Upper:5`, got `Count:3 Upper:3`
   - `op 507 (mid:123, t=2316)`: want `Count:6 Upper:6`, got `Count:3 Upper:3`
   - `op 597 (mid:21, t=2733)`: want `Count:7 Upper:7`, got `Count:4 Upper:4`
   - (8 ops differ in total.)
2. **`TestSnapshotV2`:** Refuses legacy v2 snapshots with `temporalfilter: snapshot: version 2, want 4 (legacy ghost table snapshots are incompatible with MorphGhost)`.
3. **`attacks.txt` (lines 16–21, `sketch true` heavy floods):**
   - `1x`: `Seen 0.01% → 0.00%`, `denied 0.0% → 0.0%`
   - `2x`: `Degraded 0.1% → 0.0%`, `Seen 0.12% → 0.00%`, `denied 0.1% → 0.0%`
   - `3x`: `Count low 0/200 → 38/200`, `Degraded 0.2% → 0.0%`, `Seen 0.17% → 0.00%`, `denied 0.2% → 0.0%`
   - `4x`: `Count low 0/200 → 199/200`, `Degraded 0.3% → 0.0%`, `Seen 0.29% → 0.00%`, `mean Upper 0.1 → 0.0`, `denied 0.3% → 0.0%`
   - `8x`: `Count low 199/200 → 200/200`, `Degraded 0.2% → 0.0%`, `Seen 0.25% → 0.00%`, `mean Upper 37.7 → 0.2`, `denied 99.0% → 0.9%`
   - `16x`: `Count low 197/200 → 200/200`, `Degraded 0.3% → 0.0%`, `Seen 0.34% → 0.00%`, `mean Upper 40.6 → 2.9`, `denied 99.8% → 14.0%`
4. **`flood-sizing.txt`:** `B/key` rises `+0.3` (for `cert`), `Degraded` drops to `0.00%`, and `turned away` collapses at 6x/8x/16x (e.g., `two /1.75 f3 s/16`: `6x 96.33% → 0.17%`, `8x 98.83% → 0.60%`, `16x 99.85% → 12.54%`; `two /1.8 f3 s/32`: `6x 96.42% → 0.14%`, `8x 99.08% → 0.90%`, `16x 99.88% → 14.11%`). Full diff: `~/agy-flood/final/go/verify-report/regression/flood-sizing.diff`.
5. **`sketch-experiments.txt` & `answer-digest.txt`:** Full diffs saved under `~/agy-flood/final/go/verify-report/regression/{sketch-experiments,answer-digest}.diff` (`cert` + `MorphGhost` change `end` bytes and overflow-live cell digests).

---

## Phase 6 Verification (`agy/flood`)

### Pre-fix tree (`cae4e76`, logs `final-*.log`)
- **`./test.sh sanity`:** `build`, `vet`, `gofmt`, `smoke`, `constant-time`, `background` **PASS**; `unit` / `no-cas2` / `conformance` fail only on expected `TestConformance/overflow` (8 ops) and `TestSnapshotV2`.
- **`./test.sh regression`:** `regress`, `exact`, `placement`, `register-experiment`, `velocity-bound`, `velocity-information`, `rates` **PASS**; expected diffs in `attacks`, `sketch-experiments`, `flood-sizing`, `answer-digest`.
- **`-race` (plain, `TF_CT=1`, `TF_BG=1`, `TF_NOCAS2=1`):** **ALL PASS** (`257.9s`, `340.6s`, `379.3s`, `271.5s`).
- **`./test.sh stress`:** `racy-regressions` (`309s`), `soak` (`62s`), `soak-race` (`22s`), `soak-background` (`61s`), `soak-background-tags` (`61s`) **ALL PASS**. `race-full` (`1451s`): **0 data races** (failed only `TestConformance/overflow` and `TestSnapshotV2`).
- **`TestFuzzConcurrent` 10m plain:** **PASS** (`922,206,385` ops, `239,099,977` answers checked).
- **Bugs caught by Phase 6 fuzzing:**
  1. **`certPal*` stale `Upper` after bucket expiry/change (real bug):** caused all `137/137` failures in `stress/fuzz.txt`, `45/45` in `TestFuzzUpper 3e8`, `39/40` in `cfuzz-tags8`, and `17/19` in `stress/fuzz-concurrent-tags` (`Upper > events`, typically `(the overflow's 0)`). **Fixed** by caching `certClean` only (`cuckoo.go`, `touch.go`, `cert_test.go` with new expiry regression test).
  2. **`fuzz_test.go:302` (`high()`) false positive during exact→Bloom morph:** after the `certClean` fix, `TestFuzzUpper 3e8` (`342,511,382` ops) had `0` `Upper > events` failures and 2 `Seen with no event` lines (`case 165`, `case 190`), both with `r.Degraded=true` and `ghost={Seen:false Count:0 Upper:2}` where `Touch`'s own eviction morphed the bucket from exact to Bloom before `high()` called `g.estimate`. Tightened `fuzz_test.go:302` to exempt `r.Seen && !s.Seen` only when `r.Degraded && f.floorLive(h, window, now)`.
  3. **3 pre-fix `not Seen` lines in concurrent fuzz (`case 649`, `case 747` with `ghost.Saturated=true, bg=true`; `case 522` with `Stash:-1, Overflow:0, bg=false` under `TF_CFUZZ_TAGS=8`):** did not reproduce post-fix in 2m plain or `tags=8` concurrent fuzz; flag for reviewer follow-up with a longer 10m `TF_CFUZZ_TAGS=8` run.

### Post-fix tree (`agy/flood` tip, logs `final-*-v3.log`)
- **`TestCert*` (incl. expiry regression):** **PASS** (`0.054s`).
- **`TestFuzzUpper 3e8`:** **PASS** (`62.82s`, `334,499,651` ops, `86,857,486` answers checked).
- **`TestFuzzConcurrent` 2m plain:** **PASS** (`120.96s`, `164,705,926` ops, `42,715,253` answers checked).
- **`TestFuzzConcurrent` 2m `TF_CFUZZ_TAGS=8`:** **PASS** (`120.41s`, `174,423,217` ops, `45,241,721` answers checked).
- **Caveat:** `TestFuzzConcurrent` post-fix ran for `2m` (not `10m`); `stress` and `-race` modes were not re-run end-to-end after the 14-line `certClean`-only edit (which only removes code paths from `cuckoo.go`/`touch.go`). Full post-fix `10m` `cfuzz` and `verify/lrab.sh` are left for the reviewer on an idle host.

---

## Reproduction Commands & Logs

All raw logs live in `~/agy-flood/logs/` on WSL:
- `base-sanity.log`, `base-regression.log`, `base-floods.jsonl`, `base-h{4,8}.prof` (`2743307`)
- `p4-h4h8.jsonl`, `p4-h4h8-acc.txt` (5-round rotated ablation: `base`, `empty`, `cert`, `morph256`, `combo3`)
- `p4-morph1c.jsonl`, `p4-morph1c-acc.txt` (5-round alternated `base` vs `morph1c` on all 6 floods)
- `morph1c-tla.log`, `morphghost-tla.log`, `guard-mutations.log`, `morph1c-guard-mutation.log`
- `morph1c-adv-matrix.log`, `morph1c-sanity.log`, `morph1c-regression.log`, `morph1c-race2.log`
- `combo3-h4-t12.prof`, `combo3-h8-t12.prof`, `combo3-h4-t1.prof`
- `final-phase6.log`, `final-sanity.log`, `final-regression.log`, `final-stress.log`, `final-race-{plain,ct,bg,nocas2}.log`, `final-cfuzz-{plain,tags8}.log`, `final-fuzzupper.log`

Reproduce `h2h` on `morph1c`:
```bash
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/.cargo/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin
export GOTOOLCHAIN=local GOFLAGS=-buildvcs=false CGO_ENABLED=0
cd ~/agy-flood/final/go
go build -o ~/agy-flood/h2h-morph1c ./cmd/h2h
~/agy-flood/h2h-morph1c run -trace ~/agy-flood/traces/heavy8x.trace -pass acc -round 1 -answers /tmp/a.bin
~/agy-flood/h2h-morph1c falsedeny -trace ~/agy-flood/traces/heavy8x.trace -answers /tmp/a.bin
```

---

## C++ and Rust Porting Checklist (Not Ported Here)

1. **`empty`:** Add `emptyMask` (`u64`), `liveFloor` (`u64`), `emptyMu` (mutex), `emptyShards[64]` (`i64`, cache-line padded); hook `decEmpty` in `install` (when `w0 == 0`) and `sweepLine` rollback, `incEmpty` in `abandon` and `sweepLine`, `emptyInitZero` in `New`, `emptyInit` in `ReadFrom`, `recordLive` in `install`/`touch`; guard `claimAtCert` fast eviction.
2. **`cert`:** Add `g.cert` (`(slots+31)/32` `u64` atomics) and `g.floorPal[2]` (`u64` atomics); pad `g.until` and `g.floored` onto separate cache lines; return `staleLeft` from `tableGet`/`recall` (including `stashUntil` bypass); add `addSketchCert` with `m.done`/`m.begun` bracket; thread `mineCert` through `miss` → `claimAtCert` → `install` (single-write `install`, rollback `cert` on CAS failure); reset `cert` to `certUnknown` in `Merge` when updating an existing slot.
3. **`morph1c`:** Replace 64 B ghost table with 256 B (`32 × u64`) 1-choice exact-to-Bloom buckets (`fp:23 | cnt:7 | sl:2`, 63 exact slots, 2,036-bit `k=6` Bloom filter, header in `word0` bits `0..11`, transient `ghHdrReset` bit 11); implement `addExact` (single-shard `bMu[b0&63]`, `ghHdrReset` bracket on morph, words `1..31` before word `0`), wait-free `addBloom` (`bloomIn[64]` + `resetting`), `advance` (`advSeq` odd/even, reset expired Bloom buckets), lock-free `estimate` (2-way SWAR exact scan skipping zero words, reload `word0` last).
4. **Snapshot v4:** Bump `snapVersion` to `4`; serialize `exactBuckets`, `floorPal[2]`, and `cert`; refuse versions 2 and 3.
5. **Conformance & expected files:** Update `TestConformance/overflow` vectors (if accepted), `TestSnapshotV2`, and `verify/expected/{attacks,sketch-experiments,flood-sizing,answer-digest}.txt`.

---

## What Wasn't Tested, Uncertainties, and Where to Look First for a Bug

- **Not tested:** Full `verify/h2h.sh` competitor comparison (~1 hour, Rust `bench/h2h`), C++/Rust ports, `morph1c` with `cert` off or `empty` off separately, sustained floods with `Config.Overflow` larger than default, no-flood `verify/lrab.sh` (blocked by external `~/lab-tp` load), and post-fix 10m `TestFuzzConcurrent` (2m plain & `tags=8` passed post-fix; 10m plain passed pre-fix).
- **Uncertainties:** Clean idle-host `heavy4x t12` ratio (`p4-morph1c.jsonl` had external `~/lab-tp` load on later rounds: `1.460x` paired vs `0.940x` against earlier `p4-h4h8` baseline); exact `heavy1x` no-flood delta pending `lrab.sh`.
- **Where to look first for a bug:**
  1. **Memory ordering in `morph1c` non-x86 (ARM64) ports:** `addExact` writes `ghHdrReset` → `bloom[1..31]` → `bloom[0]`, and `estimate` reads `w0` → `words[1..31]` → `w0End`. Go's `atomic.LoadUint64`/`StoreUint64` are sequentially consistent; C++/Rust must use acquire/release (not relaxed).
  2. **`staleLeft` / `cert` staleness paths:** any new code path that modifies a key's stash or overflow state without clearing `cert` (or sets `cert` when `src != 0` or `staleLeft`) could cause `addSketchCert` to return a stale `certClean`/`certPal*`.
  3. **`emptyMask` invariant on rare `Resize`/`Merge`/rollback paths:** any new write setting `f.words[i] = 0` without calling `incEmpty` under `emptyMu`, or setting `f.words[i]` non-zero without calling `decEmpty`, would skew `emptyShards`.

---

## Draft Repository Record Entries (Placeholder Tags)

- **`FLOOD-1` (Change):** Replace 64 B 2-choice 3-floor overflow table with 256 B 1-choice exact-to-Bloom `MorphGhost` (`fp:23 | cnt:7 | sl:2`, 63 exact entries → 2,036-bit `k=6` Bloom filter), add 2 b/slot ABA-free `cert` + `floorPal[2]`, add 64-shard `emptyMask` + monotonic `liveFloor`, bump snapshot format to v4.
- **`FLOOD-2` (Claim — Accuracy):** On 262,144-key `heavy8x` (5 rounds, 200k innocent probes), strict false-denials drop from `98.983%` `[98.938%, 99.026%]` to `0.819%` `[0.780%, 0.859%]` with `0` false allows and `0` `upperlow` at `31.342 B/k` (`31.930 B/k` with `Hot`).
- **`FLOOD-3` (Claim — Known Limitation):** At `heavy4x` offender count error rises from `0.060` to `19.900`, at `3x` (`attacks.txt`) `38/200` offenders drop exact count, and returning keys (`M4`, `mult=2`) show `119/500` unflagged `Upper < 22`; sustained `M6` floods climb to `25.40%` at 2.5H.
- **`FLOOD-4` (Claim — Concurrency):** 1-choice `MorphGhost` eliminates the 107.5 ms `morphSeq` avalanche observed in 2-choice `combo3`; `MorphGhost.tla` (`ok` 306 states, 0 errors) rejects `noMorphBracket`, `noReloadW0`, and `noBloomIn`.
