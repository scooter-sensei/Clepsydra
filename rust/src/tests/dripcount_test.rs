//! dripcount_test.go, lab/sw-2026-11, arm W7: a two-sided check of every
//! answer under concurrency, at windows that cut a bucket (SW-RESULTS.md).
//! The file has no build tag (no feature here). W13's push-twice check
//! (pushOn, pushCounts) stays in Go.

use std::collections::HashMap;
use std::time::Duration;

use super::check::*;
use super::countcheck::*;
use super::gorand::Rand;
use super::helpers::*;
use super::stress_test::tail;
use crate::drip::*;
use crate::filter::Config;
use crate::slots::*;
use crate::{Filter, Result};

/// dripInOverflow reports whether f's overflow table holds an entry for h
/// at now: a folded history, h's own or one sharing its identity (W7b).
fn drip_in_overflow(f: &Filter, h: u64, now: u64) -> bool {
    if !f.sketch_live(now) {
        return false;
    }
    let id = f.stash_id(h, fingerprint(h), tag(h));
    let (mut s, mut ok) = (Result::default(), false);
    if !f.cms {
        if let Some(gt) = f.gh.get() {
            (s, ok) = gt.estimate(id, f.horizon, now);
        }
    } else if let Some(sk) = f.sk.get() {
        (s, ok) = sk.estimate(id, f.horizon, now, f.ct);
    }
    ok && (s.seen || s.count > 0 || s.upper > 0)
}

