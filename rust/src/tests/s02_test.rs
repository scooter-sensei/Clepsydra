//! early_test.go, t1_test.go, stash_opt_test.go, shard_test.go,
//! ghost_view_test.go, trim_test.go, huge_test.go, huge_linux_test.go: the
//! guards of the speed stages S0-S2.

use std::sync::Arc;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicI64, AtomicU64};
use std::sync::mpsc;
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use crate::Config;
use crate::Filter;
use crate::ghost::*;
use crate::hooks;
use crate::slots::*;
use crate::stash::STASH_WAYS;

const MINUTE_MS: u64 = 60_000;

/// Runs f on a thread and reports whether it returned within d; the caller
/// joins the handle once f can.
fn returns_within<R: Send + 'static>(f: impl FnOnce() -> R + Send + 'static, d: Duration) -> (std::thread::JoinHandle<R>, bool) {
    let (tx, rx) = mpsc::channel();
    let h = std::thread::spawn(move || {
        let r = f();
        let _ = tx.send(());
        r
    });
    let ok = rx.recv_timeout(d).is_ok();
    (h, ok)
}

/// A small filter with every slot's occupant touched once at one tick, so each
/// weighs 1 at the same last touch and the eviction rule picks the first
/// candidate in scan order; the tick, each slot's key (by word index), and a
/// new key h whose first candidate's stripe is neither h's own nor the stripe
/// of the next candidate of that weight.
fn t1_table(t: &T) -> (Arc<Filter>, u64, std::collections::HashMap<isize, u64>, u64, Vec<isize>) {
    let now = 1000;
    let f = must(Config { capacity: 256, horizon: Duration::from_secs(60), resolution: Duration::from_millis(1), ..Config::default() });
    let keys: Vec<u64> = (0..4 * f.words.len() as u64 / 2).map(|i| mix64(1 << 44 | i)).collect();
    for &k in &keys {
        f.touch_at(k, 0, now);
    }
    let at = |k: u64| f.locate_at(k, fingerprint(k), tag(k)).0;
    let slot_key: std::collections::HashMap<isize, u64> = keys.iter().filter(|&&k| at(k) >= 0).map(|&k| (at(k), k)).collect();
    if slot_key.len() != f.words.len() / 2 {
        fatalf!(t, "{} of {} slots hold a key: the table is not full", slot_key.len(), f.words.len() / 2);
    }
    for j in 0..1u64 << 16 {
        let h = mix64(1 << 50 | j);
        if at(h) >= 0 {
            continue;
        }
        let p = f.primary(h);
        let mut cand = Vec::new();
        for line in [p, f.alt(p, fingerprint(h))] {
            for s in (0..WORDS_PER_LINE).step_by(2) {
                cand.push((line * WORDS_PER_LINE + s) as isize);
            }
        }
        let own = h >> (64 - CLAIM_STRIPE_BITS);
        let (s0, s1) = (ld(f.w(cand[0])) >> (64 - CLAIM_STRIPE_BITS), ld(f.w(cand[1])) >> (64 - CLAIM_STRIPE_BITS));
        if s0 != own && s1 != own && s1 != s0 {
            return (Arc::new(f), now, slot_key, h, cand);
        }
    }
    fatalf!(t, "no key with three distinct stripes: no test");
}

fn held(m: &PaddedMutex) -> bool {
    m.try_lock().is_none()
}

