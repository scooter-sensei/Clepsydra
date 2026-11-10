# lab/bio3-2026-11: a third set of mechanisms taken from biology

From a3cf1ba. Host: the WSL2 guest of the Ryzen host (12 threads, Go 1.24.7).
Each arm's rule is committed before its reading. The arms of lab/bio-2026-11
(B1 scent marks, B3 a fovea for hot entries) and lab/bio2-2026-11 (B4 spike
timing, B5 larval slots; the postulates B6 a lek for hot entries and B7
growth by segments) are not repeated.

## The structure as an ecosystem: parts not yet matched

lab/bio2's table matched the parts to organisms one by one. This one reads
the table as a habitat that keys compete for, and adds the parts the
earlier table left out.

| Part | What it does | Its counterpart in nature | Where the counterpart does better |
|---|---|---|---|
| primary line, then alternate line | a key's two sites; a read tries the primary first, so a key in its alternate costs a second line | good habitat and marginal habitat | the ideal despotic distribution: dominants hold the good sites and subordinates are pushed to the margin. The filter's search pushes out whoever sits first in slot order (B8) |
| the cuckoo search's choice of whom to move | first movable entry, slot 0 first | a vacancy chain started by whoever is nearest | territorial contests are settled by resource-holding power, not position (B8) |
| a hot entry: a 64 B line in a side table, 1 per 128 slots, first come first served | wide counters for a heavy key, somewhere else | a nurse organ apart from the body (a placenta, a honey stomach shared by the hive) | the cuckoo chick: it grows where it hatched and pushes a nest-mate out; the nest is the resource, not a second site (B9) |
| a register that overflows when every hot entry is taken (`HotRefused`) | the heavy key counts low, flagged | a territory system with more claimants than territories: floaters | where the resource is the nest itself there are no floaters: every chick has a nest-mate to push (B9) |
| the reclaimer: 4 lines a call, 1/64 of touches, paced by the clock | frees expired slots; answers never depend on it | grooming while awake | hibernators rouse on a timer to do the upkeep that can't wait (interbout arousals): a deadline, not a pace (B10, postulate) |
| a snapshot's clock continues the old timeline toward `MaxTick` | a lineage of snapshots ages | the soma ages | the germ line resets its clock: the offspring starts at zero (B11, postulate) |
| the 4-bit epoch beside a 46-bit last touch | says which unit word1 is aligned to between a touch's two CASes | a checkpoint between two steps of the cell cycle | — (redundant at rest, needed in motion) |
| `fp = 0` never stored (a key hashing to it gets 1) | a free word0 is 0 | a reserved codon (stop) | the code has three stop codons and uses them as punctuation: a word0 with `fp = 0` and other bits set matches no lookup, so it can mark a slot that is not an entry (B9 uses it) |

## B8 Despotic placement

**The analogy.** Where habitat differs in quality, animals do not spread
evenly (the ideal free distribution); the dominant ones take the good sites
and push the others to the margin (the ideal despotic distribution,
Fretwell 1972). A key's primary line is the good site: a read finds it
with one line. Its alternate line is the margin: a read loads the primary,
misses, and loads the alternate, a second DRAM miss on a table past the
cache. Who lives at the margin today is decided by slot order: an insert
that finds both lines full moves the first entry it can (slot 0 of the
primary line first), whatever its history. 18.9% of keys sit in their
alternate line [D11], and a key touched a thousand times is as likely to
be one of them as a key touched once.

**The mechanism** (`TF_DESPOT=1`, in `claimAt`). The search tries its
candidates in order of what the move does for reads, instead of slot
order. The candidates are the eight entries of the two full lines, already
loaded; the score reads only their words:

- an entry in its alternate line (displaced bit set) would go *home* by the
  move: the heaviest first;
- then entries at home, which the move would send to the margin: the
  lightest first (fewest events in the horizon, `mass`, as the eviction
  scores them), oldest on ties.

The same order is used at each depth of the iterative deepening for the
first step of a path; deeper steps keep slot order. Nothing else changes:
the same lines are warmed, the same budget is spent, the hand-off and move
counts are untouched. Homing (E6) moved entries home with extra moves on
inserts and hits; this adds no move, it chooses among the moves a search
already makes.

**Readings** (`TestLabDespot`, `TF_LAB=1`; the real filter, deterministic
counts). Two streams at Capacity 200,000, 60 s horizon, 1 ms ticks:

- *churn*: tfbench's stream (`workload.Churn`): a repeat is a key drawn
  uniformly from those born in the last 1.5 horizons, so a key's past says
  nothing of its future;
- *80/20*: the same arrivals, but a fifth of the keys are marked popular
  at birth and a repeat is one of those with probability 0.8.

Read per arm: the share of hits (touches of a key the table holds) that
find it in its alternate line; the share of live keys in their alternate
line at the end; searches, the lines a search scans (budget spent),
relocations, evictions; a digest of every answer (`Seen`, `Count`).

**Rule (before any reading).** Worth timing if:

1. on the 80/20 stream at load 1.00, hits found in the alternate line fall
   to at most half the base's share;
2. on the churn stream at load 1.00, that share is not above the base's
   (at most 1.02 of it);
3. at load 1.00 on both streams the answers' digest equals the base's (no
   eviction there, so placement must not move an answer), and at load 1.15
   evictions, relocations and lines scanned per search are each at most
   1.10 of the base's;
