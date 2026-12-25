//! drip_hotlegs_test.go (build tag tfdrip: the feature here), lab/sw-2026-11,
//! W11: the hot restore's legs W4e left open. A restore whose claim evicts;
//! ConstantTime's and Background's installs; their waits (the stash, the
//! wait room, with and without the placer); and a reclaim by a concurrent
//! caller rather than a hook. In each, a touch that placed its event with the
//! history (or let it wait with it) and then found its hot entry reclaimed
//! must not push the event again.

use std::collections::BTreeMap;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI64};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::decay::DECAY_EVERY;
use crate::drip::*;
use crate::filter::Config;
use crate::hooks;
use crate::hot::is_hot;
use crate::slots::*;
use crate::stash::{SRC_ROOM, SRC_STASH, SRC_TABLE};
use crate::{Filter, Result};

/// hotLeg is one leg of TestDripHotRestoreLegs.
struct HotLeg {
    name: &'static str,
    /// "plain", "ct" (ConstantTime) or "bg" (Background)
    mode: &'static str,
    /// "free" (K's slot freed), "lines" (K's two lines full of live keys) or "table" (every line full)
    fill: &'static str,
    /// "" (a control), or the hook L's promotion runs from: "victim", "installing", "restore add"
    reclaim: &'static str,
    /// Background: the placer thread runs (else the test places, bgManual)
    placer: bool,
}

/// TestDripHotRestoreLegs: as TestDripHotRestorePushOnce (W4e), K is
/// promoted at t0, its words moved to the stash and its slot freed; L, on
/// other lines and another claim stripe, is promoted at tL, more than a
/// horizon past K's newest event, which reclaims K's one hot entry; K's
/// restoring touch is at tK, behind L's clock and within a horizon of K's
/// last touch. The legs:
///
///   - plain, every line full of keys live at tK: K's claim can't relocate
///     and evicts; L's promotion runs from testHookVictim, inside the claim;
///   - ConstantTime and Background, K's slot free: the claim installs on the
///     call path; L's promotion runs from testHookInstalling;
///   - ConstantTime, K's lines full: K's history waits in the stash with the
///     touch's push; L's promotion runs from testHookRestoreAdd, after the
///     wait and before hotAdd, and clears the waiting history with its entry
///     (hotForget, claims A53); the look again starts K afresh;
///   - Background, K's lines full, the placer running: K waits in the wait
///     room; from testHookRestoreAdd the test waits for the placer to place
///     K, then runs L's promotion; the look again finds K in the table;
///   - Background, K's lines full, no placer: as above with nothing placing
///     K; the reclaim clears K's way of the wait room, and the look again
///     starts it afresh.
///
/// Each reclaim leg has a control with no reclaim. K's log after the touch
/// is classed against W4e's history with the touch's one push ("once"), with
/// two ("twice") and a fresh start ("fresh"), and K is read 100 ms after its
/// touch at 250 ms, 1 s and 10 s, where the truth is 1, and at tK at 60 s,
/// where it is 33 (reported).
#[test]
fn TestDripHotRestoreLegs() {
    let t = T::new("TestDripHotRestoreLegs");
    if force_ct() || force_bg() {
        skip!(t, "each leg sets its own mode");
    }
    let leg = |name, mode, fill, reclaim, placer| HotLeg { name, mode, fill, reclaim, placer };
    for l in [
        leg("plain, full table, control", "plain", "table", "", false),
        leg("plain, full table, reclaim at the eviction", "plain", "table", "victim", false),
        leg("ConstantTime, free slot, control", "ct", "free", "", false),
        leg("ConstantTime, free slot, reclaim at install", "ct", "free", "installing", false),
        leg("ConstantTime, full lines, control", "ct", "lines", "", false),
        leg("ConstantTime, full lines, reclaim after the wait", "ct", "lines", "restore add", false),
        leg("Background, free slot, control", "bg", "free", "", true),
        leg("Background, free slot, reclaim at install", "bg", "free", "installing", true),
        leg("Background, full lines, placer, control", "bg", "lines", "", true),
        leg("Background, full lines, placer, placed then reclaimed", "bg", "lines", "restore add", true),
        leg("Background, full lines, no placer, control", "bg", "lines", "", false),
        leg("Background, full lines, no placer, reclaim after the wait", "bg", "lines", "restore add", false),
    ] {
        drip_hot_leg(&t, &l);
    }
}