#[test]
fn TestEarlyReleaseOwnStripe() {
    let t = T::new("TestEarlyReleaseOwnStripe");
    if force_ct() || force_bg() {
        skip!(t, "the early release is the plain mode's: ConstantTime and Background hold the stripe to the end");
    }
    let (f, now, _, h, cand) = t1_table(&t);
    let own = (h >> (64 - CLAIM_STRIPE_BITS)) as usize;
    let vs = (ld(f.w(cand[0])) >> (64 - CLAIM_STRIPE_BITS)) as usize;
    let ran = Arc::new(AtomicU64::new(0));
    let bad = Arc::new(AtomicU64::new(0));
    let hook = set_hook(&hooks::EARLY_RELEASED, {
        let (f, ran, bad) = (f.clone(), ran.clone(), bad.clone());
        move |()| {
            ran.fetch_add(1, SeqCst);
            let wrong = u64::from(held(&f.claim_mu[own]))
                + 2 * u64::from(!held(&f.claim_mu[vs]))
                + 4 * u64::from(f.locate_at(h, fingerprint(h), tag(h)).0 < 0);
            bad.fetch_or(wrong, SeqCst);
        }
    });
    f.touch_at(h, 0, now);
    drop(hook);
    if ran.load(SeqCst) != 1 {
        fatalf!(t, "the early release ran {} times, want 1", ran.load(SeqCst));
    }
    if bad.load(SeqCst) != 0 {
        fatalf!(t, "at the release: {:#b} (1 own stripe held, 2 victim's free, 4 new key absent)", bad.load(SeqCst));
    }
    if held(&f.claim_mu[own]) {
        fatalf!(t, "the toucher's own stripe was left held");
    }
}

#[test]
fn TestEarlyReleaseSameStripe() {
    let t = T::new("TestEarlyReleaseSameStripe");
    if force_ct() || force_bg() {
        skip!(t, "the early release is the plain mode's: ConstantTime and Background hold the stripe to the end");
    }
    let (f, now, _, _, _) = t1_table(&t);
    let h = (0..1u64 << 20).map(|j| mix64(1 << 52 | j)).find(|&h| {
        f.locate_at(h, fingerprint(h), tag(h)).0 < 0
            && ld(f.w((f.primary(h) * WORDS_PER_LINE) as isize)) >> (64 - CLAIM_STRIPE_BITS) == h >> (64 - CLAIM_STRIPE_BITS)
    });
    let Some(h) = h else { fatalf!(t, "no key whose first candidate shares its stripe: no test") };
    let ran = Arc::new(AtomicU64::new(0));
    let hook = set_hook(&hooks::EARLY_RELEASED, {
        let ran = ran.clone();
        move |()| {
            ran.fetch_add(1, SeqCst);
        }
    });
    f.touch_at(h, 0, now);
    drop(hook);
    if ran.load(SeqCst) != 0 {
        fatalf!(t, "the stripe was released early {} times for a victim on it", ran.load(SeqCst));
    }
    if held(&f.claim_mu[(h >> (64 - CLAIM_STRIPE_BITS)) as usize]) {
        fatalf!(t, "the toucher's own stripe was left held");
    }
}

#[test]
fn TestT1TakesEqualMassAlternate() {
    let t = T::new("TestT1TakesEqualMassAlternate");
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime takes no alternate victim, and Background places a waiting key in its placer thread");
    }
    let (f, now, slot_key, h, cand) = t1_table(&t);
    let vs = (ld(f.w(cand[0])) >> (64 - CLAIM_STRIPE_BITS)) as usize;
    let g = f.claim_mu[vs].lock();
    let (done, ok) = returns_within(
        {
            let f = f.clone();
            move || f.touch_at(h, 0, now)
        },
        Duration::from_secs(2),
    );
    drop(g);
    done.join().unwrap();
    if !ok {
        fatalf!(t, "the first touch waited for the busy victim's stripe");
    }
    let at = |k: u64| f.locate_at(k, fingerprint(k), tag(k)).0;
    if at(slot_key[&cand[0]]) < 0 {
        fatalf!(t, "the candidate on the busy stripe was evicted");
    }
    if at(slot_key[&cand[1]]) >= 0 {
        fatalf!(t, "the next candidate of the same weight is still in the table");
    }
    if at(h) < 0 {
        fatalf!(t, "the new key is not in the table");
    }
}

