//! hot_test.go, hotdrop_test.go, hotspill_test.go.

use super::helpers::spill_at;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicU64};
use std::sync::{Arc, Mutex};

use super::check::*;
use super::helpers::*;
use crate::hooks;
use crate::hot::{HOT_IDX_SHIFT, hot_idx, is_hot};
use crate::register::{REG_MASK, pack};
use crate::slots::*;
use crate::stash::{STASH_WAYS, StashEntry};
use crate::{Config, Filter};

/// Many workers send the same keys past the register's capacity at once, so
/// promotions race each other, while a fill to 98% slot load relocates and
/// evicts them: every key must end with its exact count, in one slot.
#[test]
fn TestHotPromotionUnderRaces() {
    let t = T::new("TestHotPromotionUnderRaces");
    let rounds = if short() { 6 } else { 40 };
    const KEYS: usize = 128;
    const WORKERS: usize = 8;
    const PER: usize = 200;
    const AT: u64 = 60_000; // a multiple of 8 units, where a 60 s window covers every bucket whole
    for round in 0..rounds as u64 {
        let hot_n: i64 = if env_on("TF_HOTOFF") { -1 } else { 2 * KEYS as i64 };
        let f = match Filter::new(Config { capacity: 4000, horizon: MINUTE, resolution: ms(1), hot: hot_n, ..Config::default() }) {
            Ok(f) => f,
            Err(e) => fatalf!(t, "{e}"),
        };
        let salt = round << 40;
        let hs: Vec<u64> = (0..KEYS as u64).map(|i| mix64(salt + i)).collect();
        for &h in &hs {
            for _ in 0..3 {
                // heavier than the fill, so eviction never picks them over a one-event key
                f.check_and_touch_at(h, 0, AT);
            }
        }
        let sent = AtomicI64::new(0);
        std::thread::scope(|s| {
            for w in 0..WORKERS {
                let (f, hs, sent) = (&f, &hs, &sent);
                s.spawn(move || {
                    for n in 0..PER * KEYS / 2 {
                        f.check_and_touch_at(hs[(n + w * 7) % KEYS], 0, AT);
                        sent.fetch_add(1, SeqCst);
                    }
                });
            }
            let fill = (f.slots() as f64 * 0.98) as i64 - KEYS as i64;
            for c in 0..fill as u64 {
                f.check_and_touch_at(mix64(salt + (1 << 36) + c), 0, AT);
            }
        });
        let mut total = 0i64;
        for (i, &h) in hs.iter().enumerate() {
            let (fp, tg) = (fingerprint(h), tag(h));
            let p = f.primary(h);
            // As lookups match: undisplaced in the primary line, displaced
            // in the alternate (findAny would also count another key that
            // has this identity but is homed at the alternate line).
            let (a, b) = (f.find(p, fp << 1, tg), f.find(f.alt(p, fp), (fp << 1) | 1, tg));
            if a >= 0 && b >= 0 {
                fatalf!(t, "round {round} key {i} in two slots");
            }
            let r = f.count_at(h, 60_000, AT);
            if r.saturated && hot_n > 0 {
                fatalf!(t, "round {round} key {i} Saturated with {} hot entries free", 2 * KEYS as i64 - f.hot_in_use());
            }
            total += r.count;
        }
        let want = sent.load(SeqCst) + 3 * KEYS as i64;
        if total != want {
            fatalf!(
                t,
                "round {round}: counted {total} of {want} events (promoted {}, refused {}, relocations {}, evictions {})",
                f.promoted(),
                f.hot_refused(),
                f.relocations(),
                f.evictions()
            );
        }
    }
}

/// A key that bursts past the register is promoted; once it slows to a
/// trickle its entry is handed back as a register, and its counts stay exact
/// (against an exact log) before, across and after both moves.
#[test]
fn TestHotDemotion() {
    let t = T::new("TestHotDemotion");
    let clock = TestClock::new(1);
    let f = match Filter::new(Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), clock: clock.func(), ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    let h = mix64(7);
    let mut log: Vec<u64> = Vec::new();
    let check = |when: &str, log: &[u64]| {
        let now = clock.get();
        for w in [1_000u64, 5_000, 15_000, 60_000] {
            let exact = log.iter().filter(|&&ts| now - ts <= w).count() as i64;
            let r = f.count_at(h, w, now);
            if !r.saturated && r.upper < exact {
                fatalf!(t, "{when}, window {}s: exact {exact}, got {r:?}", w / 1000);
            }
        }
    };
    for _ in 0..200 {
        // a burst in one tick: promoted
        f.touch_at(h, 0, clock.get());
        log.push(clock.get());
    }
    if f.promoted() != 1 || f.hot_in_use() != 1 {
        fatalf!(t, "burst: promoted {}, in use {}", f.promoted(), f.hot_in_use());
    }
    check("after the burst", &log);
    while clock.get() < 3 * 60_000 {
        // then one event a second
        f.touch_at(h, 0, clock.get());
        log.push(clock.get());
        check("trickle", &log);
        clock.add(1000);
    }
    if f.demoted() != 1 || f.hot_in_use() != 0 {
        fatalf!(t, "trickle: demoted {}, in use {}", f.demoted(), f.hot_in_use());
    }
    let r = f.count_at(h, 60_000, clock.get());
    if r.count != 60 || r.saturated {
        fatalf!(t, "after demotion, 60 s window: {r:?}, want Count 60");
    }
}

/// With fewer hot entries than heavy keys, the rest saturate as without hot
/// entries (flagged, so the fail-closed contract holds), HotRefused counts
/// them, and entries whose history has aged out are taken by new keys.
#[test]
fn TestHotTableExhaustion() {
    let t = T::new("TestHotTableExhaustion");
    let clock = TestClock::new(1);
    let f = match Filter::new(Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 4, clock: clock.func(), ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    const HEAVY: usize = 10;
    let mut sent = [0i64; HEAVY];
    let mut now = 1u64;
    while now < 60_000 {
        // 100 events per second per key
        clock.set(now);
        for (k, s) in sent.iter_mut().enumerate() {
            f.touch_at(mix64(k as u64), 0, now);
            *s += 1;
        }
        now += 10;
    }
    clock.set(now);
    let (mut exact, mut sat) = (0, 0);
    for k in 0..HEAVY {
        let r = f.count_at(mix64(k as u64), 60_000, now);
        if r.saturated {
            sat += 1;
        } else if r.upper < sent[k] || r.count < sent[k] * 99 / 100 || r.count > sent[k] * 101 / 100 {
            errorf!(t, "key {k} unflagged: sent {}, got {r:?}", sent[k]);
        } else {
            exact += 1;
        }
    }
    if exact != 4 || sat != HEAVY - 4 || f.hot_refused() == 0 || f.hot_in_use() != 4 {
        fatalf!(t, "exact {exact} saturated {sat} (want 4, {}); refused {}, in use {}", HEAVY - 4, f.hot_refused(), f.hot_in_use());
    }
    // A horizon and two units of silence later the entries are dead: new
    // heavy keys take them.
    now += 60_000 + 2 * 2500 + 1;
    clock.set(now);
    let before = f.promoted();
    for _ in 0..40 {
        for k in 0..4u64 {
            f.touch_at(mix64(100 + k), 0, now);
        }
    }
    let got = f.promoted() - before;
    if got != 4 {
        fatalf!(t, "after the horizon {got} of 4 new heavy keys were promoted (in use {}, refused {})", f.hot_in_use(), f.hot_refused());
    }
    for k in 0..4u64 {
        let r = f.count_at(mix64(100 + k), 60_000, now);
        if r.count != 40 || r.saturated {
            errorf!(t, "new heavy key {k}: {r:?}, want Count 40");
        }
    }
}

/// TestRestoreAfterHotEntryReclaimed: a hot key K is evicted to the stash,
/// its stash entry pointing at its hot entry. A promotion at a clock more
/// than a horizon past K's newest event reclaims the entry for another key.
/// K's next touch, at a clock behind that one but within a horizon of K's
/// last touch, restores K's history: the entry is no longer K's. That touch
/// must still be counted (it went nowhere, its slot left pointing at the
/// other key's entry, and K's next touch started afresh: Upper 1 for 2).
#[test]
fn TestRestoreAfterHotEntryReclaimed() {
    let t = T::new("TestRestoreAfterHotEntryReclaimed");
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime and Background inserts don't install on the call path");
    }
    let f = must(Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 1, ..Config::default() });
    const T0: u64 = 60_000;
    let (k, l) = (mix64(1), mix64(2));
    for _ in 0..32 {
        // past the register's 31 events in a unit: promoted
        f.touch_at(k, 0, T0);
    }
    if f.promoted() != 1 {
        fatalf!(t, "K not promoted ({})", f.promoted());
    }
    // Evict K as claimAt does: its words to the stash, its slot to another key (here: freed).
    let (fp, tg) = (fingerprint(k), tag(k));
    let i = f.locate(k, fp, tg);
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1)));
    if !is_hot(w1) {
        fatalf!(t, "K's slot holds no hot entry");
    }
    f.stash_put(f.stash_id(k, fp, tg), w0, w1, T0);
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    let t_l = T0 + f.horizon + 3 * f.unit; // K's entry is past the horizon here
    for _ in 0..32 {
        f.touch_at(l, 0, t_l);
    }
    if f.promoted() != 2 {
        fatalf!(t, "L not promoted ({}): K's entry not reclaimed", f.promoted());
    }
    let t_k = T0 + f.horizon - 1; // K's clock: behind L's, within a horizon of K's last touch
    f.touch_at(k, 0, t_k);
    f.touch_at(k, 0, t_k);
    let r = f.count_at(k, f.horizon, t_k);
    if r.upper < 2 && !r.saturated {
        fatalf!(t, "K reads {r:?} after two touches, want Upper >= 2");
    }
}