/// TestDripConcurrentCounts (TF_EXP=1) is lab/sw's W7, as W7b revised it.
/// TestBackgroundConcurrentCounts's scenario in each mode of TF_DRIP_MODES
/// (default "plain,bg,ct") and shape of TF_DRIP_SHAPES (default
/// "spread,burst"), TF_DRIP_ROUNDS rounds each (default 200): 8 workers each
/// own 4 of 32 keys and touch each 20 times at ticks 25 apart from a shared
/// clock, in a filter of Capacity 64 under a flood of other keys, so the
/// keys wait, are evicted to the stash, come back and are moved while their
/// owners touch them. In the burst shape every fifth of a key's touches (its
/// 3rd, 8th, 13th, 18th) is 12 touches at one tick: 11 zero codes, a full
/// field. After each round a shadow filter (Capacity 4,096, the same
/// Horizon, Resolution, Stash, SpillMin and mode, no Background, no flood)
/// is given the 32 keys' events in tick order on one thread, and every key
/// is read in both at the round's end at nine windows from 250 ms to 60 s:
/// Seen, Count, Upper and Saturated must be equal. A key touched by one
/// thread at increasing ticks has slot words that are a function of its own
/// events alone, wherever the filter moves them, and an answer is a function
/// of the words, the window and the tick.
///
/// A difference is "log lost" if the filter's drip log for the key says
/// nothing where the shadow's does not, and "wrong" otherwise (Count high,
/// Count low, or another field). Set apart, answer by answer (W7b; W7 set
/// apart whole rounds that folded or lost a history): an answer either
/// filter flags Saturated or Degraded (a refused or shed hot entry, an
/// answer from the overflow table: the API's own disclaimers); an answer for
/// a key the filter's overflow table holds an entry for (a folded history,
/// its own or one sharing its identity, which can add to Upper unflagged); a
/// key whose fingerprint and tag another key of the round shares (a
/// collision); and every difference in a round whose filter lost a history
/// outright (Lost). Both filters have the Capacity-64 filter's 16 hot
/// entries (W7b; in W7 the shadow had its own capacity's). Answers given
/// while touches race are not judged: only the state the concurrent writes
/// left.
///
/// W10b: at rest the filter is also read against each key's own events, as
/// the soak and the concurrent fuzzer read theirs (countcheck.rs): every
/// key's drip log (logHigh), and the Upper of every answer above (countHigh,
/// the overflow table's part as the call added it taken out). A key whose
/// fingerprint and tag another key of the round shares is counted, not
/// failed.
#[test]
fn TestDripConcurrentCounts() {
    let t = T::new("TestDripConcurrentCounts");
    if getenv("TF_EXP").is_empty() {
        skip!(t, "set TF_EXP=1");
    }
    let _parts = record_parts();
    let rounds: u64 = getenv("TF_DRIP_ROUNDS").parse().unwrap_or(200);
    let modes_env = getenv("TF_DRIP_MODES");
    let modes: Vec<&str> = if modes_env.is_empty() { vec!["plain", "bg", "ct"] } else { modes_env.split(',').collect() };
    let shapes_env = getenv("TF_DRIP_SHAPES");
    let shapes: Vec<&str> = if shapes_env.is_empty() { vec!["spread", "burst"] } else { shapes_env.split(',').collect() };
    let wins = [
        Duration::from_millis(250),
        Duration::from_millis(500),
        Duration::from_secs(1),
        Duration::from_secs(2),
        Duration::from_secs(4),
        Duration::from_secs(8),
        Duration::from_secs(15),
        Duration::from_secs(30),
        Duration::from_secs(60),
    ];
    const WORKERS: usize = 8;
    const NKEYS: usize = 32;
    const PER_KEY: usize = 20;
    let build = if DRIP_ON { "tfdrip" } else { "default" };
    for &mode in &modes {
        let mk = |capacity: i64, clock: Option<crate::ClockFn>, bg: bool| -> Filter {
            let mut f = match Filter::new(Config {
                capacity,
                horizon: Duration::from_secs(60),
                resolution: Duration::from_millis(1),
                clock,
                stash: 1 << 12,
                spill_min: 1,
                background: bg,
                hot: 16,
                ..Config::default()
            }) {
                Ok(f) => f,
                Err(e) => fatalf!(t, "{e}"),
            };
            if mode == "ct" {
                f.tweak(|c| c.ct = true); // functional, as the concurrent fuzzer's ConstantTime cases
            }
            f
        };
        for &shape in &shapes {
            let (
                mut answers,
                mut high,
                mut low,
                mut other,
                mut log_lost,
                mut collided,
                mut apart,
                mut apart_rounds,
                mut degraded,
                mut flagged,
                mut overflowed,
            ) = (0i64, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0);
            let (mut waited, mut evictions, mut restored, mut relocations, mut folded, mut lost) = (0u64, 0u64, 0u64, 0u64, 0u64, 0u64);
            let mut by_win = vec![0i64; wins.len()];
            let mut firsts: Vec<String> = Vec::new();
            // W10b at rest
            let (mut rest_logs, mut rest_log_vacuous, mut rest_log_shared, mut rest_log_over) = (0i64, 0, 0, 0);
            let (mut rest_high, mut rest_high_ghost, mut rest_high_shared, mut rest_high_taken, mut rest_high_over, mut rest_part_over) =
                (0i64, 0, 0, 0, 0, 0);
            let mut rest_firsts: Vec<String> = Vec::new();
            for round in 0..rounds {
                let clock = TestClock::new(1);
                let f = mk(64, clock.func(), mode == "bg");
                let keys: Vec<u64> = (0..NKEYS as u64).map(|i| mix64((round << 32) | i)).collect();
                let mut events: Vec<Vec<u64>> = vec![Vec::new(); NKEYS];
                let mut floods: Vec<Vec<u64>> = vec![Vec::new(); WORKERS];
                std::thread::scope(|s| {
                    let mut handles = Vec::new();
                    for w in 0..WORKERS {
                        let (f, keys, clock) = (&f, &keys, &clock);
                        handles.push(s.spawn(move || {
                            let mut rng = Rand::new(round, w as u64);
                            let mut evs: HashMap<usize, Vec<u64>> = HashMap::new(); // this worker's keys' events
                            let mut flood = Vec::new();
                            for i in 0..NKEYS * PER_KEY / WORKERS {
                                let now = clock.add(25);
                                let k = (i * WORKERS + w) % NKEYS;
                                let mut reps = 1;
                                if shape == "burst" && (i / (NKEYS / WORKERS)) % 5 == 2 {
                                    reps = 12;
                                }
                                for _ in 0..reps {
                                    f.touch_at(keys[k], 0, now);
                                    evs.entry(k).or_default().push(now);
                                }
                                if i % 2 == 0 {
                                    let h = rng.uint64();
                                    flood.push(h);
                                    for _ in 0..25 {
                                        f.touch_at(h, 0, now);
                                    }
                                }
                            }
                            (w, evs, flood)
                        }));
                    }
                    for j in handles {
                        let (w, evs, flood) = j.join().unwrap_or_else(|e| std::panic::resume_unwind(e));
                        for (k, ts) in evs {
                            events[k] = ts;
                        }
                        floods[w] = flood;
                    }
                });
                let now = clock.get();
                let mut evs: Vec<(u64, usize)> = Vec::new();
                for (k, ts) in events.iter().enumerate() {
                    for &tk in ts {
                        evs.push((tk, k));
                    }
                }
                evs.sort_by_key(|e| e.0); // stable
                let g = mk(4096, None, false);
                for &(tk, k) in &evs {
                    g.touch_at(keys[k], 0, tk);
                }
                let shares = |h: u64| -> bool {
                    floods.iter().chain(std::iter::once(&keys)).flatten().any(|&h2| h2 != h && fingerprint(h2) == fingerprint(h) && tag(h2) == tag(h))
                };
                let set_apart = f.lost() > 0;
                if set_apart {
                    apart_rounds += 1;
                }
                for (k, &h) in keys.iter().enumerate() {
                    let in_over = drip_in_overflow(&f, h, now);
                    let shares_key = shares(h);
                    let (m, ok) = log_high(&f, h, now, 0, &events[k]); // W10b: the key's drip log at rest
                    if !ok {
                        rest_log_vacuous += 1;
                    } else {
                        rest_logs += 1;
                        if m.is_empty() {
                        } else if shares_key {
                            rest_log_shared += 1;
                        } else {
                            rest_log_over += 1;
                            if rest_firsts.len() < 5 {
                                rest_firsts.push(format!(
                                    "log over: round {round} key {k} ({} events): {m}; events {}",
                                    events[k].len(),
                                    gov(tail(&events[k], 12))
                                ));
                            }
                        }
                    }
                    for (wi, &w) in wins.iter().enumerate() {
                        let wt = f.ticks(w);
                        arm_part(h);
                        let a = f.count_at(h, wt, now);
                        let (gh, mine) = part_of(h);
                        if !mine {
                            // W10b: Upper at rest against the key's events
                            rest_high_taken += 1;
                        } else {
                            rest_high += 1;
                            if gh > 0 {
                                rest_high_ghost += 1;
                            }
                            if gh > a.upper {
                                // the record can't be the call's part: it would hide an over
                                rest_part_over += 1;
                                if rest_firsts.len() < 5 {
                                    rest_firsts.push(format!(
                                        "part over Upper: round {round} key {k} window {}: part {gh}, result {}",
                                        go_duration(w.as_nanos() as i64),
                                        show(&a)
                                    ));
                                }
                            }
                            let m = count_high(&f, &a, gh, &events[k], wt, now, 0);
                            if !m.is_empty() {
                                if shares_key {
                                    rest_high_shared += 1;
                                } else {
                                    rest_high_over += 1;
                                    if rest_firsts.len() < 5 {
                                        rest_firsts.push(format!(
                                            "Upper over: round {round} key {k} ({} events) window {}: {m} (result {})",
                                            events[k].len(),
                                            go_duration(w.as_nanos() as i64),
                                            show(&a)
                                        ));
                                    }
                                }
                            }
                        }
                        let b = g.count_at(h, wt, now);
                        answers += 1;
                        if a.degraded {
                            degraded += 1;
                        }
                        if a.saturated || b.saturated || a.degraded || b.degraded {
                            flagged += 1;
                            continue;
                        }
                        if in_over {
                            overflowed += 1;
                            continue;
                        }
                        if a.seen == b.seen && a.count == b.count && a.upper == b.upper && a.saturated == b.saturated {
                            continue;
                        }
                        if shares(h) {
                            collided += 1;
                            continue;
                        }
                        if set_apart {
                            apart += 1;
                            continue;
                        }
                        let (fw0, _, _) = f.read(h, now, -1);
                        let (gw0, _, _) = g.read(h, now, -1);
                        let kind = if drip_of(fw0) == 0 && drip_of(gw0) != 0 {
                            log_lost += 1;
                            "log lost"
                        } else if a.count > b.count {
                            high += 1;
                            "Count high"
                        } else if a.count < b.count {
                            low += 1;
                            "Count low"
                        } else {
                            other += 1;
                            "another field"
                        };
                        by_win[wi] += 1;
                        if firsts.len() < 5 {
                            firsts.push(format!(
                                "{kind}: round {round} key {k} ({} events) window {}: {}, shadow {}; log {:#x}, shadow's {:#x}",
                                events[k].len(),
                                go_duration(w.as_nanos() as i64),
                                show(&a),
                                show(&b),
                                drip_of(fw0),
                                drip_of(gw0)
                            ));
                        }
                    }
                }
                waited += f.waited();
                evictions += f.evictions();
                restored += f.restored();
                relocations += f.relocations();
                folded += f.folded();
                lost += f.lost();
                f.close();
                g.close();
            }
            let judged = answers - flagged - overflowed;
            logf!(
                t,
                "{build} build, mode {mode}, shape {shape}: {rounds} rounds, {answers} answers, {judged} judged ({:.1}%); wrong: Count high {high}, Count low {low}, another field {other}; log lost {log_lost}; set apart: flagged Saturated or Degraded {flagged}, a key in the overflow table {overflowed}, collisions {collided}, in {apart_rounds} rounds that lost a history {apart}; the filter's Degraded {degraded}; waited {waited}, evictions {evictions}, restored {restored}, relocations {relocations}, folded {folded}, lost {lost}",
                100.0 * judged as f64 / answers.max(1) as f64
            );
            let s: String = wins.iter().zip(&by_win).map(|(w, n)| format!(" {}:{n}", go_duration(w.as_nanos() as i64))).collect();
            logf!(t, "{build} build, mode {mode}, shape {shape}: differences by window:{s}");
            for d in &firsts {
                logf!(t, "  {d}");
            }
            logf!(
                t,
                "{build} build, mode {mode}, shape {shape}: W10b at rest: {rest_logs} keys' drip logs checked ({rest_log_vacuous} saying nothing or absent; {rest_log_shared} over for a key whose fingerprint and tag another key of the round shares), {rest_log_over} over; {rest_high} answers' Upper checked against the key's events in their reach ({rest_high_ghost} with an overflow table's part, as the call added it, taken out; {rest_high_shared} over for a key whose fingerprint and tag another shares; {rest_high_taken} set apart, their record taken over), {rest_high_over} over, {rest_part_over} with a part over Upper"
            );
            for d in &rest_firsts {
                logf!(t, "  {d}");
            }
            if high + low + other + log_lost > 0 {
                errorf!(t, "{build} build, mode {mode}, shape {shape}: {} answers wrong, {log_lost} with the log lost", high + low + other);
            }
            if rest_log_over + rest_high_over + rest_part_over > 0 {
                errorf!(
                    t,
                    "{build} build, mode {mode}, shape {shape}: W10b at rest: {rest_log_over} drip logs over, {rest_high_over} answers' Upper over, {rest_part_over} parts over Upper"
                );
            }
        }
    }
}
