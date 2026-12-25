//! drip_hotfresh_test.go, lab/sw-2026-11, W11b: the hot restore's legs (W11)
//! on a history whose drip log at K's touch tells a fresh start from the
//! history with the touch's one push. W11 touched K a horizon less a tick
//! after its history, where next0 sets the log all ones, so the two were one
//! log (0xfff). Here K's 32 events are spread over quanta 2 to 9 of unit 24
//! and K's touch comes 4 quanta after the last, in the same unit; L, the
//! reclaimer, runs more than a horizon ahead of K's clock. Where the history
//! goes in and its entry is then reclaimed, the look again replaces the dead
//! pointer by unpoint's fresh register and keeps the log, and Count and Upper
//! read the log's older events beside a register of one. The file has no
//! build tag (no feature here): the default build reads the same legs without
//! a log, Upper's reference. W13's push tally (Go's testHookPushDone, pushOn)
//! stays in Go.

use std::collections::BTreeMap;
use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI64};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use super::check::*;
use super::gorand::Rand;
use super::helpers::*;
use crate::Filter;
use crate::decay::DECAY_EVERY;
use crate::drip::*;
use crate::filter::Config;
use crate::hooks;
use crate::hot::is_hot;
use crate::register::UNITS_PER_HORIZON;
use crate::slots::*;
use crate::stash::{SRC_ROOM, SRC_STASH, SRC_TABLE};

/// unit 24's start (Horizon 1 minute at 1 ms: units of 2,500 ticks, quanta of 156.25)
const HF_T0: u64 = 60_000;
/// K's touch: quantum 13 of unit 24, 4 quanta after the history's last event
const HF_TK: u64 = 62_040;
/// the reads after K's touch
const HF_READ: u64 = HF_TK + 100;

/// hfHistory is K's history: 29 events at quantum 2 of unit 24, then one
/// each at quanta 4, 6 and 9. The 32nd, past the register's 31 in a unit,
/// promotes K.
fn hf_history() -> Vec<u64> {
    let mut h = vec![60_320u64; 29];
    h.extend([60_640, 60_960, 61_420]);
    h
}

/// hfWindows are the reads' windows at hfRead. Three start inside unit 24:
/// 250 ms after the history's last quantum (9), 1 s between its quanta 6 and
/// 9, 2 s before its quantum 2. 10 s and 60 s start before unit 24, where a
/// register of bucket 0 alone is read whole (estimate's first answer),
/// without the log.
const HF_WINDOWS: [u64; 5] = [250, 1_000, 2_000, 10_000, 60_000];

/// hfGiven is the number of K's events given in [hfRead-w, hfRead]: the
/// history's and the touch's. It is the probe's count, not the contract's:
/// the reclaimer's clock is more than a horizon past all of them.
fn hf_given(w: u64) -> i64 {
    let mut evs = hf_history();
    evs.push(HF_TK);
    evs.iter().filter(|&&e| e + w >= HF_READ && e <= HF_READ).count() as i64
}

