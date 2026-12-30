# 4. Operations and guarantees

## 4.1 Operations

| Op | What it does | Memory |
|---|---|---|
| `CheckAndTouch(key, W) bool` | CAS `lastTouch` to now, returns `now − lastTouch ≤ W`, counts the event | 1 line on a primary hit |
| `CheckAndTouchBatch(hs, W, now, out)` | Same for many keys, in order, 32 at a time: prefetches every key's primary line so the misses overlap, looks each key up there, prefetches the alternate lines of the keys it didn't find, then touches each key starting from the slot it found | see [7 Evaluation](07-evaluation.md#batches) |
| `VelocityCount(key, W) int` | Reads the buckets as laid out at the register's own unit (no re-bucketing), sums those inside W and interpolates the one W's edge cuts, assuming uniform density; in the newest bucket the event at lastTouch counts whole and only the others are spread, from the bucket's onset [D29] | 1 line |
| `TouchAndCount(key, W)` | Both in one pass | 1 line |
| `TouchAndCountBatch`, `VelocityCountBatch` | Batched like CheckAndTouchBatch (empty batches are allowed) | see [7 Evaluation](07-evaluation.md#batches) |
| `ContainsAt(h, W, now)` | Read-only freshness check | 1 line |
| `Touch(key, W) Result`, `Count(key, W) Result` | TouchAndCount / VelocityCount plus the trust flags below | 1 line |
| `ContinuousDecay()` | Bounded slot reclaimer, paced by the clock (one table pass per horizon, ≤ 4 lines per call; inline on 1/64 of touches, 1 line) | — |
| `TouchIfUnder(key, W, limit) (Result, bool)` | Touches only while the key is under `limit` in W by the strict recipe below (`Upper` below `limit`, not `Saturated`; with the overflow table off, not an unseen key read `Degraded`); conditional touches of one key are serialized by one of 64 stripes, so concurrent callers never admit past the limit [A45]; for a limit of 16 or less, a key refused in doubt is decided by an exact log of its admitted events while nothing else counts for it [A46] | 1 line, a lock and a count before the touch (for a limit of 16 or less, once a buzz table exists, a bit of its bitmap, and the key's block when the bit says it holds an entry) [S84] |
| `Merge(g) error` | Adds g's keys: a key in both gets the two registers re-bucketed to the newer one's unit and summed, the newer register's onset (the earlier of two in one unit), and the newer last touch; a key only g's table holds goes in as a first touch would, with f's own stashed history of it summed in. Both filters quiescent, same `Config`; g's stash, overflow table and buzz entries are not merged (g's keys are decided by their registers until a refusal in doubt gives them an entry; f's entries stay, and one whose key's words the merge changed is dropped at its next conditional touch, A46); ConstantTime, Background and hot entries in use are refused [D24, D26, D29] | a pass over both tables |
| `WriteTo(w)`, `ReadFrom(r)` | Snapshot and restore of a quiescent filter: table, stash, hot entries, overflow table, buzz entries and counters, in seven sections each checked by a CRC32C (version 3; a version 2 snapshot, six sections, still restores); a restore refuses another `Config`, a damaged or truncated stream, and continues the built-in clock's timeline. ConstantTime, Background and the count-min overflow are refused [D27, D29] | the filter's `Bytes()` and 128 B |
| `NewResizable(cfg)`, `Resize(capacity, now)`, `Close` | A filter whose Capacity can change: for a horizon after `Resize` the old filter stays beside the new one, a touch moves a key live in the old table to the new, and reads add the old filter's answer. Hot entries off, calls serialized [D28]; `Close` stops the CoarseClock goroutines of the filters held | both tables for a horizon |

`*At(hash, windowTicks, nowTicks)` variants take a pre-hashed key and a caller-cached clock (`TouchAt`, `CountAt`, `CheckAndTouchAt`, `TouchAndCountAt`, `VelocityCountAt`, `TouchIfUnderAt`). The `*At` methods take a hash from the caller and can't check it: pass them only `Hash`/`HashUint64` values of the same filter.

### Ticks and the 46-bit range

Ticks count from the filter's own start, not an epoch: a slot keeps 46 bits of them (`MaxTick` = 2^46−1: 2.2 years of the built-in clock at 1 µs, 19.5 hours at 1 ns). A later tick ran into the slot's flag and fingerprint bits: a caller passing Unix microseconds got every key back unseen, a rate limit failing open. `New` rejects a `Clock` already past it and a horizon of `MaxTick` ticks, and an insert, a realigning touch and a sweeping decay step panic past it, before taking any lock, so a caller that recovers keeps a usable filter; hits and counts don't check, so their paths stay as measured, and a clock that passes `MaxTick` after its keys went in reads them wrong until the next insert panics [A35]. A restored built-in clock continues the old timeline, the downtime included [D27], so a lineage of snapshots ages toward `MaxTick` whatever its processes' uptime; a restore that would carry it past `MaxTick` is refused before anything is written [A35]. `Ticks` clamps negative durations to 0: a negative window used to wrap to a huge one and report every key as seen.

### Hashing

`Hash` and `HashUint64` are keyed: a random per-filter seed, or SipHash-2-4 under `Config.Key` ([6 Security](06-security.md)). Keyed hashing costs +3 ns per integer key with the seed and +15 ns with SipHash [S26]. `HashUint64s(keys, out)` hashes many integer keys, each `out[i]` equal to `HashUint64(keys[i])` [D25]; under `Config.Key` on a CPU with AVX-512F it runs SipHash on 8 keys at once [S74], for callers that hash a batch before `CheckAndTouchBatch`.

### Counters for operators

`Evictions`, `Relocations`, `Restored`, `Folded`, `Shed`, `Floored`, `Lost`, `Promoted`, `HotRefused`, `Demoted`, `HotInUse`, `Waited`, `Waiting`, `Bytes`; also `Occupancy(now)` and `Slots()`.

### Configuration

| Field | Default | Meaning |
|---|---|---|
| `Capacity` | — | expected number of distinct keys live within `Horizon` |
| `Horizon` | — | the largest window any query may use |
| `Resolution` | 1 µs | the clock tick |
| `Load` | 0.85 | target slot occupancy when `Capacity` keys are live; lower values trade memory for headroom above `Capacity` |
| `Clock` | monotonic time since `New` | returns the current tick; must be monotonic and stay at most `MaxTick` |
| `CoarseClock` | off | the built-in clock becomes a cached value refreshed by one goroutine: an atomic load instead of a clock read (~1.4 vs 30–42 ns [S1]), accurate to `CoarseClock`; `Close` stops it |
| `Key` | a random maphash seed | a 128-bit SipHash-2-4 key: a PRF, the same in every process that uses it |
| `Stash` | one 24 B entry per 16 slots | eviction stash entries; negative: none |
| `Overflow` | 5 units of 16 B per 9 slots | overflow table size; negative: none (dropped histories are then lost) |
| `SpillMin` | 4 | dropped histories with fewer events are shed; 1 or less keeps every history |
| `Hot` | one 64 B entry per 128 slots, at least 16 | hot entries; negative: none |
| `ConstantTime` | off | a pad duration, or `AutoPad` ([3 Design](03-design.md#38-constant-time-mode)) |
| `Background` | off | cuckoo searches off the call path ([3 Design](03-design.md#34-background-placement)) |

## 4.2 Trust flags

`Result` says how far an answer can be trusted, so a rate limiter or abuse check can fail closed:

- **`Seen`**: the key was touched within the window (before this touch). **`Count`** estimates the key's events within the window (including this touch, for `Touch`); it interpolates the one bucket the window's edge cuts, so it can read a little high or low.
- **`Upper`** counts the bucket the window's edge cuts as wholly inside, and the overflow table's floors the key reads, so it is never below the true count unless `Saturated` [A4, A5], with one exception: a key that left more than one history in the same overflow floor can read low by all but its largest ([6 Security](06-security.md#64-what-is-left), "Repeatedly floored keys") [A12]. This needs the overflow table (the default): with `Overflow < 0` a history the stash drops is lost, and a key that comes back afterwards reads low without a flag until the lost events leave the window; `Lost()` is then the only signal [A18, X32].
- **`Saturated`**: the slot's saturated bit is set and a bucket the window reaches holds at least 31 events. Why that is exact: an overflowing bucket holds at least 31 and still covers the overflowing event's time, and bucket counts only grow until they age out. For a hot entry: windows reaching back to the unit it was promoted in, if the register it came from had overflowed. `Count` and `Upper` are then floors.
- **`Restored`**: the key came back from the stash.
- **`Degraded`**: part of the count comes from the overflow table: the key likely had a history the stash dropped (`Folded()` counts them), and the count may be another key's whose fingerprint matches (~0.3% of keys while the table is full) [A7, A14]. With the overflow off, the old table-wide meaning: the key wasn't found and some history was lost within the last horizon (`Lost()`).

The contract (not `Saturated` ⇒ `Upper` ≥ exact) held with 0 exceptions in 261,538 attack and random queries when the flags were introduced; a density heuristic tried first missed 689 of 187,219 [A4, A5]. Today it is fuzzed over 1e10 operations, soaked under concurrency and model-checked ([5 Concurrency](05-concurrency.md), [artifact/reproducing.md](../artifact/reproducing.md)) [A18, A22, A36].

### Using the trust flags

`Touch`, `TouchAt`, `Count` and `CountAt` return a `Result`. A fail-closed rate limit:

```go
r := f.Touch(key, window)
deny := r.Count >= limit ||
	r.Saturated ||               // Count is only a floor
	strict && r.Upper >= limit   // the edge bucket, or a dropped history in the overflow table, could hold the rest
```

Checking and touching in two calls lets concurrent callers of one key all pass the check before any touch lands. `TouchIfUnder` does both under one of 64 stripes, with the strict recipe, so no window ever holds more than `limit` admitted events [A45]. Because `Upper` counts the bucket a window's edge cuts as whole, the register alone admits fewer than `limit` on short windows: 30–65% on 1–5 s windows with the default 2.5 s unit, and it agrees with an exact sliding log on 67–71% of requests on tfbench's velocity workload.

For a limit of 16 or less (`buzzCap`), a refusal is checked for doubt: when the events certainly inside the window (the buckets wholly inside it, and the last touch) are under the limit, the register can't tell, and every false denial is such a refusal. The key then gets a **buzz entry** (in a side table of one per 128 slots, 0.59 B per key, allocated on the first such refusal; a key whose block of 8 holds none reads nothing of it): the slot's two words, and from then on the tick of each event a conditional touch admits for it, the newest 16, in steps of Horizon/32768 (1.8 ms at 60 s). While the key's slot words are bit for bit what the entry's last admission left (the displaced bit aside), every event counted for the key is a logged one, since any other (a plain touch, a promotion, an eviction that sheds the history) changes a word; then, for a window that starts after the log does, the log's count is an upper bound and decides, the overflow table's part of `Upper` added. Anything else drops the entry and the register decides again. A limit of 16 never needs an event the log has dropped. Offered twice their limit, contested keys are admitted 0.988–0.999 of what an exact sliding log admits on 1–60 s windows (0.51–0.83 without), false denials at 0.8x fall from 16–49% of requests to 0.1–3.4%, and no window holds more than the limit, from one goroutine or eight [A46]. It does nothing for a limit over 16, little for a key also touched outside `TouchIfUnder`, and with more contested keys than entries the first come keep them. The velocity workload's 1 s / 5 rule agrees with an exact log on 97.6% of requests (66.8% without): its 2,000 keys contest 1,832 entries, and a key's block is one of its conditional stripe's, so the stripe's lock guards it with no lock of its own; a stripe with more contested keys than ways turns some away (with blocks drawn from the whole table, as the lab's were, 98.0%).

`Degraded` means the key likely has a history the stash dropped: its count partly comes from the overflow table and, about 0.3% of the time while that table is full, from another key whose fingerprint matches. For dedup, treat `r.Seen || (strict && r.Degraded)` as a duplicate. Histories under `SpillMin` (4) events are shed when the stash drops them, so a key seen 1–3 times can read new again after a flood; `SpillMin: 1` keeps them too (dedup then survives floods until the overflow table itself overflows, and inserts into a full table cost ~30% more, S35). With the overflow off (`Overflow < 0`), `Degraded` keeps its old, table-wide meaning: some history was lost within a horizon and this key isn't held; strict callers then add `strict && r.Degraded && !r.Seen` to `deny`. A key whose history was lost and that has come back is held again, so it reads low without `Degraded` until the lost events leave the window: with the overflow off, `Upper` is a bound only while `Lost()` hasn't moved within a horizon (found by the fuzzer, A18).

## 4.3 Guarantees by construction

- **No boundary artifacts in freshness.** `lastTouch` is exact, so `W` is checked to the tick (`TestExactBoundary`).
- **Bounded reclaim work.** Expiry is arithmetic on every access, so answers never depend on the reclaimer. The reclaimer frees at most 4 lines per call (1 when run inline): a property of the code (`decayStep`), not a measured latency distribution.
- **Velocity is gated by exact facts** (`estimate` in `go/register.go`): the count is 0 once `W < now − lastTouch`, and at least 1 otherwise; the newest non-empty bucket's events end at `lastTouch`.
- **Cheap repeated hits.** Hits within one tick skip the word0 CAS, and a full register skips the word1 CAS [D15].
- **No double counting between tiers.** A returning key starts a fresh slot, so table and overflow never count the same event, and overflow answers can't make a key look heavier for eviction [A7].