#[test]
fn TestT1NeverTakesHeavier() {
    let t = T::new("TestT1NeverTakesHeavier");
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime takes no alternate victim, and Background places a waiting key in its placer thread");
    }
    let (f, now, slot_key, h, cand) = t1_table(&t);
    for i in &cand[1..] {
        f.touch_at(slot_key[i], 0, now); // a second event: weight 2
    }
    let vs = (ld(f.w(cand[0])) >> (64 - CLAIM_STRIPE_BITS)) as usize;
    let g = f.claim_mu[vs].lock();
    let (done, early) = returns_within(
        {
            let f = f.clone();
            move || f.touch_at(h, 0, now)
        },
        Duration::from_millis(100),
    );
    drop(g);
    done.join().unwrap();
    if early {
        fatalf!(t, "the first touch returned while the lightest candidate's stripe was held");
    }
    let at = |k: u64| f.locate_at(k, fingerprint(k), tag(k)).0;
    if at(slot_key[&cand[0]]) >= 0 {
        fatalf!(t, "the lightest candidate is still in the table");
    }
    for i in &cand[1..] {
        if at(slot_key[i]) < 0 {
            fatalf!(t, "a heavier candidate (slot {}) was evicted", i);
        }
    }
}

/// The claim stripe of the key whose stash identity is id (its fingerprint's
/// top bits, as h's top bits pick it in touch).
fn stripe_of_id(id: u64) -> usize {
    ((id >> (TAG_BITS + 16 - CLAIM_STRIPE_BITS)) & ((1 << CLAIM_STRIPE_BITS) - 1)) as usize
}

fn stash_test_filter(ct: Duration) -> Arc<Filter> {
    let f = must(Config {
        capacity: 1000,
        horizon: Duration::from_secs(60),
        resolution: Duration::from_millis(1),
        constant_time: ct,
        ..Config::default()
    });
    f.alloc_stash();
    Arc::new(f)
}

const ID: u64 = 7 << 28 | 0x5a5a << TAG_BITS | 0x123;

#[test]
fn TestStashRecallAbsentTakesNoLock() {
    let t = T::new("TestStashRecallAbsentTakesNoLock");
    if force_ct() {
        skip!(t, "ConstantTime takes the set's lock on every recall");
    }
    let f = stash_test_filter(Duration::ZERO);
    let p = f.stash.get().unwrap();
    let g = p.set(ID).1.lock();
    let (done, ok) = returns_within(
        {
            let f = f.clone();
            move || f.stash_get(ID, 1000, true)
        },
        Duration::from_millis(100),
    );
    drop(g);
    done.join().unwrap();
    if !ok {
        fatalf!(t, "a recall of an absent id waited for the set's lock");
    }
}

#[test]
fn TestStashRecallFoundTakesLock() {
    let t = T::new("TestStashRecallFoundTakesLock");
    let f = stash_test_filter(Duration::ZERO);
    let (w0, w1) = (0x5a5a << 48 | 1000, 0x123 << TAG_SHIFT | 5);
    f.stash_put(ID, w0, w1, 1000);
    let p = f.stash.get().unwrap();
    let g = p.set(ID).1.lock();
    let (done, early) = returns_within(
        {
            let f = f.clone();
            move || f.stash_get(ID, 1000, true)
        },
        Duration::from_millis(100),
    );
    drop(g);
    let got = done.join().unwrap();
    if early {
        fatalf!(t, "a recall of a live entry returned without the set's lock");
    }
    if got != (w0, w1, true) {
        fatalf!(t, "recall: {:?}, want {:?}", got, (w0, w1, true));
    }
    if f.stash_get(ID, 1000, false).2 {
        fatalf!(t, "the recall left the entry in the stash");
    }
}

#[test]
fn TestStashCTKeepsLock() {
    let t = T::new("TestStashCTKeepsLock");
    let f = stash_test_filter(Duration::from_micros(1));
    if !f.ct {
        fatalf!(t, "not a ConstantTime filter");
    }
    let p = f.stash.get().unwrap();
    let g = p.set(ID).1.lock();
    let (done, early) = returns_within(
        {
            let f = f.clone();
            move || f.table_get(f.stash.get(), ID, 1000, false)
        },
        Duration::from_millis(100),
    );
    drop(g);
    done.join().unwrap();
    if early {
        fatalf!(t, "ConstantTime read the stash without its lock");
    }
}

