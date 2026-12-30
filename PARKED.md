# Parked experiments

This branch keeps the commits of experiments that are closed or not adopted. Its files are `main`'s at bde72d0 plus
this page: each experiment was merged for its history only, so none of its code is in the tree. **Don't merge this branch
into `main`**: git would then take every experiment below for merged, though its code is not there.

To look at one, or to take it up again: `git switch -c <name> <tip>`, with the tip from the tables.
Every tip but agy's and agy-arm's is older than the fixes of [changes 105 to 124](docs/record/changes.md), and all are older than 125: merge
`main` into it before building on one.
Work in progress is on `lab/throughput`, not here.

## Head to head, and the saturation shortcut

Verdicts in full: [experiments.md](docs/artifact/experiments.md#the-lab-branches-every-arm-and-where-it-is-recorded).

| Branch | Tip | What it is | How it ended | CI at the tip |
|---|---|---|---|---|
| lab/h2h-2026-11 | 0de5571 | the notebook and readings | closed | green |
| lab/h2h-H0 | ad166cf | the eviction without heap defers | adopted, in `main` | green |
| lab/h2h-H1 | a29d561 | entry-free hits | passed its rule, held: halves `MaxTick`, needs a new snapshot version | red: answer digest changes by design |
| lab/h2h-H2 | a792e41 | word-parallel overflow match on every path | failed its rule | green |
| lab/h2h-H3 | 99eac5c | a first touch's misses prefetched together | failed its rule | green |
| lab/h2h-H4, lab/h4-2026-11 | 0c17bae, ac468fd | the saturation shortcut | not adopted: the regression clause fails outside the defaults | red: four expected outputs change by design |
| lab/h2h-H5 | 9ece2c0 | no stores of unchanged shared words | failed its rule | green |
| lab/h2h-H6 | 545ed2e | Bloom buckets instead of floors | passed its rule, not adopted as built | red: four expected outputs change by design |
| lab/h2h-stack | b586b89 | H0, H1, H4 and H6 together | reported, not judged; not mergeable as built | red: as H1, H4 and H6 |

## Mechanisms from biology

Code and notebooks are also patches in [go/verify/experiments](go/verify/experiments); verdicts in full in the same
section of experiments.md.

| Branch | Tip | What it is | How it ended | CI at the tip |
|---|---|---|---|---|
| lab/bio-2026-11 | 72eb295 | scent marks; a fovea for hot entries (model) | marks failed; the model passed, not built | red: the marks' byte a line shows in `Bytes()` (`TestMemoryOnFirstUse`) |
| lab/bio2-2026-11 | 0854f46 | spike timing (model); larval slots (model) | spike timing passed, not built; larval slots failed | red: one test file not gofmt-ed |
| lab/bio3-2026-11 | 076918f | despotic placement; the cuckoo chick (model) | both failed | green |
| lab/bio4-2026-11 | a65bcc1 | the feeding buzz; the middle ear | the mended buzz and the middle ear passed | green |

## The short-window lab's wrapped last touch

| Branch | Tip | What it is | How it ended | CI at the tip |
|---|---|---|---|---|
| lab/sw-w5, lab/sw-w5b | 6a42cff, 9db48f9 | the 34-bit last touch wraps, so `MaxTick` stays 2^46 with the drip log | failed its rule (W5d, clause 6: the suites under `tfdrip` fail more than the tests expected); readings in `SW-RESULTS.md` (W5a-W5d) on `lab/throughput`, which does not have its code | green |

## Flood mechanisms

Measured against 2743307. None is adopted.

| Branch | Tip | What it is | How it ended | CI at the tip |
|---|---|---|---|---|
| agy-arm/cert | 2310c6e | a cached "no overflow entry" bit a slot | dropped by its speed rule: light16x at 12 threads read 0.9856, under its floor of 0.9895, though the six floods' mean was 1.069. This tip keeps a cached value past its entry's expiry; 912fcf5 fixes that. The read guard on the slot has no test | red: one test file not gofmt-ed |
| agy-arm/empty | 27f991e | skips the search when no slot is free | dropped as built: the shortcut stops firing once the filter is one window old | red: filter.go not gofmt-ed |
| agy-arm/morph, agy-arm/morph256, agy-arm/combo, agy-arm/morph1c | 4d76844, e5b5d60, 90eebe3, f9295e7 | overflow buckets that turn from exact entries into Bloom filters, and the three mechanisms together | dropped: a Bloom bucket keeps the largest dropped count where an entry adds them, so keys over the limit are let through, some unflagged; and after one burst, steady traffic above the capacity can end in nearly every new key being denied | red: `TestConformance/overflow`, counts read low |
| agy/flood | d29f9a0 | the three mechanisms in one line, with their report | as its parts; its commit e9e95b0 does not compile | red: as the row above |