/// hotReclaimSetup: a filter with one hot entry; K promoted at t0 and
/// evicted as claimAt does (words to the stash, slot freed); both of K's
/// lines then full of entries live until t0 + horizon. reclaim promotes
/// another key at a clock more than a horizon past K's newest event, which
/// takes K's entry. tK is a clock behind that one, within a horizon of K's
/// last touch. Returns (f, k, tK); `hot_reclaim` is reclaim.
fn hot_reclaim_setup(t: &T, bg: bool) -> (Arc<Filter>, u64, u64) {
    let clock = TestClock::new(1);
    let f = Filter::with(
        Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 1, clock: clock.func(), background: bg, ..Config::default() },
        |c| c.bg_manual = bg,
    );
    let f = match f {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    const T0: u64 = 60_000;
    let k = mix64(1);
    for _ in 0..32 {
        // past the register's 31 events in a unit: promoted
        f.touch_at(k, 0, T0);
    }
    let (fp, tg) = (fingerprint(k), tag(k));
    let i = f.locate(k, fp, tg);
    if f.promoted() != 1 || i < 0 || !is_hot(ld(f.w(i + 1))) {
        fatalf!(t, "K not promoted ({}) or not in the table", f.promoted());
    }
    f.stash_put(f.stash_id(k, fp, tg), ld(f.w(i)), ld(f.w(i + 1)), T0);
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    let p = f.primary(k);
    for line in [p, f.alt(p, fp)] {
        let mut j = 1u64 << 40;
        while count_line(&f, line, T0) < 4 {
            let h = mix64(j);
            if f.primary(h) == line {
                f.touch_at(h, 0, T0);
            }
            j += 1;
        }
    }
    let t_k = T0 + f.horizon - 1;
    (Arc::new(f), k, t_k)
}

fn hot_reclaim(t: &T, f: &Filter) {
    const T0: u64 = 60_000;
    let (l, t_l) = (mix64(2), T0 + f.horizon + 3 * f.unit);
    for _ in 0..32 {
        f.touch_at(l, 0, t_l);
    }
    if f.promoted() != 2 {
        errorf!(t, "L not promoted ({}): K's entry not reclaimed", f.promoted());
    }
}

/// TestHotEntryReclaimedDuringRestore: as TestRestoreAfterHotEntryReclaimed,
/// but the entry is reclaimed while K's restoring touch is in its claim
/// (relocating an entry of K's full lines to make room), after the check that
/// its entry is still K's. K's touch must still be counted.
#[test]
fn TestHotEntryReclaimedDuringRestore() {
    let t = Arc::new(T::new("TestHotEntryReclaimedDuringRestore"));
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime and Background inserts don't search on the call path");
    }
    let (f, k, t_k) = hot_reclaim_setup(&t, false);
    let fired = Arc::new(AtomicBool::new(false));
    let hook = {
        let (f, fired, t) = (f.clone(), fired.clone(), t.clone());
        move |()| {
            if !fired.swap(true, SeqCst) {
                hot_reclaim(&t, &f);
            }
        }
    };
    let _h1 = set_hook(&hooks::COPIED, hook.clone());
    let _h2 = set_hook(&hooks::VICTIM, hook);
    f.touch_at(k, 0, t_k);
    if !fired.load(SeqCst) {
        fatalf!(t, "K's restore neither relocated nor evicted");
    }
    f.touch_at(k, 0, t_k);
    let r = f.count_at(k, f.horizon, t_k);
    if r.upper < 2 && !r.saturated {
        fatalf!(t, "K reads {r:?} after two touches, want Upper >= 2");
    }
}

/// TestHotEntryReclaimedBeforeWait: with Background, K's restoring touch
/// finds its lines full and waits in the wait room, after its entry was
/// reclaimed. It must wait with this touch counted, not the dead entry (with
/// which every retry would take K out of the room and wait again).
#[test]
fn TestHotEntryReclaimedBeforeWait() {
    let t = T::new("TestHotEntryReclaimedBeforeWait");
    if force_ct() {
        skip!(t, "Background has no effect with ConstantTime");
    }
    let (f, k, t_k) = hot_reclaim_setup(&t, true);
    hot_reclaim(&t, &f);
    let done = {
        let f = f.clone();
        go(move || {
            f.touch_at(k, 0, t_k);
            f.touch_at(k, 0, t_k);
        })
    };
    if !closed_within(&done, secs(5)) {
        fatalf!(t, "K's touches did not return");
    }
    if f.waiting() != 1 {
        errorf!(t, "{} keys waiting, want K", f.waiting());
    }
    let r = f.count_at(k, f.horizon, t_k);
    if r.upper < 2 && !r.saturated {
        fatalf!(t, "K reads {r:?} after two touches, want Upper >= 2");
    }
}

/// A filter with 4 hot entries on a clock that reads 1, and K promoted at
/// t0.
fn promoted_key(t: &T) -> (Filter, u64) {
    const T0: u64 = 60_000;
    let clock = TestClock::new(1);
    let f = match Filter::new(Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 4, clock: clock.func(), ..Config::default() }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    let k = mix64(1);
    for _ in 0..32 {
        // past the register's 31 events in a unit: promoted
        f.touch_at(k, 0, T0);
    }
    if f.promoted() != 1 || f.hot_in_use() != 1 {
        fatalf!(t, "K not promoted (promoted {}, in use {})", f.promoted(), f.hot_in_use());
    }
    (f, k)
}