/// Workers put, take and recall four ids of one set, each under its id's
/// claim stripe (as every arrival and recall is), so an id's presence changes
/// only under its stripe while the others' stores land in the same set.
#[test]
fn TestStashOptimisticRace() {
    let t = T::new("TestStashOptimisticRace");
    let f = stash_test_filter(Duration::ZERO);
    let p = f.stash.get().unwrap();
    let want = p.set(1 << 28 | 1).0;
    let mut ids: Vec<u64> = Vec::new();
    let mut c = 2u64;
    while ids.len() < STASH_WAYS as usize {
        let id = c << 28 | ((c * 0x9e37) & 0xffff) << TAG_BITS | (c & 0xfff);
        if p.set(id).0 == want && !ids.iter().any(|&x| stripe_of_id(x) == stripe_of_id(id)) {
            ids.push(id);
        }
        c += 1;
    }
    // present[k] and vals[k] are each written under id k's stripe.
    let present: Vec<AtomicU64> = (0..ids.len()).map(|_| AtomicU64::new(0)).collect();
    let vals: Vec<[AtomicU64; 2]> = (0..ids.len()).map(|_| [AtomicU64::new(0), AtomicU64::new(0)]).collect();
    const NOW: u64 = 1000;
    let iters = if short() { 5_000 } else { 20_000 };
    let wrong = AtomicI64::new(0);
    std::thread::scope(|s| {
        for w in 0..8u64 {
            let (f, ids, present, vals, wrong) = (&f, &ids, &present, &vals, &wrong);
            s.spawn(move || {
                let mut rng = Rand::new(w, 9);
                for _ in 0..iters {
                    let k = (rng.uint64() % ids.len() as u64) as usize;
                    let id = ids[k];
                    let _g = f.claim_mu[stripe_of_id(id)].lock();
                    let (op, here) = (rng.uint64() % 3, present[k].load(SeqCst) == 1);
                    if op == 0 && !here {
                        let w0 = ((id >> TAG_BITS) & 0xffff) << 48 | NOW;
                        let w1 = ((id & 0xfff) << TAG_SHIFT) | (rng.uint64() % (1 << 20)) | 1; // never a hot pointer (is_hot: bucket 0 empty)
                        f.stash_put(id, w0, w1, NOW);
                        vals[k][0].store(w0, SeqCst);
                        vals[k][1].store(w1, SeqCst);
                        present[k].store(1, SeqCst);
                    } else {
                        let (w0, w1, ok) = f.stash_get(id, NOW, op == 1);
                        if ok != here || ok && (w0, w1) != (vals[k][0].load(SeqCst), vals[k][1].load(SeqCst)) {
                            wrong.fetch_add(1, SeqCst);
                        }
                        if ok && op == 1 {
                            present[k].store(0, SeqCst);
                        }
                    }
                }
            });
        }
    });
    if wrong.load(SeqCst) != 0 {
        fatalf!(t, "{} recalls answered against the truth", wrong.load(SeqCst));
    }
}

/// The STASH_ARRIVE hook of TestStashArrivalsHoldStripe: counts the arrivals,
/// and those without the key's claim stripe of the filter they arrive in.
fn arrived(arrivals: Arc<AtomicU64>, unheld: Arc<AtomicU64>) -> impl Fn((usize, u64)) + Send + Sync + 'static {
    move |(core, id)| {
        // SAFETY: the address is of the Core whose method is running the hook,
        // on this thread, so it is alive for the whole call.
        let core = unsafe { &*(core as *const crate::filter::Core) };
        if core.ct {
            return;
        }
        arrivals.fetch_add(1, SeqCst);
        if !held(&core.claim_mu[stripe_of_id(id)]) {
            unheld.fetch_add(1, SeqCst);
        }
    }
}