/// hotFreshSetup is hotLegSetup (W11) with hfHistory: K promoted by its 32nd
/// event at 61,420, its words moved to the stash at that tick and its slot
/// freed; the lines filled as fill says with keys of other claim stripes
/// than K's, touched at 61,420, so live at hfTK; L on other lines than K's,
/// on another stripe, one whose touches don't run the decay sweep. tL is in
/// unit 51, past the reclaim of an entry whose newest unit is 24. ct: the
/// filter is made functional ConstantTime after the setup (Go's f.ct = true
/// in the leg).
///
/// Returns (f, k, l, w0, w1, tL).
fn hot_fresh_setup(t: &T, bg: bool, placer: bool, fill: &str, ct: bool) -> (Arc<Filter>, u64, u64, u64, u64, u64) {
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
    if f.unit != 2_500 || f.unit_of(HF_T0) != 24 {
        fatalf!(t, "unit {}, unit of {HF_T0} is {}: the history's ticks assume 2,500 and 24", f.unit, f.unit_of(HF_T0));
    }
    let history = hf_history();
    let last = history[history.len() - 1];
    let k = mix64(1);
    let (fp, tg) = (fingerprint(k), tag(k));
    let ks = k >> (64 - CLAIM_STRIPE_BITS);
    let p = f.primary(k);
    let kl = [p, f.alt(p, fp)];
    for &e in &history {
        f.touch_at(k, 0, e);
    }
    let i = f.locate(k, fp, tg);
    if f.promoted() != 1 || i < 0 || !is_hot(ld(f.w(i + 1))) || (ld(f.w(i)) & TS_MASK) != last {
        fatalf!(t, "K not promoted ({}), not in the table, or not last touched at {last}", f.promoted());
    }
    let (w0, w1) = (ld(f.w(i)), ld(f.w(i + 1))); // K's words as stashed
    f.stash_put(f.stash_id(k, fp, tg), w0, w1, last);
    st(f.w(i), 0);
    st(f.w(i + 1), 0);
    let lines: Vec<u64> = match fill {
        "lines" => kl.to_vec(),
        "table" => (0..f.lines).collect(),
        _ => Vec::new(),
    };
    let mut need: std::collections::HashSet<u64> = lines.into_iter().filter(|&line| count_line(&f, line, last) < 4).collect();
    let mut j = 1u64 << 40;
    while !need.is_empty() {
        let h = mix64(j);
        let line = f.primary(h);
        if need.contains(&line) && (h >> (64 - CLAIM_STRIPE_BITS)) != ks {
            f.touch_at(h, 0, last);
            if count_line(&f, line, last) == 4 {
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
    let t_l = HF_T0 + f.horizon + 3 * f.unit;
    (Arc::new(f), k, l, w0, w1, t_l)
}

/// hfClasses are K's three logs at hfTK from its stashed word0 w0: the
/// history with the touch's one push, with two, and the touch afresh.
///
/// Returns (once, twice, fresh).
fn hf_classes(f: &Filter, w0: u64) -> (u64, u64, u64) {
    let n = f.next0(w0, HF_TK);
    (drip_of(n), drip_of(f.next0(n, HF_TK)), drip_of(drip_fresh(HF_TK)))
}

/// hfClass names K's drip log d against its stashed word0 w0.
fn hf_class(f: &Filter, d: u64, w0: u64) -> String {
    if !DRIP_ON {
        return "no log".into();
    }
    let (once, twice, fresh) = hf_classes(f, w0);
    if d == once {
        return "once".into();
    }
    if d == twice {
        return "twice".into();
    }
    if d == fresh {
        return "fresh".into();
    }
    format!("other {d:#x}")
}

/// hfInputs checks the probe's inputs and logs them: the history and K's
/// touch in one unit, the touch 1 to 10 quanta after the history's last
/// event; tL's unit far enough past it to reclaim K's entry (an entry is
/// reclaimed once its newest unit is more than a horizon and two units
/// behind) and tL more than a horizon ahead of tK; the reads' window starts
/// where hfWindows says, none strictly inside the quantum of a history event;
/// with tfdrip, once, twice and fresh three logs.
fn hf_inputs(t: &T, f: &Filter, w0: u64, t_l: u64) {
    let history = hf_history();
    let last = history[history.len() - 1];
    let u = f.unit_of(last);
    let gap = f.quantum(HF_TK) - f.quantum(last);
    let (mut starts, mut units, mut cut) = (Vec::new(), Vec::new(), Vec::<String>::new());
    for w in HF_WINDOWS {
        let s = HF_READ - w;
        starts.push(s);
        units.push(f.unit_of(s));
        for &e in &history {
            let q = f.quantum(e);
            let (lo, hi) = ((q as f64 * f.unit as f64) / 16.0, ((q + 1) as f64 * f.unit as f64) / 16.0);
            let c = format!("{s} in quantum {q}");
            if (s as f64) > lo && (s as f64) < hi && !cut.contains(&c) {
                cut.push(c);
            }
        }
    }
    let (once, twice, fresh) = hf_classes(f, w0);
    let distinct = once != twice && once != fresh && twice != fresh;
    logf!(
        t,
        "W11b inputs: history in unit {u} (first {}, last {last} at quantum {}), tK {HF_TK} (unit {}, quantum {}, gap {gap}); tL {t_l} (unit {}, {} units past the history's; {} ticks ahead of tK, horizon {}); window starts {} in units {}, inside a history event's quantum [{}]; logs: history {:#x}, once {once:#x}, twice {twice:#x}, fresh {fresh:#x}, distinct {distinct}",
        history[0],
        f.quantum(last),
        f.unit_of(HF_TK),
        f.quantum(HF_TK),
        f.unit_of(t_l),
        f.unit_of(t_l) - u,
        t_l - HF_TK,
        f.horizon,
        gov(&starts),
        gov(&units),
        cut.join(" "),
        drip_of(w0)
    );
    if f.unit_of(history[0]) != u || f.unit_of(HF_TK) != u || f.unit_of(HF_READ) != u {
        fatalf!(t, "inputs: the history, K's touch and the reads are not in one unit");
    } else if !(1..=10).contains(&gap) {
        fatalf!(t, "inputs: K's touch {gap} quanta after the history's last, want 1 to 10");
    } else if f.unit_of(t_l) - u < UNITS_PER_HORIZON as i64 + 3 || t_l - HF_TK <= f.horizon {
        fatalf!(t, "inputs: tL does not reclaim K's entry, or is not more than a horizon ahead of tK");
    } else if units[0] != u || units[1] != u || units[2] != u || units[3] >= u || units[4] >= u {
        fatalf!(t, "inputs: a window starts on the wrong side of unit {u}'s start");
    } else if !cut.is_empty() {
        fatalf!(t, "inputs: a window starts inside a history event's quantum: [{}]", cut.join(" "));
    } else if DRIP_ON && !distinct {
        fatalf!(t, "inputs: once, twice and fresh are not three logs");
    }
}

/// hfLeg is one leg of TestDripHotRestoreFresh: W11's legs and controls, and
/// three where L's promotion reclaims K's entry before K's touch.
struct HfLeg {
    id: &'static str,
    name: &'static str,
    /// "plain", "ct" (ConstantTime) or "bg" (Background)
    mode: &'static str,
    /// "free" (K's slot freed), "lines" (K's two lines full of live keys) or "table" (every line full)
    fill: &'static str,
    /// "" (a control); the hook L's promotion runs from: "victim", "installing", "restore add"; or "before" K's touch
    reclaim: &'static str,
    /// Background: the placer thread runs (else the test places, bgManual)
    placer: bool,
}

const HF_LEGS: [HfLeg; 15] = [
    HfLeg { id: "c1", name: "plain, full table, control", mode: "plain", fill: "table", reclaim: "", placer: false },
    HfLeg { id: "1", name: "plain, full table, reclaim at the eviction", mode: "plain", fill: "table", reclaim: "victim", placer: false },
    HfLeg { id: "c2", name: "ConstantTime, free slot, control", mode: "ct", fill: "free", reclaim: "", placer: false },
    HfLeg { id: "2", name: "ConstantTime, free slot, reclaim at install", mode: "ct", fill: "free", reclaim: "installing", placer: false },
    HfLeg { id: "c3", name: "ConstantTime, full lines, control", mode: "ct", fill: "lines", reclaim: "", placer: false },
    HfLeg { id: "3", name: "ConstantTime, full lines, reclaim after the wait", mode: "ct", fill: "lines", reclaim: "restore add", placer: false },
    HfLeg { id: "c4", name: "Background, free slot, control", mode: "bg", fill: "free", reclaim: "", placer: true },
    HfLeg { id: "4", name: "Background, free slot, reclaim at install", mode: "bg", fill: "free", reclaim: "installing", placer: true },
    HfLeg { id: "c5", name: "Background, full lines, placer, control", mode: "bg", fill: "lines", reclaim: "", placer: true },
    HfLeg { id: "5", name: "Background, full lines, placer, placed then reclaimed", mode: "bg", fill: "lines", reclaim: "restore add", placer: true },
    HfLeg { id: "c6", name: "Background, full lines, no placer, control", mode: "bg", fill: "lines", reclaim: "", placer: false },
    HfLeg {
        id: "6",
        name: "Background, full lines, no placer, reclaim after the wait",
        mode: "bg",
        fill: "lines",
        reclaim: "restore add",
        placer: false,
    },
    HfLeg { id: "7", name: "plain, free slot, reclaimed before K's touch", mode: "plain", fill: "free", reclaim: "before", placer: false },
    HfLeg { id: "8", name: "ConstantTime, free slot, reclaimed before K's touch", mode: "ct", fill: "free", reclaim: "before", placer: false },
    HfLeg { id: "9", name: "Background, free slot, reclaimed before K's touch", mode: "bg", fill: "free", reclaim: "before", placer: true },
];

/// TestDripHotRestoreFresh: W11's legs on hfHistory, and three legs where
/// K's entry is reclaimed before its touch (its touch starts afresh: the
/// classifier's sight of a fresh start on a filter's own path). K's log after
/// its touch is classed against its stashed word0 (once, twice, fresh), and
/// K is read 100 ms after its touch at hfWindows beside the events given.
/// The assertions are W4e's library's as the code reads: a control restores
/// K with its entry and one push; legs 1, 2, 4 and 5 read once beside
/// unpoint's fresh register; legs 3 and 6 (the history waits, its entry
/// goes) and 7 to 9 read fresh; no reclaim leg reads Upper over the events
/// given.
#[test]
fn TestDripHotRestoreFresh() {
    let t = T::new("TestDripHotRestoreFresh");
    if force_ct() || force_bg() {
        skip!(t, "each leg sets its own mode");
    }
    let (f, _, _, w0, _, t_l) = hot_fresh_setup(&t, false, false, "free", false);
    hf_inputs(&t, &f, w0, t_l);
    f.close();
    for leg in &HF_LEGS {
        hf_run(&t, leg, w0);
    }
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

fn hf_run(t: &T, leg: &HfLeg, w0_in: u64) {
    let (f, k, l, w0, _, t_l) = hot_fresh_setup(t, leg.mode == "bg", leg.placer, leg.fill, leg.mode == "ct");
    let lid = format!("{} {}", leg.id, leg.name);
    if w0 != w0_in {
        fatalf!(t, "{lid}: path not taken: K's history's word0 {w0:#x}, the inputs' {w0_in:#x}");
    }
    let (fp, tg) = (fingerprint(k), tag(k));
    let id = f.stash_id(k, fp, tg);
    let promote_l = {
        let f = f.clone();
        Arc::new(move || {
            for _ in 0..32 {
                f.touch_at(l, 0, t_l);
            }
        })
    };
    let fired = Arc::new(Mutex::new(String::new()));
    let was_placed = Arc::new(AtomicBool::new(false));
    let mut before = "-".to_string();
    let take = {
        let (f, fired, was_placed, placer, promote_l) = (f.clone(), fired.clone(), was_placed.clone(), leg.placer, promote_l.clone());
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
            promote_l();
        })
    };
    let adding = Arc::new(Mutex::new(Vec::<isize>::new())); // bump's hot add: in K's touch, only a look again after miss returned
    let taken = Arc::new(AtomicI64::new(0));
    let (mut g_victim, mut g_install, mut g_restore) = (None, None, None);
    match leg.reclaim {
        "before" => {
            *fired.lock().unwrap() = "before".into();
            promote_l();
            let (s0, s1, src) = f.read(k, HF_TK, -1);
            before = format!("src {src}, last touch {}, hot {}, entry gone {}", s0 & TS_MASK, is_hot(s1), f.hot_gone(id, s1));
            if f.promoted() != 2 || src != 0 {
                // the reclaim cleared K's way with its entry (hotForget, claims A53)
                fatalf!(t, "{lid}: path not taken: K's history is still held at tK, its entry reclaimed (promoted {}; {before})", f.promoted());
            }
        }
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
    f.touch_at(k, 0, HF_TK);
    (res, ev, rel, wt) = (f.restored() - res, f.evictions() - ev, f.relocations() - rel, f.waited() - wt);
    if leg.placer && leg.fill == "lines" && leg.reclaim.is_empty() {
        was_placed.store(placed(&f, k), SeqCst);
    }
    let was_placed = was_placed.load(SeqCst);
    let fired = fired.lock().unwrap().clone();

    let j = f.locate(k, fp, tg);
    let (retried, n_adding) = {
        let a = adding.lock().unwrap();
        (j >= 0 && a.contains(&j), a.len())
    };
    let (mut x0, mut x1, src) = f.read(k, HF_TK, -1);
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
    let (_, mine) = f.view_of(id, x1, x0 & TS_MASK);
    let class = hf_class(&f, drip_of(x0), w0);
    let build = if DRIP_ON { "tfdrip" } else { "default" };
    let (mut reads, mut over) = (Vec::new(), Vec::new()); // over: a reclaim leg's reads whose Upper is over the events given
    for w in HF_WINDOWS {
        let r = f.count_at(k, w, HF_READ);
        let g = hf_given(w);
        reads.push(format!("{w}:{}/{}/{g}", r.count, r.upper));
        if !leg.reclaim.is_empty() && r.upper > g {
            over.push(format!("Upper {} over {g} given at {w} ms", r.upper));
        }
    }
    logf!(
        t,
        "W11b leg {} | {} | build {build} | hook {fired} | before {before} | promoted {} | placed {was_placed} | retried {retried} | taken {} | restored {res} | evictions {ev} | relocations {rel} | waited {wt} | K in {place} | last {} | log {:#x} | class {class} | hot {} | mine {} | reads {}",
        leg.id,
        leg.name,
        f.promoted(),
        taken.load(SeqCst),
        x0 & TS_MASK,
        drip_of(x0),
        is_hot(x1),
        is_hot(x1) && mine,
        reads.join(" ")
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
    let waits = leg.reclaim == "restore add" && (leg.mode == "ct" || !leg.placer); // legs 3 and 6
    if !leg.reclaim.is_empty() && (fired != leg.reclaim || f.promoted() != 2) {
        fatalf!(t, "{lid}: path not taken: the reclaim did not happen (hook {fired:?}, promoted {})", f.promoted());
    } else if leg.reclaim == "before" && (j < 0 || is_hot(x1) || res != 0 || n_adding != 0) {
        fatalf!(
            t,
            "{lid}: path not taken: K's touch did not start K afresh in the table (in the table {}, word1 hot {}, restored {res}, bump's hot adds {n_adding})",
            j >= 0,
            is_hot(x1)
        );
    } else if leg.fill == "table" && ev == 0 {
        fatalf!(t, "{lid}: path not taken: K's restore did not evict");
    } else if leg.fill == "lines" && leg.mode != "plain" && wt == 0 {
        fatalf!(t, "{lid}: path not taken: K's history did not wait");
    } else if leg.placer && leg.fill == "lines" && !was_placed {
        fatalf!(t, "{lid}: path not taken: the placer did not place K");
    } else if waits {
        // the reclaim cleared the waiting way, so the look again finds no history (from the room: testHookTaken)
        if leg.mode == "bg" && taken.load(SeqCst) != 0 {
            fatalf!(t, "{lid}: path not taken: K's look again took K's history out of the wait room, its entry reclaimed");
        }
    } else if !leg.reclaim.is_empty() && leg.reclaim != "before" && !retried {
        fatalf!(t, "{lid}: path not taken: K's touch did not look again through bump's hot add on its slot");
    }

    // What the leg reads.
    if (x0 & TS_MASK) != HF_TK {
        errorf!(t, "{lid}: K's last touch {}, want {HF_TK}", x0 & TS_MASK);
    }
    for o in &over {
        errorf!(t, "{lid}: K reads {o}");
    }
    f.close();
    if !DRIP_ON {
        return;
    }
    if leg.reclaim.is_empty() {
        if class != "once" || !is_hot(x1) || !mine {
            errorf!(t, "{lid}: the control did not restore K with its entry and one push (log {class}, hot {}, K's {mine})", is_hot(x1));
        }
    } else if waits || leg.reclaim == "before" {
        if class != "fresh" {
            errorf!(t, "{lid}: K's log {class}, want the touch afresh (fresh)");
        }
    } else {
        if class != "once" {
            errorf!(t, "{lid}: K's log {class}, want its history with the touch pushed once (once)");
        }
        if is_hot(x1) {
            errorf!(t, "{lid}: K's slot still points to a hot entry after the look again");
        }
    }
}

/// TestDripHotFreshRace (TF_DRIP_FRESH_ROUNDS=n, tfdrip):
/// TestDripHotRestoreRace (W11) on hfHistory. Each round builds the filter
/// with K's slot free (plain mode) and touches L 31 times at tL; then K's
/// touch at hfTK and L's 32nd touch, its promotion, run at once from two
/// threads, each after a random spin. K's add at hfTK leaves its entry's
/// newest unit at 24, so L reclaims it whichever comes first. A round is
/// classed by K's log (once, twice, fresh), whether L was promoted, and
/// whether K's touch looked again through bump's hot add (in a round only
/// K's look again adds to a hot entry): L first, K starts afresh; K first,
/// its touch is counted in its entry, then L takes the entry; L in between,
/// K looks again, which must not push the event again.
#[test]
fn TestDripHotFreshRace() {
    let t = T::new("TestDripHotFreshRace");
    let rounds: i64 = getenv("TF_DRIP_FRESH_ROUNDS").parse().unwrap_or(0);
    if rounds <= 0 {
        skip!(t, "set TF_DRIP_FRESH_ROUNDS=<rounds> to run");
    }
    if !DRIP_ON {
        skip!(t, "the rounds are classed by the drip log (tfdrip)");
    }
    if force_ct() || force_bg() {
        skip!(t, "plain mode");
    }
    let looked = Arc::new(AtomicI64::new(0));
    let _g = {
        let looked = looked.clone();
        set_hook(&hooks::HOT_ADDING, move |_| {
            looked.fetch_add(1, SeqCst);
        })
    };
    let mut rng = Rand::new(11, 12);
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
        let (f, k, l, w0, w1, t_l) = hot_fresh_setup(&t, false, false, "free", false);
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
                f.touch_at(k, 0, HF_TK);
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
        let (x0, _, _) = f.read(k, HF_TK, -1);
        let class = hf_class(&f, drip_of(x0), w0);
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
        logf!(t, "W11b race: {n} of {rounds} rounds: {c}");
    }
    if twice > 0 {
        errorf!(t, "{twice} of {rounds} rounds pushed K's event twice; first: {first}");
    }
}