/// TestSlotExitFreesHotEntry (claims A40): a hot key's history that its slot
/// discards past the horizon gives its entry up at once: by a touch's reset
/// (realign, with its 16-byte CAS and with its hold), by the sweep, and by an
/// insert over the expired occupant. Before, the entry stayed held, and
/// HotInUse counted it, until a promotion found no free entry and reclaimed
/// it.
#[test]
fn TestSlotExitFreesHotEntry() {
    let t = T::new("TestSlotExitFreesHotEntry");
    const T0: u64 = 60_000;
    // reset
    realign_modes(|mode| {
        let (f, k) = promoted_key(&t);
        let now = T0 + f.horizon + f.unit; // K's history is past the horizon: its touch starts afresh
        f.touch_at(k, 0, now);
        let n = f.hot_in_use();
        if n != 0 {
            fatalf!(t, "reset/{mode}: hot entries in use after K's reset: {n}, want 0");
        }
        let r = f.count_at(k, f.horizon, now);
        if r.count != 1 || r.saturated {
            fatalf!(t, "reset/{mode}: K reads {r:?} after its reset, want count 1");
        }
    });
    // sweep
    {
        let (f, k) = promoted_key(&t);
        let i = f.locate(k, fingerprint(k), tag(k));
        f.sweep_line((i as u64) / WORDS_PER_LINE, T0 + f.horizon + 1);
        if ld(f.w(i)) != 0 {
            fatalf!(t, "sweep: K's expired slot not swept");
        }
        let n = f.hot_in_use();
        if n != 0 {
            fatalf!(t, "sweep: hot entries in use after the sweep: {n}, want 0");
        }
    }
    // insert
    {
        let (f, k) = promoted_key(&t);
        let i = f.locate(k, fingerprint(k), tag(k));
        let (line, t_l) = ((i as u64) / WORDS_PER_LINE, T0 + f.horizon + 1);
        // Fill K's line's other slots, live at tL, so a key of this line takes K's.
        let mut s = 0;
        while s < WORDS_PER_LINE as isize {
            let j = (line * WORDS_PER_LINE) as isize + s;
            if j != i {
                st(f.w(j), (0x7777 << 48) | t_l);
                st(f.w(j + 1), (0x777 << TAG_SHIFT) | 1);
            }
            s += 2;
        }
        let mut j = 1u64 << 40;
        loop {
            let h = mix64(j);
            if f.primary(h) == line && fingerprint(h) != fingerprint(k) {
                f.touch_at(h, 0, t_l);
                break;
            }
            j += 1;
        }
        if f.locate(k, fingerprint(k), tag(k)) == i {
            fatalf!(t, "insert: K's expired slot not taken");
        }
        let n = f.hot_in_use();
        if n != 0 {
            fatalf!(t, "insert: hot entries in use after an insert over K's expired slot: {n}, want 0");
        }
    }
}

/// TestExpiredStashWayKeepsSharedEntry (claims A40): K, hot, is evicted, and
/// comes back at a clock that has its stashed history expired: afresh, and
/// promoted to the same entry. Another key's history then takes the way that
/// the old one had. K's entry stays: the way must not still point to it.
#[test]
fn TestExpiredStashWayKeepsSharedEntry() {
    let t = T::new("TestExpiredStashWayKeepsSharedEntry");
    if force_ct() || force_bg() {
        skip!(t, "ConstantTime and Background inserts don't install on the call path");
    }
    let clock = TestClock::new(1);
    let f = must(Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 1, clock: clock.func(), ..Config::default() });
    const T0: u64 = 200_000;
    let k = mix64(1);
    for _ in 0..32 {
        f.touch_at(k, 0, T0);
    }
    let (fp, tg) = (fingerprint(k), tag(k));
    let i = f.locate(k, fp, tg);
    if f.promoted() != 1 || i < 0 || !is_hot(ld(f.w(i + 1))) {
        fatalf!(t, "K not promoted");
    }
    let (id, w0, w1) = take_out(&f, k);
    f.stash_put(id, w0, w1, T0);
    let st = f.stash.get().expect("the stash");
    let (set, _) = st.set(id);
    let t_l = T0 + 28 * f.unit; // past reclaim
    for _ in 0..32 {
        f.touch_at(k, 0, t_l);
    }
    let i = f.locate(k, fp, tg);
    if f.promoted() != 2 || i < 0 || ld(f.w(i + 1)) != w1 {
        fatalf!(t, "K not promoted to its old entry");
    }
    let mut j = 1u64 << 40;
    loop {
        // another key of the set takes the expired way
        let h = mix64(j);
        j += 1;
        let oid = f.stash_id(h, fingerprint(h), tag(h));
        if st.set(oid).0 != set || oid == id {
            continue;
        }
        let (w1, _) = f.next_reg(0, tag(h), t_l, t_l, true);
        f.stash_put(oid, (fingerprint(h) << 48) | t_l, w1, t_l);
        break;
    }
    let n = f.hot_in_use();
    if n != 1 {
        fatalf!(t, "hot entries in use: {n}, want 1 (K's live one)");
    }
    f.touch_at(k, 0, t_l);
    let r = f.count_at(k, f.horizon, t_l);
    if r.upper < 33 {
        fatalf!(t, "K reads {r:?} after another key took its expired stash way, want Upper >= 33");
    }
}

/// The filter of the hot-add races: two lines on a clock that reads 1, in
/// the plain mode (the race is in the plain path's order of steps: TF_CT,
/// TF_BG).
fn two_line_filter(t: &T, stash: i64) -> Filter {
    let clock = TestClock::new(1);
    match Filter::with(Config { capacity: 4, horizon: MINUTE, resolution: ms(1), clock: clock.func(), stash, ..Config::default() }, |c| {
        (c.ct, c.bg) = (false, false);
    }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    }
}

/// TestHotAddAfterSpillCounts (claims A32): K is hot, its 40 events at t0.
/// K's touch T at t1, a horizon less a second later, moves word0 and reads
/// K's slot (the hot pointer). Before T adds to the entry, an insert of K2 at
/// t1 + 6 s finds both lines full and evicts K, whose entry's events are past
/// the horizon at K2's clock (the lightest slot), and with no stash spills
/// K's history to the overflow table. T's add counts by K's identity in K's
/// entry, which no slot or stash points to any more: before, it succeeded
/// there and the event was gone (case 9787 of the concurrent fuzzer).
#[test]
fn TestHotAddAfterSpillCounts() {
    let t = T::new("TestHotAddAfterSpillCounts");
    let f = Arc::new(two_line_filter(&t, -1));
    if f.lines != 2 {
        fatalf!(t, "lines {}, want 2", f.lines);
    }
    const T0: u64 = 60_000;
    let t1 = T0 + 59_000; // within a horizon of K's last touch
    let t2 = t1 + 6_000; // K's events past the horizon (their unit too)
    let fps = two_line_fps(&f, 0, 0x1100, 9);
    let k = key_at(&f, 1, fps[7], 0x5a5);
    for _ in 0..40 {
        f.touch_at(k, 0, T0);
    }
    let ks = slots_of(&f, k);
    if ks.len() != 1 || !is_hot(ld(f.w(ks[0] + 1))) {
        fatalf!(t, "setup: K in {ks:?}, not hot");
    }
    for j in 0..7u64 {
        // two events each at t1: heavier than K at t2
        let h = key_at(&f, j % 2, fps[j as usize], 0x100 + j);
        f.touch_at(h, 0, t1);
        f.touch_at(h, 0, t1);
    }
    if f.occupancy(t1) != 8 {
        fatalf!(t, "setup: occupancy {}, want 8", f.occupancy(t1));
    }
    let k2 = key_at(&f, 0, fps[8], 0x5a6);
    let i = ks[0];
    let (fired, gone) = (Arc::new(AtomicBool::new(false)), Arc::new(AtomicBool::new(false)));
    {
        let _h = {
            let (f, fired, gone) = (f.clone(), fired.clone(), gone.clone());
            set_hook(&hooks::HOT_ADDING, move |j| {
                if j != i || fired.swap(true, SeqCst) {
                    return;
                }
                f.touch_at(k2, 0, t2);
                gone.store(slots_of(&f, k).is_empty(), SeqCst);
            })
        };
        f.touch_at(k, 0, t1); // T
    }
    if !fired.load(SeqCst) || !gone.load(SeqCst) {
        fatalf!(t, "K2 did not evict K during K's hot add");
    }
    let r = f.count_at(k, f.horizon, t2);
    if r.upper < 1 && !r.saturated {
        fatalf!(t, "K reads {r:?} after a touch at t1");
    }
}