/// Outside ConstantTime every history arriving in the stash arrives under its
/// key's claim stripe, which the lock-free recall relies on (StashScan.tla's
/// "foreign" variant breaks without it).
#[test]
fn TestStashArrivalsHoldStripe() {
    let t = T::new("TestStashArrivalsHoldStripe");
    if force_ct() {
        skip!(t, "the hook counts no ConstantTime arrivals, and TF_CT makes every filter ConstantTime");
    }
    let arrivals = Arc::new(AtomicU64::new(0));
    let unheld = Arc::new(AtomicU64::new(0));
    let new = |bg: bool| {
        Arc::new(must(Config {
            capacity: 256,
            horizon: Duration::from_secs(60),
            resolution: Duration::from_millis(1),
            background: bg,
            ..Config::default()
        }))
    };
    let flood = |f: &Arc<Filter>, workers: u64, base: u64| {
        std::thread::scope(|s| {
            for w in 0..workers {
                s.spawn(move || {
                    for pass in 0..2 {
                        for i in 0..3000u64 {
                            let k = mix64(base | w << 32 | i);
                            for _ in 0..4 - 3 * pass {
                                f.touch_at(k, 0, 1000 + i);
                            }
                        }
                    }
                });
            }
        });
    };
    for (bg, workers) in [(false, 1), (false, 8), (true, 4)] {
        let f = new(bg);
        let hook = set_hook(&hooks::STASH_ARRIVE, arrived(arrivals.clone(), unheld.clone()));
        flood(&f, workers, 1 << 50);
        f.close();
        drop(hook);
    }
    let (f, g) = (new(false), new(false));
    flood(&g, 1, 2 << 50);
    flood(&f, 1, 3 << 50);
    let hook = set_hook(&hooks::STASH_ARRIVE, arrived(arrivals.clone(), unheld.clone()));
    let _ = f.merge(&g);
    drop(hook);
    if arrivals.load(SeqCst) == 0 {
        fatalf!(t, "no history arrived in a stash: no test");
    }
    if unheld.load(SeqCst) != 0 {
        fatalf!(t, "{} of {} arrivals without the key's claim stripe held", unheld.load(SeqCst), arrivals.load(SeqCst));
    }
}

#[test]
fn TestCounterPlaces() {
    let t = T::new("TestCounterPlaces");
    let f = must(Config { capacity: 1000, horizon: Duration::from_secs(60), ..Config::default() });
    f.moves[1].evictions.fetch_add(2, SeqCst);
    f.moves[2].evictions.fetch_add(3, SeqCst);
    f.moves[9].relocations.fetch_add(6, SeqCst);
    f.claim_mu[3].restored.fetch_add(4, SeqCst);
    f.stash_mu[5].spill.folded.fetch_add(1, SeqCst);
    f.moves[6].spill.folded.fetch_add(2, SeqCst);
    f.stash_mu[7].spill.lost.fetch_add(1, SeqCst);
    f.room_mu[7].spill.lost.fetch_add(1, SeqCst);
    f.moves[8].spill.lost.fetch_add(1, SeqCst);
    let got = [f.evictions(), f.relocations(), f.restored(), f.folded(), f.lost()];
    if got != [5, 6, 4, 3, 3] {
        fatalf!(t, "evictions, relocations, restored, folded, lost = {:?}, want [5, 6, 4, 3, 3]", got);
    }
}