/// hotLegSetup builds a leg's filter: K promoted at t0, stashed, its slot
/// freed, the lines filled as fill says with keys of other claim stripes
/// than K's; L chosen on other lines than K's, on another stripe, one whose
/// touches don't run the decay sweep. ct: the filter is made functional
/// ConstantTime after the setup (Go's f.ct = true in the leg).
///
/// Returns (f, k, l, w0, w1, tK, tL).
pub(crate) fn hot_leg_setup(t: &T, bg: bool, placer: bool, fill: &str, ct: bool) -> (Arc<Filter>, u64, u64, u64, u64, u64, u64) {
    let mut f = match Filter::with(
        Config {
            capacity: 1000,
            horizon: Duration::from_secs(60),
            resolution: Duration::from_millis(1),
            hot: 1,
            clock: TestClock::new(1).func(),
            background: bg,
            ..Config::default()
        },
        |c| c.bg_manual = bg && !placer,
    ) {
        Ok(f) => f,
        Err(e) => fatalf!(t, "{e}"),
    };
    const T0: u64 = 60_000;
    let k = mix64(1);
    let (fp, tg) = (fingerprint(k), tag(k));
    let ks = k >> (64 - CLAIM_STRIPE_BITS);
    let p = f.primary(k);
    let kl = [p, f.alt(p, fp)];
    for _ in 0..32 {
        // past the register's 31 events in a unit: promoted
        f.touch_at(k, 0, T0);
    }
    let i = f.locate(k, fp, tg);
    if f.promoted() != 1 || i < 0 || !is_hot(ld(f.w(i + 1))) {
        fatalf!(t, "K not promoted ({}) or not in the table", f.promoted());
    }
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1))); // K's words as stashed
    f.stash_put(f.stash_id(k, fp, tg), w0, w1, T0);
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    let lines: Vec<u64> = match fill {
        "lines" => kl.to_vec(),
        "table" => (0..f.lines).collect(),
        _ => Vec::new(),
    };
    let mut need: std::collections::HashSet<u64> = lines.into_iter().filter(|&line| count_line(&f, line, T0) < 4).collect();
    let mut j = 1u64 << 40;
    while !need.is_empty() {
        let h = mix64(j);
        let line = f.primary(h);
        if need.contains(&line) && (h >> (64 - CLAIM_STRIPE_BITS)) != ks {
            f.touch_at(h, 0, T0);
            if count_line(&f, line, T0) == 4 {
                need.remove(&line);
            }
        }
        j += 1;
    }
    if f.evictions() != 0 {
        fatalf!(t, "the fill evicted {} keys", f.evictions());
    }
    let mut l;
    let mut j = 2u64;
    loop {
        l = mix64(j);
        let lp = f.primary(l);
        let la = f.alt(lp, fingerprint(l));
        if lp != kl[0] && lp != kl[1] && la != kl[0] && la != kl[1] && (l >> (64 - CLAIM_STRIPE_BITS)) != ks && (l & DECAY_EVERY) != 0 {
            break;
        }
        j += 1;
    }
    if ct {
        f.tweak(|c| c.ct = true); // functional, as the concurrent fuzzer's ConstantTime cases
    }
    let (t_k, t_l) = (T0 + f.horizon - 1, T0 + f.horizon + 3 * f.unit);
    (Arc::new(f), k, l, w0, w1, t_k, t_l)
}

/// dripClass names K's drip log d against W4e's history w0 at tK.
pub(crate) fn drip_class(f: &Filter, d: u64, w0: u64, t_k: u64) -> String {
    if d == drip_of(f.next0(w0, t_k)) {
        return "once".into();
    }
    if d == drip_of(f.next0(f.next0(w0, t_k), t_k)) {
        return "twice".into();
    }
    if d == drip_of(drip_fresh(t_k)) {
        return "fresh".into();
    }
    format!("other {d:#x}")
}