/// TestHotAddAfterStashDropCounts (claims A32): as
/// TestHotAddAfterSpillCounts, but K's history goes to the stash (one set of
/// 4 ways), and is dropped from it before T adds: K's entry holds only events
/// past the horizon, so the history weighs nothing (T's event isn't in it
/// yet), and the fourth put after it, finding no free or expired way, takes
/// K's as the lightest, with nothing to spill. T's add counted in K's entry,
/// which no slot or stash pointed to any more, and the event was gone (case
/// 9787).
#[test]
fn TestHotAddAfterStashDropCounts() {
    let t = T::new("TestHotAddAfterStashDropCounts");
    let f = Arc::new(two_line_filter(&t, 4));
    if f.lines != 2 || f.stash_n != 1 {
        fatalf!(t, "lines {}, stash sets {}; want 2, 1", f.lines, f.stash_n);
    }
    const T0: u64 = 60_000;
    let t1 = T0 + 59_000; // within a horizon of K's last touch
    let t2 = t1 + 6_000; // K's events past the horizon (their unit too)
    let fps = two_line_fps(&f, 0, 0x1100, 13);
    let k = key_at(&f, 1, fps[7], 0x5a5);
    for _ in 0..40 {
        f.touch_at(k, 0, T0);
    }
    let ks = slots_of(&f, k);
    if ks.len() != 1 || !is_hot(ld(f.w(ks[0] + 1))) {
        fatalf!(t, "setup: K in {ks:?}, not hot");
    }
    for j in 0..7u64 {
        // two events each at t1: heavier than K, and than the newcomers, at t2
        let h = key_at(&f, j % 2, fps[j as usize], 0x100 + j);
        f.touch_at(h, 0, t1);
        f.touch_at(h, 0, t1);
    }
    if f.occupancy(t1) != 8 || f.evictions() != 0 {
        fatalf!(t, "setup: occupancy {}, evictions {}; want 8, 0", f.occupancy(t1), f.evictions());
    }
    let i = ks[0];
    let id = f.stash_id(k, fingerprint(k), tag(k));
    // fired, gone, stashed, dropped
    let flags: Arc<[AtomicBool; 4]> = Default::default();
    let ev = Arc::new(AtomicU64::new(0));
    {
        let _h = {
            let (f, flags, ev, fps) = (f.clone(), flags.clone(), ev.clone(), fps.clone());
            set_hook(&hooks::HOT_ADDING, move |j| {
                if j != i || flags[0].swap(true, SeqCst) {
                    return;
                }
                // K2 evicts K (into the stash's first way); K3-K5 each evict
                // the newcomer before them (one event: lighter than the rest)
                // into the next ways; K6's eviction finds all four ways live
                // and K's the lightest.
                for n in 0..5u64 {
                    f.touch_at(key_at(&f, n % 2, fps[8 + n as usize], 0x5a6 + n), 0, t2);
                    if n == 0 {
                        flags[1].store(slots_of(&f, k).is_empty(), SeqCst);
                        flags[2].store(f.stash_get(id, t2, false).2, SeqCst);
                    }
                }
                let in_stash = f.stash_get(id, t2, false).2;
                flags[3].store(!in_stash, SeqCst);
                ev.store(f.evictions(), SeqCst);
            })
        };
        f.touch_at(k, 0, t1); // T
    }
    let [fired, gone, stashed, dropped] = [0, 1, 2, 3].map(|n| flags[n].load(SeqCst));
    let ev = ev.load(SeqCst);
    if !fired || !gone || !stashed || !dropped || ev != 5 {
        fatalf!(t, "during K's hot add: K evicted {gone}, stashed {stashed}, then dropped {dropped}; evictions {ev}, want 5");
    }
    let r = f.count_at(k, f.horizon, t2);
    if r.upper < 1 && !r.saturated {
        fatalf!(t, "K reads {r:?} after a touch at t1");
    }
}

/// TestSpillOfForeignHotEntryIsNotLost: without an overflow table, a stash
/// drop whose hot entry is no longer the history's own (reclaimed past the
/// horizon, as a restore's hotGone treats it, or already spilled) has nothing
/// left to lose: Lost and the Degraded window stay as they were, as with the
/// overflow table. A history that is its own is still lost.
#[test]
fn TestSpillOfForeignHotEntryIsNotLost() {
    let t = T::new("TestSpillOfForeignHotEntryIsNotLost");
    let clock = TestClock::new(1);
    let f = match Filter::new(Config {
        capacity: 1000,
        horizon: MINUTE,
        resolution: ms(1),
        overflow: -1,
        hot: 4,
        clock: clock.func(),
        ..Config::default()
    }) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    f.hot_table(); // entry 1, never handed out, is no one's
    const NOW: u64 = 60_000;
    let k = mix64(7);
    let (fp, tg) = (fingerprint(k), tag(k));
    let (id, w0) = (f.stash_id(k, fp, tg), (fp << 48) | NOW);
    let foreign = (tg << TAG_SHIFT) | (1 << HOT_IDX_SHIFT);
    if !is_hot(foreign) {
        fatalf!(t, "not a hot pointer");
    }
    spill_at(&f, id, w0, foreign, NOW);
    if f.lost() != 0 || f.lost_recently(NOW) {
        fatalf!(t, "a drop whose hot entry is another's: Lost {}, lost recently {}; want 0, false", f.lost(), f.lost_recently(NOW));
    }
    let (own, _) = f.next_reg(0, tg, NOW, NOW, true);
    spill_at(&f, id, w0, own, NOW);
    if f.lost() != 1 || !f.lost_recently(NOW) {
        fatalf!(t, "a drop of a history with one event: Lost {}, lost recently {}; want 1, true", f.lost(), f.lost_recently(NOW));
    }
}

/// hotRig: a filter with one hot entry, and K hot in it from 40 events at t0,
/// in the first slot of line. Inserts install on the call path (TF_CT, TF_BG).
fn hot_rig(t: &T, line: u64, t0: u64) -> (Filter, u64) {
    let clock = TestClock::new(1);
    let cfg = Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 1, clock: clock.func(), ..Config::default() };
    let f = Filter::with(cfg, |c| (c.ct, c.bg) = (false, false)).unwrap_or_else(|e| panic!("New: {e}"));
    let k = key_at(&f, line, two_line_fps(&f, line, 0x7100, 1)[0], 0x5a5);
    for _ in 0..40 {
        f.touch_at(k, 0, t0); // past the register's 31 events in a unit: promoted
    }
    let ks = slots_of(&f, k);
    if ks.len() != 1 || ks[0] != (line * WORDS_PER_LINE) as isize || f.promoted() != 1 {
        fatalf!(t, "setup: K in {}, promoted {}", gov(&ks), f.promoted());
    }
    (f, k)
}

/// wantCount: K's events, n of them in the window, are all in its answer.
fn want_count(t: &T, what: &str, f: &Filter, k: u64, window: u64, now: u64, n: i64) {
    let r = f.count_at(k, window, now);
    if !r.saturated && r.upper < n {
        errorf!(t, "{what}: K reads {} after {n} events: Upper below the truth", show(&r));
    }
    if let Some(bad) = hot_refs(f) {
        errorf!(t, "{what}: {bad}");
    }
}

/// TestSlotExitKeepsReturnedKeysEntry (claims A53): K's hot history is past
/// the horizon, and N's insert takes K's slot, or relocates M over it, or a
/// touch of K resets it, or the sweep clears it. As the slot's exit closes K's
/// hot entry, K comes back on another thread: 100 events, which promote it to the same entry,
/// reclaimed and given to K again. They must wait for the close. Closed after
/// that, the entry already held K's new history, and K's next touch started
/// afresh: K read 6 for its 106 events, with nothing in the answer to say so
/// (the picture of case 2043 of the concurrent fuzzer).
#[test]
fn TestSlotExitKeepsReturnedKeysEntry() {
    let t = T::new("TestSlotExitKeepsReturnedKeysEntry");
    for by in ["insert", "relocate", "reset", "sweep"] {
        realign_modes(|mode| slot_exit_keeps_returned_keys_entry(&t, &format!("{by}/{mode}"), by));
    }
}