#[test]
fn TestCounterShardsRoundTrip() {
    let t = T::new("TestCounterShardsRoundTrip");
    if force_ct() || force_bg() {
        skip!(t, "snapshots of ConstantTime and Background filters are not supported");
    }
    for (name, stash, overflow) in [("stash", 0i64, 0i64), ("no stash", -1, 0), ("no overflow", 0, -1)] {
        let clock = TestClock::new(1);
        let cfg = || Config {
            capacity: 256,
            horizon: Duration::from_secs(60),
            resolution: Duration::from_millis(1),
            clock: clock.func(),
            stash,
            overflow,
            ..Config::default()
        };
        let f = must(cfg());
        // Keys of four events each (lighter ones are shed: spill_min 4), then
        // the same keys again: those still in the stash come back.
        let mut now = 1;
        for round in 0..3u64 {
            for pass in 0..2 {
                for i in 0..3000u64 {
                    let k = mix64(round << 32 | i | 1 << 40);
                    for _ in 0..4 - 3 * pass {
                        now += 1;
                        f.touch_at(k, 0, now);
                    }
                }
            }
        }
        let want = [f.evictions(), f.relocations(), f.restored(), f.folded(), f.lost()];
        if want[0] == 0 || want[1] == 0 {
            fatalf!(t, "{name}: the flood evicted {} and relocated {}: no test", want[0], want[1]);
        }
        if overflow == 0 && want[3] == 0 || overflow < 0 && want[4] == 0 {
            fatalf!(t, "{name}: the flood folded {} and lost {}: no test", want[3], want[4]);
        }
        if stash == 0 && want[2] == 0 {
            fatalf!(t, "{name}: the flood restored nothing: no test");
        }
        let mut buf = Vec::new();
        f.write_to(&mut buf).unwrap();
        let g = must(cfg());
        g.read_from(&mut buf.as_slice()).unwrap();
        let got = [g.evictions(), g.relocations(), g.restored(), g.folded(), g.lost()];
        if got != want {
            fatalf!(t, "{name}: after the round trip {:?}, want {:?} (evictions, relocations, restored, folded, lost)", got, want);
        }
    }
}

#[test]
fn TestStashGateEighth() {
    let t = T::new("TestStashGateEighth");
    let f = must(Config { capacity: 1000, horizon: Duration::from_secs(60), resolution: Duration::from_millis(1), ..Config::default() });
    let q = f.horizon / 8 + 1;
    for (i, ts) in [1u64, 12345, (1 << 30) + 7].into_iter().enumerate() {
        f.stash_until.store(0, SeqCst);
        f.stash_put((i as u64 + 1) << 40 | 0x123, 0x5a5a << 48 | ts, 1 << TAG_SHIFT | 1, ts);
        let u = f.stash_until.load(SeqCst);
        if u < ts + f.horizon || u > ts + f.horizon + q || u % q != 0 {
            fatalf!(t, "entry at {ts}: gate {u}, want a multiple of {q} in [{}, {}]", ts + f.horizon, ts + f.horizon + q);
        }
    }
}

/// A call's view of the four 2-bit slice codes decodes every entry as real and
/// live do.
#[test]
fn TestGhostViewMatchesDecode() {
    let t = T::new("TestGhostViewMatchesDecode");
    let g = Ghost::new(1 << 16, MINUTE_MS, 2, 3);
    let mut rng = Rand::new(1, 2);
    for _ in 0..1_000_000 {
        let ep = 1 + rng.uint64() % (1 << 20);
        let now = rng.uint64() % (1 << 40);
        let window = rng.uint64() % (2 * g.horizon);
        let v = g.view(ep, window, now);
        let e = rng.uint64() % (1 << GH_ENTRY_BITS);
        let r = g.real(e, ep);
        if v.real[(e & 3) as usize] != r || v.live[(e & 3) as usize] != g.live(r, window, now) {
            fatalf!(
                t,
                "entry {e:#x} epoch {ep} window {window} now {now}: view's slice {} live {}",
                v.real[(e & 3) as usize],
                v.live[(e & 3) as usize]
            );
        }
    }
}

#[test]
fn TestFloorShiftMatchesMod() {
    let t = T::new("TestFloorShiftMatchesMod");
    for sub in 1..=GH_SUB_MAX {
        let g = Ghost::new(1 << 12, MINUTE_MS, 2, sub);
        for fp in 0..1u64 << GH_FP_BITS {
            let (got, want) = (g.floor_shift(fp), (fp % sub as u64) as u32 * GH_SUB_BITS);
            if got != want {
                fatalf!(t, "sub {sub} fp {fp}: shift {got}, want {want}");
            }
        }
    }
}