/// K in the table (the placer's), waiting up to 2 s.
fn placed(f: &Filter, k: u64) -> bool {
    let (fp, tg) = (fingerprint(k), tag(k));
    for _ in 0..40_000 {
        if f.locate(k, fp, tg) >= 0 {
            return true;
        }
        std::thread::sleep(Duration::from_micros(50));
    }
    false
}

fn drip_hot_leg(t: &T, leg: &HotLeg) {
    let (f, k, l, w0, _, t_k, t_l) = hot_leg_setup(t, leg.mode == "bg", leg.placer, leg.fill, leg.mode == "ct");
    let (fp, tg) = (fingerprint(k), tag(k));
    let fired = Arc::new(Mutex::new(String::new()));
    let was_placed = Arc::new(AtomicBool::new(false));
    let take = {
        let (f, fired, was_placed, placer) = (f.clone(), fired.clone(), was_placed.clone(), leg.placer);
        Arc::new(move |at: &str| {
            {
                let mut s = fired.lock().unwrap();
                if !s.is_empty() {
                    return;
                }
                *s = at.to_string();
            }
            if placer && at == "restore add" {
                was_placed.store(placed(&f, k), SeqCst);
            }
            for _ in 0..32 {
                f.touch_at(l, 0, t_l);
            }
        })
    };
    let adding = Arc::new(Mutex::new(Vec::<isize>::new())); // bump's hot add: in K's touch, only a look again after miss returned
    let taken = Arc::new(AtomicI64::new(0));
    let (mut g_victim, mut g_install, mut g_restore) = (None, None, None);
    match leg.reclaim {
        "victim" => {
            let a = take.clone();
            g_victim = Some(set_hook(&hooks::VICTIM, move |()| a("victim")));
        }
        "installing" => {
            let a = take.clone();
            g_install = Some(set_hook(&hooks::INSTALLING, move |_| a("installing")));
        }
        "restore add" => {
            let a = take.clone();
            g_restore = Some(set_hook(&hooks::RESTORE_ADD, move |()| a("restore add")));
        }
        _ => {}
    }
    let g_adding = {
        let adding = adding.clone();
        set_hook(&hooks::HOT_ADDING, move |i| adding.lock().unwrap().push(i))
    };
    let g_taken = {
        let taken = taken.clone();
        set_hook(&hooks::TAKEN, move |()| {
            taken.fetch_add(1, SeqCst);
        })
    };
    let (mut res, mut ev, mut rel, mut wt) = (f.restored(), f.evictions(), f.relocations(), f.waited());
    f.touch_at(k, 0, t_k);
    (res, ev, rel, wt) = (f.restored() - res, f.evictions() - ev, f.relocations() - rel, f.waited() - wt);
    if leg.placer && leg.fill == "lines" && leg.reclaim.is_empty() {
        was_placed.store(placed(&f, k), SeqCst);
    }
    let was_placed = was_placed.load(SeqCst);
    let fired = fired.lock().unwrap().clone();

    let j = f.locate(k, fp, tg);
    let retried = j >= 0 && adding.lock().unwrap().contains(&j);
    let (mut x0, mut x1, src) = f.read(k, t_k, -1);
    let mut place = match src {
        0 => "nowhere",
        SRC_TABLE => "the table",
        SRC_STASH => "the stash or the wait room",
        SRC_ROOM => "the wait room",
        _ => "",
    };
    if j >= 0 {
        place = "the table";
        (x0, x1) = (ld(f.w(j)), ld(f.w(j + 1)));
    }
    let (_, mine) = f.view_of(f.stash_id(k, fp, tg), x1, x0 & TS_MASK);
    let class = drip_class(&f, drip_of(x0), w0, t_k);
    let mut counts = Vec::new();
    for w in [250u64, 1_000, 10_000] {
        // read 100 ms after the touch; the truth is 1
        counts.push(f.count_at(k, w, t_k + 100).count);
    }
    let r60: Result = f.count_at(k, 60_000, t_k); // reported: K's events in the window are its 32 at t0 and the touch
    logf!(
        t,
        "W11 {}: hook {fired:?}, promoted {}, placed {was_placed}, retried {retried}, taken from the room {}; restored {res}, evictions {ev}, relocations {rel}, waited {wt}; K in {place}, last touch {}, log {:#x}: {class}; word1 hot {}, K's entry {}; Count at tK+100 ms, 250 ms, 1 s, 10 s: {} (truth 1); at tK, 60 s: {} (K's events in it: 32 at t0 and the touch)",
        leg.name,
        f.promoted(),
        taken.load(SeqCst),
        x0 & TS_MASK,
        drip_of(x0),
        is_hot(x1),
        is_hot(x1) && mine,
        gov(&counts),
        gov_result(&r60)
    );

    // The hooks are cleared once, at the end, after the placer has nothing
    // left to place: it reads them as it places, and Close doesn't wait for it.
    let mut i = 0;
    while leg.placer && i < 2000 && f.deferred.load(SeqCst) != 0 {
        std::thread::sleep(Duration::from_millis(1));
        i += 1;
    }
    drop((g_victim, g_install, g_restore, g_adding, g_taken));

    // The leg's path, else it says nothing.
    if !leg.reclaim.is_empty() && (fired != leg.reclaim || f.promoted() != 2) {
        fatalf!(t, "{}: the reclaim did not happen in K's touch (hook {fired:?}, promoted {})", leg.name, f.promoted());
    } else if leg.fill == "table" && ev == 0 {
        fatalf!(t, "{}: K's restore did not evict", leg.name);
    } else if leg.fill == "lines" && leg.mode != "plain" && wt == 0 {
        fatalf!(t, "{}: K's history did not wait", leg.name);
    } else if leg.placer && leg.fill == "lines" && !was_placed {
        fatalf!(t, "{}: the placer did not place K", leg.name);
    } else if !leg.reclaim.is_empty() && ((leg.mode == "ct" && leg.fill == "lines") || (leg.mode == "bg" && leg.fill == "lines" && !leg.placer)) {
        // the reclaim cleared the waiting way (hotForget, claims A53), so the look again finds no history (from the room: testHookTaken)
        if leg.mode == "bg" && taken.load(SeqCst) != 0 {
            fatalf!(t, "{}: K's look again took K's history out of the wait room, its entry reclaimed", leg.name);
        }
    } else if !leg.reclaim.is_empty() && !retried {
        fatalf!(t, "{}: K's touch did not look again through bump's hot add on its slot", leg.name);
    }

    // What the leg reads.
    if (x0 & TS_MASK) != t_k {
        errorf!(t, "{}: K's last touch {}, want {t_k}", leg.name, x0 & TS_MASK);
    }
    if leg.reclaim.is_empty() {
        if class != "once" || !is_hot(x1) || !mine {
            errorf!(t, "{}: the control did not restore K with its entry and one push (log {class}, hot {}, K's {mine})", leg.name, is_hot(x1));
        }
    } else if (leg.mode == "ct" && leg.fill == "lines") || (leg.mode == "bg" && leg.fill == "lines" && !leg.placer) {
        // At this tK the touch afresh and the history with the touch's one
        // push leave one log, 0xfff, which dripClass names once: the leg
        // reads only that the event is not pushed twice. lab/sw W11b's
        // TestDripHotRestoreFresh tells the two apart.
        if class != "once" && class != "fresh" {
            errorf!(
                t,
                "{}: K's log {class} after its waiting history's entry went, want the touch's event once (the touch afresh or the history with one push: one log at this tK)",
                leg.name
            );
        }
    } else {
        if class != "once" {
            errorf!(t, "{}: K's log {class}, want its history with the touch pushed once (once)", leg.name);
        }
        if is_hot(x1) {
            errorf!(t, "{}: K's slot still points to a hot entry after the look again", leg.name);
        }
    }
    if !leg.reclaim.is_empty() {
        for (n, c) in counts.iter().enumerate() {
            if *c != 1 {
                errorf!(t, "{}: K reads Count {c} at window {} of 3 100 ms after its touch, want 1", leg.name, n + 1);
            }
        }
    }
    f.close();
}