fn slot_exit_keeps_returned_keys_entry(t: &T, what: &str, by: &str) {
    const P: u64 = 7;
    const T0: u64 = 61_000;
    let mut line = P; // K's
    let g = new_minute_filter(1000);
    let m = key_at(&g, P, two_line_fps(&g, P, 0x7300, 1)[0], 0x5a7);
    if by == "relocate" {
        line = g.alt(P, fingerprint(m)); // M's other line
    }
    let (f, k) = hot_rig(t, line, T0);
    let f = Arc::new(f);
    let t1 = T0 + f.horizon + 4 * f.unit; // K's history past the horizon, and its entry past reclaim
    let i = slots_of(&f, k)[0];
    let ma = f.alt(P, fingerprint(m));
    let fn_ = two_line_fps(&f, P, 0x7200, 64).into_iter().find(|&c| f.alt(P, c) != ma).unwrap(); // N's other line isn't M's
    let mut n = key_at(&f, P, fn_, 0x5a6);
    if by == "relocate" {
        // N's lines full, M first in line P, its other line K's
        f.touch_at(m, 0, t1);
        let b = f.alt(P, fn_);
        for (j, l) in [P, P, P, b, b, b, b].into_iter().enumerate() {
            f.touch_at(key_at(&f, l, 0x7400 + j as u64, 0x100 + j as u64), 0, t1);
        }
    } else if by == "reset" {
        n = k;
    }
    let back: Arc<Mutex<Option<Done>>> = Arc::default();
    let early = Arc::new(AtomicBool::new(false));
    let hook = set_hook(&hooks::HOT_DROPPING, {
        let (f, back, early) = (f.clone(), back.clone(), early.clone());
        move |()| {
            let mut b = back.lock().unwrap();
            if b.is_none() {
                let f = f.clone();
                let done = during(move || {
                    for _ in 0..100 {
                        f.touch_at(k, 0, t1);
                    }
                });
                early.store(closed_within(&done, ms(0)), SeqCst);
                *b = Some(done);
            }
        }
    });
    if by == "sweep" {
        f.sweep_line(line, t1);
    } else {
        f.touch_at(n, 0, t1);
    }
    let Some(done) = back.lock().unwrap().take() else {
        fatalf!(t, "{what}: K's old entry was not closed");
    };
    if early.load(SeqCst) {
        errorf!(t, "{what}: K's 100 events did not wait for the close of its old entry");
    }
    wait_for(t, &done, "K's return");
    drop(hook);
    let sm = slots_of(&f, m);
    if by == "relocate" && (sm.len() != 1 || sm[0] != i) {
        fatalf!(t, "{what}: M in {}, not relocated over K", gov(&sm));
    }
    for _ in 0..6 {
        f.touch_at(k, 0, t1);
    }
    want_count(t, what, &f, k, 1, t1, 106);
}

/// TestSlotExitAfterStalledTouches (claims A53): two touches of K, hot, each
/// move its slot's last touch on and stall before they add to its entry. The
/// slot then expires, 46 units after the entry's newest event, and N takes it.
/// K comes back by a caller 6 units behind the slot's last touch: the entry,
/// past reclaim by its clock too, is K's again, and its events are older than
/// that last touch. No comparison of times tells the two uses of the entry
/// apart; the order does: K's return waits for the close.
#[test]
fn TestSlotExitAfterStalledTouches() {
    let t = T::new("TestSlotExitAfterStalledTouches");
    realign_modes(|mode| {
        const P: u64 = 7;
        const T0: u64 = 61_000;
        let (f, k) = hot_rig(&t, P, T0);
        let f = Arc::new(f);
        let u = f.unit;
        let at = move |units: u64| T0 + units * u;
        let n = key_at(&f, P, two_line_fps(&f, P, 0x7200, 1)[0], 0x5a6);
        let back: Arc<Mutex<Option<Done>>> = Arc::default();
        let _drop = set_hook(&hooks::HOT_DROPPING, {
            let (f, back) = (f.clone(), back.clone());
            move |()| {
                let mut b = back.lock().unwrap();
                if b.is_none() {
                    let f = f.clone();
                    *b = Some(during(move || {
                        for _ in 0..100 {
                            f.touch_at(k, 0, at(40));
                        }
                    }));
                }
            }
        });
        let stalled = Arc::new(AtomicU64::new(0));
        let returned = Arc::new(AtomicBool::new(false));
        let _add = set_hook(&hooks::HOT_ADDING, {
            let (f, back, stalled, returned) = (f.clone(), back.clone(), stalled.clone(), returned.clone());
            move |_| match stalled.fetch_add(1, SeqCst) {
                0 => {
                    f.touch_at(k, 0, at(46)); // the second
                }
                1 => {
                    hooks::HOT_ADDING.clear();
                    f.touch_at(n, 0, at(71));
                    if let Some(done) = back.lock().unwrap().take() {
                        returned.store(closed_within(&done, secs(5)), SeqCst);
                    }
                }
                _ => {}
            }
        });
        f.touch_at(k, 0, at(23)); // the first
        if stalled.load(SeqCst) != 2 || !returned.load(SeqCst) {
            fatalf!(t, "{mode}: {} touches stalled, K back {}", stalled.load(SeqCst), returned.load(SeqCst));
        }
        for _ in 0..6 {
            f.touch_at(k, 0, at(46));
        }
        want_count(&t, mode, &f, k, 10 * u, at(46), 107); // without the touch at 23
    });
}

/// fillStashSet puts four histories heavier than K's, live at now, in K's set.
fn fill_stash_set(f: &Filter, id: u64, now: u64) {
    let p = f.alloc_stash();
    let (set, _) = p.set(id);
    let (mut j, mut put) = (1u64 << 40, 0);
    while put < STASH_WAYS {
        let h = mix64(j);
        j += 1;
        let oid = f.stash_id(h, fingerprint(h), tag(h));
        if p.set(oid).0 != set || oid == id {
            continue;
        }
        f.stash_put(oid, (fingerprint(h) << 48) | SAT_BIT | now, (tag(h) << TAG_SHIFT) | pack(&FULL), now);
        put += 1;
    }
}

/// A register full in every bucket, and its events.
const FULL: [u64; 7] = [31, 31, 63, 127, 255, 255, 511];
const FULL_COUNT: i64 = 31 + 31 + 63 + 127 + 255 + 255 + 511;

/// K's identity and words, its slot emptied.
fn take_out(f: &Filter, k: u64) -> (u64, u64, u64) {
    let i = slots_of(f, k)[0];
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1)));
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    (f.stash_id(k, fingerprint(k), tag(k)), w0, w1)
}

/// TestStashDiscardFreesHotEntry (claims A53): K's hot history leaves its slot
/// for the stash, or waits for a slot, and is discarded there past the
/// horizon: another key's history takes its way, K comes back afresh or is
/// stashed again, or the placer finds it expired. Or it is never kept: a newer
/// history of K is there, or it has expired on the way to a full set. Its entry
/// is given up at once, as a slot's is. Before, it stayed held until a reclaim, and a touch
/// that had found K's slot added to it there, where nothing pointed.
#[test]
fn TestStashDiscardFreesHotEntry() {
    let t = T::new("TestStashDiscardFreesHotEntry");
    const T0: u64 = 200_000;
    for by in ["another key", "return", "stashed again", "wait", "wait return", "placer", "newer", "full"] {
        let (mut f, k) = hot_rig(&t, 7, T0);
        let t_l = T0 + f.horizon + 1;
        let (fp, tg) = (fingerprint(k), tag(k));
        let (id, w0, w1) = take_out(&f, k);
        let (r1, _) = f.next_reg(0, tg, t_l, t_l, true);
        match by {
            "wait" | "wait return" => {
                f.tweak(|c| (c.bg, c.bg_manual) = (true, true));
                f.stash_wait(id, w0, w1, T0);
            }
            "placer" => f.stash_put_as(id, w0, w1, T0, true),
            "newer" => {
                f.stash_put(id, (fp << 48) | t_l, r1, t_l);
                f.stash_put(id, w0, w1, T0);
            }
            "full" => {
                fill_stash_set(&f, id, t_l);
                f.stash_put(id, w0, w1, t_l);
            }
            _ => f.stash_put(id, w0, w1, T0),
        }
        if let Some(bad) = hot_refs(&f) {
            fatalf!(t, "{by}: {bad}");
        }
        match by {
            "another key" => fill_stash_set(&f, id, t_l),
            "return" | "wait return" => {
                f.raise_stash_until(t_l); // another key's stashed history is live: the stash is read
                f.touch_at(k, 0, t_l);
            }
            "stashed again" => f.stash_put(id, (fp << 48) | t_l, r1, t_l),
            "wait" => {
                f.stash_wait(id, (fp << 48) | t_l, r1, t_l);
            }
            "newer" | "full" => {}
            _ => {
                let p = f.stash.get().unwrap();
                for s in 0..p.e.len() as u64 / STASH_WAYS {
                    f.place_set(p, s, t_l);
                }
            }
        }
        if f.hot_in_use() != 0 {
            errorf!(t, "{by}: hot entries in use: {}, want 0", f.hot_in_use());
        }
        if let Some(bad) = hot_refs(&f) {
            errorf!(t, "{by}: {bad}");
        }
    }
}