/// The flag estimates read says whether any history left to a floor, as
/// floored > 0 did: after every add into a small overflow table, and in a
/// filter restored from a snapshot.
#[test]
fn TestGhostHasFloorMatchesFloored() {
    let t = T::new("TestGhostHasFloorMatchesFloored");
    let g = Ghost::new(8 * GH_WORDS as u64 * 8, MINUTE_MS, 2, 3); // eight buckets: floors within a few hundred adds
    let mut rng = Rand::new(3, 4);
    let mut now = 1;
    for i in 0..10_000 {
        now += rng.uint64() % 20;
        g.add(rng.uint64(), 1 + rng.uint64() % 8, now, false, now);
        let (has, n) = (g.has_floor.load(SeqCst), g.floored.load(SeqCst));
        if has != (n > 0) {
            fatalf!(t, "add {i}: has_floor {has}, floored {n}");
        }
    }
    if g.floored.load(SeqCst) == 0 {
        fatalf!(t, "no floor rose: no test");
    }
    if force_ct() || force_bg() {
        skip!(t, "the restore half: snapshots of ConstantTime and Background filters are not supported");
    }
    let clock = TestClock::new(1);
    let cfg = || Config {
        capacity: 64,
        horizon: Duration::from_secs(60),
        resolution: Duration::from_millis(1),
        overflow: 8,
        clock: clock.func(),
        ..Config::default()
    };
    let f = must(cfg());
    let mut now = 1;
    for i in 0..20_000u64 {
        for _ in 0..4 {
            // four events a key: lighter histories are shed (spill_min 4)
            now += 1;
            f.touch_at(mix64(i + 1), 0, now);
        }
    }
    if f.floored() == 0 {
        fatalf!(t, "the flood raised no floor: no test");
    }
    let mut buf = Vec::new();
    f.write_to(&mut buf).unwrap();
    let r = must(cfg());
    r.read_from(&mut buf.as_slice()).unwrap();
    if !r.gh.get().is_some_and(|g| g.has_floor.load(SeqCst)) {
        fatalf!(t, "restored with {} floored: has_floor not set", r.floored());
    }
}

/// mass_floor never exceeds mass, so the victim scan skips only candidates
/// heavier than the lightest so far.
#[test]
fn TestMassFloorBound() {
    let t = T::new("TestMassFloorBound");
    let f = must(Config { capacity: 1000, horizon: Duration::from_secs(60), resolution: Duration::from_millis(1), ..Config::default() });
    let mut rng = Rand::new(5, 6);
    let mut skipped = 0;
    for _ in 0..1_000_000 {
        let now = rng.uint64() % (1 << 33);
        let mut last = now + rng.uint64() % 1000;
        let d = rng.uint64() % (2 * f.horizon);
        if d <= last {
            last -= d;
        }
        let mut w1 = rng.uint64();
        if rng.uint64() % 2 == 0 {
            w1 &= 31; // bucket 0 alone
        }
        if crate::hot::is_hot(w1) {
            continue;
        }
        let (fl, m) = (f.mass_floor(w1, last, now), f.mass(0, w1, last, now));
        if fl > m {
            fatalf!(t, "w1 {w1:#x} last {last} now {now}: mass_floor {fl} over mass {m}");
        }
        if fl > 1 {
            skipped += 1;
        }
    }
    if skipped == 0 {
        fatalf!(t, "no draw had a floor over 1: no test");
    }
}