4. no key missed where the base misses none.

If 1–4 hold, a timing reading follows (3 interleaved rounds in one binary,
indicative only on this host): worth building if InsertSteady and
MissInsert read at most 1.05 of the base.

## B9 The cuckoo chick

**The analogy.** A hot entry is an organ kept apart from the body: a
heavy key's counters live in a side table, one 64 B entry per 128 slots,
given to whoever asks first and refused when all are taken. lab/bio2's B6
proposed a contest for them. The bird the table is named after does
neither. A cuckoo chick needs more than its share of the nest, and it
takes it where it is: it pushes a nest-mate over the rim. The nest-mate is
the resource.

**The mechanism.** A key whose register would overflow takes a second
slot *of its own line* as its extension: a free slot, else the lightest
line-mate that is a plain entry, which leaves as a search's step would
move it (to its alternate line, by a path if need be) or, failing that, as
an eviction would (to the stash). The extension holds the high parts of
the seven counters. Its word0 has `fp = 0` with other bits set, which no
key's lookup matches (a key whose hash gives 0 stores 1) and no free slot
reads (a free word0 is 0), so lookups and the false-positive rate are
unchanged; that leaves about 100 bits, 14 more per counter (bucket 0 to
524,287 a unit). A hot key's touch stays in one cache line. A pair is
pinned: searches don't move it; it is given up as a hot entry is (the
rate falls, or the key expires). There is no hot table, and no refusal
while a line has a plain mate: a line holds 4 slots, so a key with a pair
beside it (3 slots) always has a fourth that is plain or free.

**The model** (`TestLabChick`, `TF_LAB=1`). A placement model as lab/bio2's
(`TestLabLarva`): the filter's lines, primary and alternate lines, its
search as written there (iterative deepening to depth 3, the
pressure-scaled budget), eviction of the lightest. Promotion at a 32nd
event in one unit; release when a unit ends with 15 events or fewer in it,
or at expiry (both arms alike). Two arms:

- *table*: a hot table of slots/128 entries, first come first served;
- *chick*: the mechanism above.

Streams (Capacity 200,000, 60 s horizon, 1 ms ticks, 4 horizons):
tfbench's churn at loads 1.00 and 1.15, with

- S0: nothing added (validity);
- S1: 1,000 heavy keys at a time (0.5% of Capacity), each at 20–200
  events/s (log-uniform), living 1–2 horizons and replaced as they end;
- S2: S1 after squatters: twice the hot table's entries in keys at
  14 events/s each, from the start.

Read: the share of the heavy keys' events that arrive while their key has
wide counters or its unit holds 31 or fewer (*counted whole*); promotions,
how each got its second slot (free, mate moved, mate evicted, refused);
evictions and relocations, by who was evicted.

**Rule (before any reading).** Worth building (a model's verdict) if:

0. validity: on S0 the model's evictions are 0 at load 1.00 and within 15%
   of the filter's 4,577 at 1.15, both arms; else void;
1. on S2 the chick arm counts at least 0.99 of the heavy keys' events
   whole. Void if the table arm counts more than 0.50 there (the scenario
   shows no problem);
2. on S1 at load 1.00 the chick arm evicts nothing (as the table arm),
   and of the promotions that must move a mate at most 3% evict it;
3. on S1 at load 1.15 its evictions are at most 1.10 of the table arm's;
4. on S2 at load 1.00 no key that is not a squatter is evicted, and no
   promotion is refused.

Not read: the slot protocol for a pair (two slots changing hands, the
touch's CASes on low and high parts), the sweep and the stash of a pair,
the counters' real widths, speed.

## Postulates, not run

**B10 Arousal: a reclaimer with a deadline.** Paper §8.3: if every line is
provably visited once per horizon, timestamps shrink to 32 bits and 14
bits a slot come free (E48: a 50-bit register, velocity error 0.0779 →
0.0637); the caveat is an idle filter, where a reclaimer paced by calls
stops. A hibernating ground squirrel does not groom, and it does not need
a keeper to wake it either: it rouses on its own timer, does the upkeep,
and goes back. The reclaimer needs no ticker, only a deadline: aliasing
needs a line unvisited for half the timestamp's range (2^31 ms, 24.8
days), so a call that finds the pass older than a quarter of the range
sweeps 64 lines instead of 4, and one that finds it older than three
eighths finishes the pass before it answers. An idle filter pays nothing;
its first call after 9 idle days pays one pass (a few ms per million
lines, the overflow table's sweep stall, E36). After an idle gap longer
than a horizon every entry is dead, so that pass can be a clear. Reading
to take: a clock driven through idle gaps of every length, the oldest
unvisited line never past the bound; the largest call.

**B11 Germ-line reset: a snapshot that rebases.** A restored clock
continues the old timeline, so a lineage of snapshots ages toward
`MaxTick` (2.2 years at 1 µs) whatever its processes' uptime, and "there
is no rebase" (paper §8.1). The soma ages; the germ line resets, and the
offspring starts at zero. A restore can subtract a base from every
timestamp it reads: the base a multiple of two horizons (48 units), so the
registers' 4-bit epochs (unit mod 16) and the overflow table's 2-bit
slices (Horizon/2 mod 4) decode as before, and entries older than the
base's horizon are dropped as the sweep would drop them. Reading to take:
the answers' digest before the snapshot and after a rebasing restore,
equal; the restored clock under three horizons.