/// TestReclaimForgetsStashWay (claims A53): K, hot, is evicted, and comes back
/// by a caller whose clock has its stashed history expired: afresh, and
/// promoted to the same entry, reclaimed. The way was left in the stash,
/// pointing to the entry, and to a caller 27 units behind it was still live:
/// one that needed the way spilled it and closed K's new entry. K read 6 for
/// 46 events. The reclaim now clears the way.
#[test]
fn TestReclaimForgetsStashWay() {
    let t = T::new("TestReclaimForgetsStashWay");
    const T0: u64 = 200_000;
    let (f, k) = hot_rig(&t, 7, T0);
    let (id, w0, w1) = take_out(&f, k);
    f.stash_put(id, w0, w1, T0);
    let t1 = T0 + 28 * f.unit;
    for _ in 0..40 {
        f.touch_at(k, 0, t1);
    }
    if f.promoted() != 2 || f.hot_in_use() != 1 {
        fatalf!(t, "K back, promoted {}, in use {}", f.promoted(), f.hot_in_use());
    }
    fill_stash_set(&f, id, T0 + f.unit);
    for _ in 0..6 {
        f.touch_at(k, 0, t1);
    }
    want_count(&t, "K back", &f, k, 1, t1, 46);
}

/// TestReclaimedEntryIsNotStashed (claims A53): N evicts K, hot. After N takes
/// K's words and before it stashes them, a promotion of K2 by a faster caller
/// reclaims K's entry: no way points to it yet, so the reclaim has none to
/// clear. The stash must not keep K's pointer: once the entry was K's again,
/// the way would share it.
#[test]
fn TestReclaimedEntryIsNotStashed() {
    let t = T::new("TestReclaimedEntryIsNotStashed");
    const P: u64 = 7;
    const T0: u64 = 200_000;
    let (f, k) = hot_rig(&t, P, T0);
    let f = Arc::new(f);
    let (i, id) = (slots_of(&f, k)[0], f.stash_id(k, fingerprint(k), tag(k)));
    let n = key_at(&f, P, two_line_fps(&f, P, 0x7200, 1)[0], 0x5a6);
    let k2 = key_at(&f, 100, two_line_fps(&f, 100, 0x7500, 1)[0], 0x5a8);
    let fired = Arc::new(AtomicBool::new(false));
    let hook = set_hook(&hooks::INSTALLING, {
        let (f, fired) = (f.clone(), fired.clone());
        move |j| {
            if j == i && !fired.swap(true, SeqCst) {
                for _ in 0..40 {
                    f.touch_at(k2, 0, T0 + 28 * f.unit);
                }
            }
        }
    });
    let (vw0, vw1) = (ld(f.w(i)), ld(f.w(i + 1)));
    let got = f.evict(P, (fingerprint(n) << 48) | T0, (tag(n) << TAG_SHIFT) | 1, T0, n >> (64 - CLAIM_STRIPE_BITS), None, i, vw0, vw1, None);
    drop(hook);
    if got != i || !fired.load(SeqCst) {
        fatalf!(t, "N did not evict K");
    }
    if f.promoted() != 2 || f.hot_gone(f.stash_id(k2, fingerprint(k2), tag(k2)), ld(f.w(slots_of(&f, k2)[0] + 1))) {
        fatalf!(t, "K2 does not have K's entry");
    }
    if let Some(p) = f.stash.get() {
        let (base, _) = p.set(id);
        for e in (base..base + STASH_WAYS as usize).map(|j| p.get(j)) {
            if e.id == id {
                errorf!(t, "the stash keeps K's pointer {:#x} to an entry that is K2's", e.w1);
            }
        }
    }
    if let Some(bad) = hot_refs(&f) {
        errorf!(t, "{bad}");
    }
}

/// TestReclaimedEntryStopsWaiting (claims A53): K, hot, waits for a slot, and a
/// promotion of K2 by a faster caller reclaims its entry: while a touch that
/// took K out of the wait room holds its words, to put them back, or while the
/// placer does, K's way marked busy, and another key takes the slot it found.
/// The reclaim can't clear the way, so K's pointer must not go back to it.
#[test]
fn TestReclaimedEntryStopsWaiting() {
    let t = T::new("TestReclaimedEntryStopsWaiting");
    const P: u64 = 7;
    const T0: u64 = 200_000;
    for by in ["touch", "placer"] {
        let (f, k) = hot_rig(&t, P, T0);
        let f = Arc::new(f);
        let i = slots_of(&f, k)[0];
        let (id, w0, w1) = take_out(&f, k);
        let k2 = key_at(&f, 100, two_line_fps(&f, 100, 0x7500, 1)[0], 0x5a8);
        let reclaim = move |f: &Filter| {
            for _ in 0..40 {
                f.touch_at(k2, 0, T0 + 28 * f.unit);
            }
        };
        if by == "touch" {
            reclaim(&f);
            f.stash_wait(id, w0, w1, T0);
        } else {
            f.stash_wait(id, w0, w1, T0);
            let n = key_at(&f, P, two_line_fps(&f, P, 0x7200, 1)[0], 0x5a6);
            let _hook = set_hook(&hooks::PLACING, {
                let f = f.clone();
                move |()| {
                    hooks::PLACING.clear();
                    reclaim(&f);
                    f.touch_at(n, 0, T0);
                }
            });
            f.place_next(f.room.get(), T0);
            let s = slots_of(&f, n);
            if s.len() != 1 || s[0] != i {
                fatalf!(t, "{by}: N in {}, want slot {i}", gov(&s));
            }
        }
        if f.promoted() != 2 || !slots_of(&f, k).is_empty() {
            fatalf!(t, "{by}: promoted {}, K in {}", f.promoted(), gov(&slots_of(&f, k)));
        }
        let p = f.room.get().expect("the wait room");
        let (base, _) = p.set(id);
        for e in (base..base + STASH_WAYS as usize).map(|j| p.get(j)) {
            if e.id == id {
                errorf!(t, "{by}: the wait room keeps K's pointer {:#x} to an entry that is K2's", e.w1);
            }
        }
        if let Some(bad) = hot_refs(&f) {
            errorf!(t, "{by}: {bad}");
        }
        let n = f.deferred.load(SeqCst);
        if n != 0 {
            errorf!(t, "{by}: {n} keys wait, want 0");
        }
    }
}

/// TestStaleAddWaitsForPromotion (claims A53): a touch T of K, hot, moves its
/// slot's last touch and stalls before it adds to K's entry, which K2 then
/// reclaims and gives back by a demotion. K, its register full again, takes
/// the same entry for a promotion, and before word1 points to it T resumes and
/// N moves K to its other line: the promotion fails and gives the entry back.
/// T's add must not be in it. It found the entry K's and added, and its event
/// went with the entry: K read 32 for 33 events.
#[test]
fn TestStaleAddWaitsForPromotion() {
    let t = T::new("TestStaleAddWaitsForPromotion");
    realign_modes(|mode| {
        const P: u64 = 7;
        const T0: u64 = 61_000;
        let (f, k) = hot_rig(&t, P, T0);
        let f = Arc::new(f);
        let u = f.unit;
        let at = move |units: u64| T0 + units * u;
        let (release, stalled) = (Signal::new(), Arc::new(AtomicBool::new(false)));
        let _add = set_hook(&hooks::HOT_ADDING, {
            let (release, stalled) = (release.clone(), stalled.clone());
            move |_| {
                if !stalled.swap(true, SeqCst) {
                    release.wait();
                }
            }
        });
        let stale = {
            let f = f.clone();
            during(move || {
                f.touch_at(k, 0, at(23)); // T
            })
        };
        if !stalled.load(SeqCst) {
            fatalf!(t, "{mode}: T did not reach K's entry");
        }
        let k2 = key_at(&f, 100, two_line_fps(&f, 100, 0x7500, 1)[0], 0x5a8);
        for _ in 0..40 {
            f.touch_at(k2, 0, at(27));
        }
        f.touch_at(k2, 0, at(34));
        if f.promoted() != 2 || f.hot_in_use() != 0 {
            fatalf!(t, "{mode}: K2 promoted {}, in use {}: not reclaimed and demoted", f.promoted(), f.hot_in_use());
        }
        let a = f.alt(P, fingerprint(k));
        let fn_ = two_line_fps(&f, P, 0x7200, 64).into_iter().find(|&c| f.alt(P, c) != a).unwrap();
        let (b, n) = (f.alt(P, fn_), key_at(&f, P, fn_, 0x5a6));
        for (j, l) in [P, P, P, b, b, b, b].into_iter().enumerate() {
            // N's lines full, K's other line empty
            f.touch_at(key_at(&f, l, 0x7300 + j as u64, 0x100 + j as u64), 0, at(34));
        }
        for _ in 0..31 {
            f.touch_at(k, 0, at(34));
        }
        let taken = Arc::new(AtomicBool::new(false));
        let stale = Arc::new(Mutex::new(stale));
        let _take = set_hook(&hooks::HOT_TAKEN, {
            let (f, taken, stale) = (f.clone(), taken.clone(), stale.clone());
            move |_| {
                if !taken.swap(true, SeqCst) {
                    release.close();
                    closed_within(&stale.lock().unwrap(), ms(20));
                    f.touch_at(n, 0, at(34));
                }
            }
        });
        f.touch_at(k, 0, at(34));
        let ks = slots_of(&f, k);
        if !taken.load(SeqCst) || ks.len() != 1 || (ks[0] as u64) / WORDS_PER_LINE != a {
            fatalf!(t, "{mode}: K in {}, taken {}: N did not move it during its promotion", gov(&ks), taken.load(SeqCst));
        }
        wait_for(&t, &stale.lock().unwrap(), "T");
        want_count(&t, mode, &f, k, 20 * u, at(34), 33);
    });
}

