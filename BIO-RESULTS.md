# lab/bio-2026-11: mechanisms taken from biology

From f430207. Host: the WSL2 guest of the Ryzen host (12 threads, Go 1.24.7), no
performance counters used here: ns/op read by interleaved rounds is indicative
only; the deterministic readings (answers, counters, lines touched) are the
ones a verdict rests on. Each arm's rule is committed before its reading.

## B1 Scent marks on full lines

**The analogy.** A foraging bumblebee leaves a short-lived scent mark on a
flower it has emptied; other bees skip marked flowers, and the mark fades at
about the rate nectar refills. A cuckoo search is a forager: it loads the
alternate line of each candidate entry to learn, most of the time (a line is
full with probability ~0.66 at 85% load), that it has no room.

**The mechanism.** One byte per line: "these four slots are live until unit
U". Whoever scans a line and finds four live entries (an insert's own two
lines, a search's leaf scan) writes the mark from the oldest last touch it
saw. A search consults the mark before it loads a leaf line and skips the
load while the mark holds; the first-level prefetch skips marked lines too
(they are loaded only if the search has to go deeper). The mark fades by
arithmetic, as slots do: a touch only extends a slot's life, so the mark stays
a lower bound. An install lowers a line's mark when the entry going in expires
earlier (a relocated copy keeps its old last touch); `abandon` and the sweep
clear it. Marks older than 200 units are bulk-cleared, so a byte's unit
(mod 255) can't alias.

A marked leaf still spends search budget, so the search visits the same
entries in the same order and decides the same: single-threaded, every answer
and counter must be identical. Under concurrency a mark can be stale for at
most a horizon (a scan racing an `abandon`); the cost is a usable line
skipped, never an answer: no guarantee depends on a search finding room.

Marks are consulted by searches only: hits, counts and absent-key reads never
read them (E41's lesson). `TF_MARKS=0` leaves them out (the base arm, in the
same binary, so both arms share one code layout).

**Rule (before any reading).**

1. Identity: `tfbench -exact` byte-identical to `verify/expected/exact.txt`
   in both arms; `TestConformance` passes; `go test -short` passes plain,
   `TF_BG=1`, `TF_CT=1`; `go test -race -short` passes.
2. Work: on tfbench's churn stream, the distinct alternate lines a search
   touches (prefetched, scanned or expanded), per search, fall at least 2x at
   load 1.0 (85% slot load). Read also at 1.1 and 1.15.
3. Speed, indicative: `InsertSteady` and `CheckAndTouchMissInsert` at most
   0.95 of the base (median of 8 interleaved rounds); `CheckAndTouchHit`,
   `TouchAndCount`, `ContainsAbsent` and `InsertSaturated` at most 1.03.
4. Memory: reported as read (`Bytes()` per key at design load).

A candidate if 1 and 2 hold and 3 holds; otherwise recorded as read. Not
adopted here in any case: it costs every filter a byte per line, which is the
owner's decision, and its concurrent behaviour has no model.

## B3 A fovea for hot entries (a model)

**The analogy.** A retina spends its acuity where the gaze is: cones are
packed in the fovea, and the eye moves the fovea onto what matters. A hot
entry is where the filter already looks hardest: the heavy keys, the ones a
rate limit exists for. Promotion gives such a key wider counters (range) but
the same 2.5 s unit (acuity), so `Upper` on a window shorter than a few units
still counts a whole unit bucket at the window's edge, and `TouchIfUnder`
admits 30–65% of a limit on 1–5 s windows (paper §4.2).

**The mechanism.** A hot entry keeps its newest 4 units also as 32 sub-unit
buckets (unit/8, 312.5 ms at a 60 s horizon; 16-bit counts, 64 B: a second
line per hot entry). `Upper` for a window whose edge falls inside those units
counts the sub-bucket the edge cuts instead of the unit bucket. Older buckets
and every other key are unchanged.

**The model** (`TestLabFovea`): one hot key offered Poisson traffic for 10
horizons behind three strict limiters (admit while `Upper` < limit): an exact
sliding log, the hot entry as it is, and the foveal entry. Windows 1, 2.5, 5,
10 and 15 s, limits of 20–100 events/s, offered 0.8x, 1.2x and 2x the limit.

**Rule (before any reading).** Worth building if, at the 1 s and 5 s windows:

1. offered 2x the limit, the foveal arm admits at least 0.75 of what the
   exact log admits;
2. offered 0.8x the limit, its false denies (denied while its own admitted
   events were under the limit) are at most half the base arm's;
3. no arm admits past the limit in any window (asserted).

The base arm is read alongside: if it does not land near the paper's 30–65%
the model is not the filter and the reading is void. A model's verdict is
"worth building" at most: the entry's protocol (HotEntry.tla) and the memory
(0.6 B per key more once a hot table exists, or half the entries) are not
read here.

## B1b, B1c Scent marks: wider marking, and marked leaves that cost no budget

Designed after B1's work reading (1.62x at load 1.0, under its 2x; 29% of
lines marked at the end where about half are full), so these rules are
written knowing it.

**B1b** (`TF_MARKS=2`). An insert that finds its primary line full and lands
in its alternate line marks the primary line too (B1 marked an insert's own
lines only when both were full). Same decisions as the base, so:

- answers and counters identical to the base on the three churn streams;
- lines per search at load 1.0 at least 2x fewer than the base.

**B1c** (`TF_MARKS=3`). B1b, and a marked leaf spends no search budget: the
budget caps lines loaded, and a marked leaf loads none. This changes which
searches succeed, so placements differ from the base and from the
conformance vectors: a format-level change, read here only for its size.

- missed 0 and false_seen 0 on the three churn streams;
- evictions at load 1.15 at least 25% under the base's 4,577;
- lines per search no higher than B1b's at any load.