/// TestDripHotRestoreRace (TF_DRIP_RACE_ROUNDS=n): a reclaim by a concurrent
/// caller, not a hook. Each round builds TestDripHotRestoreLegs's filter with
/// K's slot free (plain mode) and touches L 31 times at tL; then K's
/// restoring touch at tK and L's 32nd touch, its promotion, which reclaims
/// K's entry while the entry holds no event newer than K's history's, run at
/// once from two threads, each after a random spin. A round is classed by
/// K's log (once, twice, fresh), whether L was promoted, and whether K's
/// touch looked again through bump's hot add (testHookHotAdding: in a round
/// only K's look again adds to a hot entry): L first, K starts afresh; K
/// first, its touch is counted in its entry and L is refused; L in between,
/// K looks again, which must not push the event again.
#[test]
fn TestDripHotRestoreRace() {
    let t = T::new("TestDripHotRestoreRace");
    let rounds: i64 = getenv("TF_DRIP_RACE_ROUNDS").parse().unwrap_or(0);
    if rounds <= 0 {
        skip!(t, "set TF_DRIP_RACE_ROUNDS=<rounds> to run");
    }
    let looked = Arc::new(AtomicI64::new(0));
    let _g = {
        let looked = looked.clone();
        set_hook(&hooks::HOT_ADDING, move |_| {
            looked.fetch_add(1, SeqCst);
        })
    };
    let mut rng = Rand::new(11, 11);
    let sink = AtomicI64::new(0);
    let spin = |n: i64| {
        let mut x = 0i64;
        for i in 0..n {
            x = x.wrapping_add(i);
        }
        sink.fetch_add(std::hint::black_box(x), SeqCst);
    };
    let mut classes: BTreeMap<String, i64> = BTreeMap::new();
    let mut twice = 0;
    let mut first = String::new();
    for round in 0..rounds {
        let (f, k, l, w0, w1, t_k, t_l) = hot_leg_setup(&t, false, false, "free", false);
        for _ in 0..31 {
            f.touch_at(l, 0, t_l);
        }
        if f.promoted() != 1 || f.hot_gone(f.stash_id(k, fingerprint(k), tag(k)), w1) {
            fatalf!(t, "round {round}: L promoted before the race ({}), or K's entry no longer K's", f.promoted());
        }
        looked.store(0, SeqCst);
        let (sk, sl) = (rng.int_n(4000), rng.int_n(4000));
        let start = AtomicBool::new(false);
        std::thread::scope(|s| {
            s.spawn(|| {
                while !start.load(SeqCst) {
                    std::hint::spin_loop();
                }
                spin(sk);
                f.touch_at(k, 0, t_k);
            });
            s.spawn(|| {
                while !start.load(SeqCst) {
                    std::hint::spin_loop();
                }
                spin(sl);
                f.touch_at(l, 0, t_l);
            });
            start.store(true, SeqCst);
        });
        let (x0, _, _) = f.read(k, t_k, -1);
        let class = drip_class(&f, drip_of(x0), w0, t_k);
        let key = format!("log {class}, L promoted {}, K looked again {}", f.promoted() == 2, looked.load(SeqCst) > 0);
        *classes.entry(key.clone()).or_default() += 1;
        if class == "twice" {
            twice += 1;
            if first.is_empty() {
                first = format!("round {round}: {key} (spins {sk}, {sl})");
            }
        }
        f.close();
    }
    for (c, n) in &classes {
        logf!(t, "W11 race: {n} of {rounds} rounds: {c}");
    }
    if twice > 0 {
        errorf!(t, "{twice} of {rounds} rounds pushed K's event twice; first: {first}");
    }
}