/// TestDemotionChecksSlot (claims A53): a touch of K adds to K's entry with
/// the slot it found K in, where a key of K's tag now has a pointer to the same
/// entry, left from before the entry was K's. The add starts a unit with counts
/// that fit a register, and hands them back to the slot: only if it is K's. It
/// compared word1 alone, and K's history went to the other key.
#[test]
fn TestDemotionChecksSlot() {
    let t = T::new("TestDemotionChecksSlot");
    realign_modes(|mode| {
        const T0: u64 = 61_000;
        let (f, k) = hot_rig(&t, 7, T0);
        let (i, now) = (slots_of(&f, k)[0], T0 + 7 * f.unit);
        let o = key_at(&f, 100, two_line_fps(&f, 100, 0x7500, 1)[0], tag(k));
        f.touch_at(o, 0, now);
        let j = slots_of(&f, o)[0];
        let w1 = ld(f.w(i + 1));
        st(f.w(j + 1), w1);
        // a touch of K (in slot i) at now that found it in slot j before
        st(f.w(i), (ld(f.w(i)) & !TS_MASK) | now);
        if !f.hot_add(w1, f.stash_id(k, fingerprint(k), tag(k)), now, j, ld(f.w(i)) >> 47) {
            fatalf!(t, "{mode}: the add found the entry not K's");
        }
        let w = ld(f.w(j + 1));
        if !is_hot(w) {
            errorf!(t, "{mode}: K's counts were handed to the other key's slot: {w:#x}");
        }
        want_count(&t, mode, &f, k, f.horizon, now, 41);
    });
}

/// TestStaleAddKeepsPromotedEntry (claims A53): a touch T of K finds K's entry
/// another key's (K2 reclaimed it) and stalls before a register replaces the
/// pointer. K2 gives the entry back, and touches of K in the same tick replace
/// the pointer, count, and promote K to the same entry: both words of the slot
/// are again what T read, but the entry is K's. T took it for the dead one and
/// closed it: K read 1 for 41 events.
#[test]
fn TestStaleAddKeepsPromotedEntry() {
    let t = T::new("TestStaleAddKeepsPromotedEntry");
    realign_modes(|mode| {
        const T0: u64 = 61_000;
        let (f, k) = hot_rig(&t, 7, T0);
        let f = Arc::new(f);
        let w1 = ld(f.w(slots_of(&f, k)[0] + 1));
        let k2 = key_at(&f, 100, two_line_fps(&f, 100, 0x7500, 1)[0], 0x5a8);
        for _ in 0..40 {
            f.touch_at(k2, 0, T0 + 27 * f.unit);
        }
        let (stalled, again) = (Arc::new(AtomicBool::new(false)), Arc::new(AtomicU64::new(0)));
        let _hook = set_hook(&hooks::UNPOINTING, {
            let (f, stalled, again) = (f.clone(), stalled.clone(), again.clone());
            move |_| {
                if stalled.swap(true, SeqCst) {
                    return;
                }
                f.touch_at(k2, 0, T0 + 34 * f.unit); // its entry handed back
                for _ in 0..40 {
                    f.touch_at(k, 0, T0);
                }
                again.store(ld(f.w(slots_of(&f, k)[0] + 1)), SeqCst);
            }
        });
        f.touch_at(k, 0, T0); // T
        if !stalled.load(SeqCst) {
            fatalf!(t, "{mode}: T did not find K's entry another key's");
        }
        if again.load(SeqCst) != w1 {
            errorf!(t, "{mode}: setup: word1 {:#x}, want {w1:#x} again", again.load(SeqCst));
        }
        want_count(&t, mode, &f, k, 1, T0, 41);
    });
}

/// fullRig: K2 hot in the one entry, and K with a register that is full in
/// every bucket, nothing spilled yet, all at t0.
fn full_rig(t: &T, t0: u64) -> (Filter, u64, u64) {
    let (f, k2) = hot_rig(t, 100, t0);
    let k = key_at(&f, 7, two_line_fps(&f, 7, 0x7500, 1)[0], 0x5a8);
    f.touch_at(k, 0, t0);
    let i = slots_of(&f, k)[0];
    st(f.w(i + 1), (ld(f.w(i + 1)) & !REG_MASK) | pack(&FULL));
    (f, k, k2)
}

/// TestPromotionSeesSpill (claims A54): K's register is full, and two touches
/// overflow it, T1 with no entry free and T2 promoting K. T1 can't count its
/// event and sets the saturated bit instead; the entry must not go in without
/// it. First T1 stalls before it sets the bit, and T2's entry is in by then: T1
/// must look again. Then T2 stalls between its entry and word1, and T1 sets the
/// bit: T2's entry, copied without it, must not go in. K read 1274 for 1275
/// events, not Saturated.
#[test]
fn TestPromotionSeesSpill() {
    let t = T::new("TestPromotionSeesSpill");
    for first in ["promotion", "spill"] {
        realign_modes(|mode| {
            const T0: u64 = 61_000;
            let (f, k, k2) = full_rig(&t, T0);
            let f = Arc::new(f);
            let free = move |f: &Filter| f.touch_at(k2, 0, T0 + 7 * f.unit); // K2's entry handed back
            let other = Arc::new(AtomicBool::new(false));
            if first == "spill" {
                free(&f);
            }
            let hook = set_hook(if first == "promotion" { &hooks::BUMPING } else { &hooks::HOT_TAKEN }, {
                let (f, other) = (f.clone(), other.clone());
                move |_| {
                    if !other.swap(true, SeqCst) {
                        if first == "promotion" {
                            free(&f);
                        }
                        f.touch_at(k, 0, T0); // T2, or T1
                    }
                }
            });
            f.touch_at(k, 0, T0);
            drop(hook);
            if !other.load(SeqCst) || f.promoted() < 2 || f.hot_refused() == 0 {
                fatalf!(t, "{first}/{mode}: other touch {}, promoted {}, refused {}", other.load(SeqCst), f.promoted(), f.hot_refused());
            }
            want_count(&t, &format!("{first}/{mode}"), &f, k, f.horizon, T0, FULL_COUNT + 2);
        });
    }
}