/// Table words keep their shape at every size (length, 64-byte alignment,
/// zeros), and on Linux one of a megabyte or more starts on a 2 MB boundary.
#[test]
fn TestHugeWordsShape() {
    let t = T::new("TestHugeWordsShape");
    for n in [8usize, 1000, 1 << 17, (1 << 17) + 3, 1 << 20] {
        let w = AlignedWords::new(n);
        let addr = w.as_ptr() as usize;
        if w.len() != n || addr % 64 != 0 || cfg!(target_os = "linux") && n * 8 >= HUGE_MIN && addr % HUGE_PAGE != 0 {
            fatalf!(t, "n {n}: len {} address {addr:#x}", w.len());
        }
        if let Some(i) = w.iter().position(|x| ld(x) != 0) {
            fatalf!(t, "n {n}: word {i} is not zero");
        }
    }
}

/// The kernel's huge page mode and the sum of AnonHugePages (KB) over the
/// mappings that overlap [lo, hi).
#[cfg(target_os = "linux")]
mod huge_linux {
    use super::*;

    fn thp_on() -> bool {
        std::fs::read_to_string("/sys/kernel/mm/transparent_hugepage/enabled").is_ok_and(|s| s.contains("[madvise]") || s.contains("[always]"))
    }

    fn fallbacks() -> i64 {
        let s = std::fs::read_to_string("/proc/vmstat").unwrap_or_default();
        s.lines().find_map(|l| l.strip_prefix("thp_fault_fallback ")).and_then(|v| v.parse().ok()).unwrap_or(-1)
    }

    fn anon_huge_kb(lo: usize, hi: usize) -> usize {
        let s = std::fs::read_to_string("/proc/self/smaps").unwrap_or_default();
        let (mut inside, mut kb) = (false, 0);
        for l in s.lines() {
            let head = l.split(' ').next().unwrap_or("");
            if let Some((a, b)) = head.split_once('-') {
                if let (Ok(a), Ok(b)) = (usize::from_str_radix(a, 16), usize::from_str_radix(b, 16)) {
                    inside = a < hi && b > lo;
                    continue;
                }
            }
            if inside {
                if let Some(v) = l.strip_prefix("AnonHugePages:") {
                    kb += v.split_whitespace().next().and_then(|v| v.parse().ok()).unwrap_or(0);
                }
            }
        }
        kb
    }

    fn check(t: &T, n: usize) {
        let before = fallbacks();
        let w = AlignedWords::new(n);
        for (i, x) in w.iter().enumerate() {
            st(x, i as u64 | 1);
        }
        if fallbacks() != before {
            skip!(t, "the kernel fell back to base pages: no test");
        }
        let lo = (w.as_ptr() as usize).next_multiple_of(HUGE_PAGE);
        let hi = (w.as_ptr() as usize + n * 8).next_multiple_of(HUGE_PAGE);
        let got = anon_huge_kb(lo, hi);
        if got < (hi - lo) >> 10 {
            fatalf!(t, "{got} of {} KB on huge pages", (hi - lo) >> 10);
        }
    }

    /// A table that ends just past a huge page boundary has its last, partial
    /// huge page on a huge page too.
    #[test]
    fn TestHugeWordsLastPage() {
        let t = T::new("TestHugeWordsLastPage");
        if !thp_on() {
            skip!(t, "transparent huge pages off");
        }
        check(&t, (HUGE_PAGE + (8 << 10)) / 8);
    }

    /// A big table whose memory the allocator reuses (zeroed, already resident
    /// in base pages) still ends up on huge pages.
    #[test]
    fn TestHugeWordsReusedSpan() {
        let t = T::new("TestHugeWordsReusedSpan");
        if !thp_on() {
            skip!(t, "transparent huge pages off");
        }
        // Written and dropped: the allocator keeps blocks this size in its
        // heap once a bigger mapped one has been freed, and the next
        // allocations reuse them.
        for _ in 0..3 {
            drop(std::hint::black_box(vec![1u8; 24 << 20]));
        }
        let held: Vec<Vec<u8>> = (0..6).map(|_| vec![1u8; 4 << 20]).collect();
        let after = vec![1u8; 4096]; // keeps the freed blocks off the heap's top, which would be trimmed
        drop(std::hint::black_box(held));
        check(&t, (8 << 20) / 8);
        drop(after);
    }
}