/// TestPromotionChecksUnit (claims A54): K is so fast that its register is
/// full within every unit, with no entry free. One comes free, and a touch T
/// of K takes it, copies the register, and stalls over the start of the next
/// unit. 1300 events there fill the register again: word1 is what T copied, bit
/// for bit, and stands for another unit. T's entry, dated to the old one, must
/// not go in: K read 32 for the new unit's 1300 events, not Saturated.
#[test]
fn TestPromotionChecksUnit() {
    let t = T::new("TestPromotionChecksUnit");
    realign_modes(|mode| {
        const T0: u64 = 61_000;
        let (f, k, k2) = full_rig(&t, T0);
        let f = Arc::new(f);
        let i = slots_of(&f, k)[0];
        f.touch_at(k, 0, T0); // spilled: Saturated
        f.touch_at(k2, 0, T0 + 7 * f.unit); // its entry handed back
        let w1 = ld(f.w(i + 1));
        let (stalled, again) = (Arc::new(AtomicBool::new(false)), Arc::new(AtomicU64::new(0)));
        let hook = set_hook(&hooks::HOT_TAKEN, {
            let (f, stalled, again) = (f.clone(), stalled.clone(), again.clone());
            move |_| {
                if !stalled.swap(true, SeqCst) {
                    for _ in 0..1300 {
                        f.touch_at(k, 0, T0 + f.unit);
                    }
                    again.store(ld(f.w(i + 1)), SeqCst);
                }
            }
        });
        f.touch_at(k, 0, T0); // T
        drop(hook);
        if !stalled.load(SeqCst) {
            fatalf!(t, "{mode}: T was not promoting K");
        }
        if again.load(SeqCst) != w1 {
            errorf!(t, "{mode}: setup: word1 {:#x}, want {w1:#x} again", again.load(SeqCst));
        }
        want_count(&t, mode, &f, k, 1, T0 + f.unit, 1300);
    });
}

/// TestClearSatChecksRegister (claims A54): K's saturated bit is left over
/// from a bucket that has aged out. A touch C finds no bucket hot and stalls
/// before it clears the bit. Two touches fill the newest bucket and spill: the
/// second finds the bit set and leaves it so. C's clear must not take it: K
/// read 31 for the unit's 32 events, not Saturated.
#[test]
fn TestClearSatChecksRegister() {
    let t = T::new("TestClearSatChecksRegister");
    realign_modes(|mode| {
        const T0: u64 = 61_000;
        let mut f = new_minute_filter(1000);
        f.tweak(|c| c.hot_n = 0);
        let f = Arc::new(f);
        let k = key_at(&f, 7, two_line_fps(&f, 7, 0x7100, 1)[0], 0x5a5);
        for _ in 0..29 {
            f.touch_at(k, 0, T0);
        }
        f.w(slots_of(&f, k)[0]).fetch_or(SAT_BIT, SeqCst);
        let stalled = Arc::new(AtomicBool::new(false));
        let hook = set_hook(&hooks::CLEARING, {
            let (f, stalled) = (f.clone(), stalled.clone());
            move |_| {
                if !stalled.swap(true, SeqCst) {
                    f.touch_at(k, 0, T0);
                    f.touch_at(k, 0, T0);
                }
            }
        });
        f.touch_at(k, 0, T0); // C
        drop(hook);
        if !stalled.load(SeqCst) {
            fatalf!(t, "{mode}: C did not clear the bit");
        }
        want_count(&t, mode, &f, k, 1, T0, 32);
    });
}

/// TestSnapshotForgetsSharedWay (claims A53): a snapshot of a version that
/// left a way pointing to the entry K's slot uses, or to another key's, is read
/// without it. So is a way whose identity no line has, which no filter writes.
#[test]
fn TestSnapshotForgetsSharedWay() {
    let t = T::new("TestSnapshotForgetsSharedWay");
    const T0: u64 = 200_000;
    let (f, k) = hot_rig(&t, 7, T0);
    let i = slots_of(&f, k)[0];
    let (w0, w1) = ((ld(f.w(i)) & !DISP_BIT) - 10, ld(f.w(i + 1)));
    let id = f.stash_id(k, fingerprint(k), tag(k));
    let p = f.alloc_stash();
    p.put(p.set(id).0 + 1, StashEntry { id, w0, w1 }); // K's own, shared
    p.put(0, StashEntry { id: id ^ 1, w0, w1: w1 ^ (1 << TAG_SHIFT) });
    if hot_refs(&f).is_none() {
        fatalf!(t, "setup: the state is sound");
    }
    let mut buf = Vec::new();
    if let Err(e) = f.write_to(&mut buf) {
        fatalf!(t, "{e}");
    }
    let clock = TestClock::new(1);
    let cfg = Config { capacity: 1000, horizon: MINUTE, resolution: ms(1), hot: 1, clock: clock.func(), ..Config::default() };
    let g = Filter::with(cfg, |c| (c.ct, c.bg) = (false, false)).unwrap_or_else(|e| panic!("New: {e}"));
    if let Err(e) = g.read_from(&mut &buf[..]) {
        fatalf!(t, "{e}");
    }
    if let Some(bad) = hot_refs(&g) {
        errorf!(t, "after the load: {bad}");
    }
    let (r, w) = (g.count_at(k, g.horizon, T0), f.count_at(k, f.horizon, T0));
    if show(&r) != show(&w) {
        errorf!(t, "K reads {} after the load, {} before", show(&r), show(&w));
    }
    let wild = (f.lines << 28) | (id & ((1 << 28) - 1));
    f.hot.get().unwrap().e[hot_idx(w1) as usize].id.store(wild, SeqCst);
    p.put(0, StashEntry { id: wild, w0, w1 });
    let mut buf = Vec::new();
    if let Err(e) = f.write_to(&mut buf) {
        fatalf!(t, "{e}");
    }
    if let Err(e) = g.read_from(&mut &buf[..]) {
        fatalf!(t, "{e}");
    }
    let bad = hot_refs(&g);
    if bad.is_some() || g.hot_in_use() != 0 {
        errorf!(t, "after the load of a way of no line's: {}, in use {}", bad.unwrap_or_default(), g.hot_in_use());
    }
}

/// An event before a hot entry's onset in its unit (a caller whose clock is
/// behind) lowers the onset, as it does a register's
/// (docs/specification/format.md).
#[test]
fn TestHotOnsetLowered() {
    let t = T::new("TestHotOnsetLowered");
    for n in [3u64, 60] {
        // a register, a hot entry
        let f = new_test(1000, MINUTE);
        let (h, at) = (mix64(1), 100 * f.unit);
        for _ in 0..n {
            f.touch_at(h, f.horizon, at + f.unit * 12 / 16);
        }
        f.touch_at(h, f.horizon, at + f.unit * 4 / 16);
        let (fp, tg) = (fingerprint(h), tag(h));
        let (_, w0, w1) = f.lookup_stable(h, fp, tg, false);
        let (v, ok) = f.view_of(f.stash_id(h, fp, tg), w1, w0 & TS_MASK);
        let want = f.onset_of(at + f.unit * 4 / 16, 100);
        if !ok || is_hot(w1) != (n > 31) || v.on != want || v.c[0] != n + 1 {
            errorf!(t, "{n} touches, then an earlier one: hot {}, onset {} (want {want}), count {}", is_hot(w1), v.on, v.c[0]);
        }
    }
}

/// The same through miss: a hot key back from the stash, restored by a caller
/// whose clock is behind its last touch, lowers its entry's onset too.
#[test]
fn TestHotOnsetLoweredOnRestore() {
    let t = T::new("TestHotOnsetLoweredOnRestore");
    let f = new_test(1000, MINUTE);
    let (h, at) = (mix64(1), 100 * f.unit);
    for _ in 0..60 {
        f.touch_at(h, f.horizon, at + f.unit * 12 / 16);
    }
    let (fp, tg) = (fingerprint(h), tag(h));
    let (i, w0, w1) = f.lookup_stable(h, fp, tg, false);
    if i < 0 || !is_hot(w1) {
        fatalf!(t, "slot {i}, hot {}: want a hot entry in the table", is_hot(w1));
    }
    f.stash_put(f.stash_id(h, fp, tg), w0, w1, at + f.unit * 12 / 16);
    f.words[i as usize].store(0, SeqCst);
    f.words[i as usize + 1].store(0, SeqCst);
    f.touch_at(h, f.horizon, at + f.unit * 4 / 16);
    let (_, w0, w1) = f.lookup_stable(h, fp, tg, false);
    let (v, ok) = f.view_of(f.stash_id(h, fp, tg), w1, w0 & TS_MASK);
    let want = f.onset_of(at + f.unit * 4 / 16, 100);
    if !ok || !is_hot(w1) || v.on != want || v.c[0] != 61 {
        errorf!(t, "restored: hot {}, onset {} (want {want}), count {} (want 61)", is_hot(w1), v.on, v.c[0]);
    }
}
