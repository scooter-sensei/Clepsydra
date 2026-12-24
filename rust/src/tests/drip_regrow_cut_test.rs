//! drip_regrow_cut_test.go (lab/sw-2026-11, arm W15, build tags tfdrip and
//! tfregrow; here the feature tfregrow, which needs tfdrip): the cut to the
//! bare marker, the hold's word0 loop and the reader's snapshot.

use std::sync::atomic::Ordering::SeqCst;
use std::sync::atomic::{AtomicBool, AtomicI32, AtomicU64};
use std::sync::{Arc, Mutex};

use super::check::*;
use super::drip_regrow_test::*;
use super::helpers::*;
use crate::Result;
use crate::drip::*;
use crate::hooks;
use crate::hot::is_hot;
use crate::slots::*;
use crate::stash::{SRC_STASH, SRC_TABLE};

/// TestDripRegrowCut checks dripCut on hand-made words, which read no
/// filter: a log that holds more than the bare marker is cut to the marker,
/// and the rest of word0 (fingerprint, displaced and saturated bits, last
/// touch) stays as it was.
#[test]
fn TestDripRegrowCut() {
    let t = T::new("TestDripRegrowCut");
    let test = "TestDripRegrowCut";
    let cases: [(&str, u64, bool); 10] = [
        ("valid-all-ones", DRIP_V | DRIP_MASK, true),
        ("valid-field-0", DRIP_V, true),
        ("valid-field-1", DRIP_V | 1, true),
        ("valid-mixed", DRIP_V | 0x2b5, true),
        ("regrowing-marker-4-codes", (1 << 4) | 0xb, true),
        ("regrowing-marker-4-no-codes", 1 << 4, true),
        ("regrowing-marker-1", (1 << 1) | 1, true),
        ("regrowing-marker-10-all-codes", DRIP_MASK, true),
        ("bare-marker", 1, false),
        ("nothing", 0, false),
    ];
    for (name, d, cut) in cases {
        let w = rg_word(d, RG_LAST);
        let mut want = w;
        if cut {
            want = RG_HIGH | (1 << DRIP_SHIFT) | RG_LAST;
        }
        let got = drip_cut(w);
        w15_case(&t, test, name, got == want, &format!("log {d:#x} cut={cut}: word0 {got:#x} want {want:#x}"));
        w15_case(
            &t,
            test,
            &format!("{name}-again"),
            drip_cut(got) == got,
            &format!("a second cut leaves word0 {got:#x} as it is: {:#x}", drip_cut(got)),
        );
    }
}

/// TestDripRegrowHoldLoop: the word0 loop under a hold (cutWord0) against
/// the writers a hold meets. K, with a valid log, has its word1 taken busy by
/// hand, as a hold takes it; 8 threads each push one gap-0 event into word0
/// (next0 at the last touch, from a fresh load, by a CAS retried until it
/// lands), as a touch that found the slot before the hold pushes once. The
/// pushers each count themselves ready and then spin on a flag, so that they
/// are running when the hold is taken and the flag set. The test then waits,
/// by atomic loads of word0 alone, until at least j of the pushes have landed
/// (each gap-0 push on the valid log adds one trailing zero to its field;
/// seen is the count its last load read), and calls cut_word0 while at most
/// 8-seen pushes may still race it; j runs from 0 to 8 over the rounds. Every
/// round must end with the cut made (cut_word0 true), word0's log the bare
/// marker regrown by the pushes that landed after the cut (the field 1<<k,
/// valid clear, 0 <= k <= 8-seen), and the rest of word0, the last touch
/// among it, as it was. Reported, not judged: the rounds by k; among the
/// rounds with j = 0, those in which a push landed before the cut (k < 8);
/// the rounds with pushes on both sides of the cut (1 <= k <= 7); and those
/// in which a push landed after the test's last load of word0 and before the
/// cut landed (k < 8-seen). Each round first stores K's starting words back,
/// and the register goes back after it. TF_W15_ROUNDS rounds (it overrides
/// TF_SHORT), else 1,000, or 100 under TF_SHORT.
#[test]
fn TestDripRegrowHoldLoop() {
    let t = T::new("TestDripRegrowHoldLoop");
    let test = "TestDripRegrowHoldLoop";
    let mut rounds = if short() { 100 } else { 1000 };
    if let Ok(n) = getenv("TF_W15_ROUNDS").parse::<usize>() {
        if n > 0 {
            rounds = n;
        }
    }
    const PUSHERS: usize = 8;
    let f = new_minute_filter(1000);
    let k = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    f.touch_at(k, 0, RG_L0);
    let sl = slots_of(&f, k);
    let (mut w0, mut w1) = (0, 0);
    if sl.len() == 1 {
        (w0, w1) = rg_words(&f, sl[0]);
    }
    let ok = sl.len() == 1 && drip_of(w0) == (DRIP_V | DRIP_MASK) && (w0 & TS_MASK) == RG_L0 && (w1 >> TAG_SHIFT) == tag(k) && !is_hot(w1);
    w15_case(
        &t,
        test,
        "setup",
        ok,
        &format!(
            "K in {}, word0 {w0:#x} (log {:#x} want {:#x}, last touch {} want {RG_L0}), word1 {w1:#x}",
            gov(&sl),
            drip_of(w0),
            DRIP_V | DRIP_MASK,
            w0 & TS_MASK
        ),
    );
    if !ok {
        fatalf!(t, "setup");
    }
    let (i, fpd) = (sl[0], w0 >> 47);
    let _free = Defer(|| st(f.w(i + 1), w1)); // word1 free, whatever a round left

    // ks: rounds by k, the pushes that landed after the cut; raced: rounds in
    // which a push landed after the test's last load and before the cut
    // (k < 8-seen); at0, first0: the rounds with j = 0, and those of them in
    // which a push landed before the cut.
    let mut ks = [0usize; PUSHERS + 1];
    let (mut raced, mut at0, mut first0) = (0, 0, 0);
    let (mut bad_cut, mut bad_field, mut bad_last) = (0, 0, 0);
    let (mut first_cut, mut first_field, mut first_last) = (String::new(), String::new(), String::new());
    for round in 0..rounds {
        let j = round % (PUSHERS + 1); // the pushes awaited before the cut
        st(f.w(i), w0);
        st(f.w(i + 1), w1);
        let ready = AtomicI32::new(0);
        let run = AtomicBool::new(false);
        let (cut, seen) = std::thread::scope(|s| {
            for _ in 0..PUSHERS {
                s.spawn(|| {
                    ready.fetch_add(1, SeqCst);
                    let mut n = 0u64;
                    while !run.load(SeqCst) {
                        // spin, running, until the cut starts
                        n += 1;
                        if n & 1023 == 1023 {
                            std::thread::yield_now(); // where cores are fewer than the pushers
                        }
                    }
                    loop {
                        let x = ld(f.w(i));
                        if cas(f.w(i), x, f.next0(x, RG_L0)) {
                            return;
                        }
                    }
                });
            }
            let deadline = std::time::Instant::now() + secs(5);
            while ready.load(SeqCst) < PUSHERS as i32 {
                if std::time::Instant::now() > deadline {
                    run.store(true, SeqCst);
                    fatalf!(t, "round {round}: {} of {PUSHERS} pushers ready after 5 s", ready.load(SeqCst));
                }
                std::thread::yield_now();
            }
            if !cas(f.w(i + 1), w1, BUSY) {
                run.store(true, SeqCst);
                fatalf!(t, "round {round}: word1 is not K's register");
            }
            run.store(true, SeqCst);
            // Wait for at least j pushes: until the cut the log is valid and its
            // field's trailing zeros count the pushes landed (8 < DRIP_BITS);
            // seen is the count the last load read.
            let deadline = std::time::Instant::now() + secs(5);
            let mut n = 0u64;
            let seen = loop {
                let seen = (drip_of(ld(f.w(i))) & DRIP_MASK).trailing_zeros() as usize;
                if seen >= j {
                    break seen;
                }
                n += 1;
                if n & 1023 == 1023 {
                    if std::time::Instant::now() > deadline {
                        fatalf!(t, "round {round}: fewer than {j} of {PUSHERS} pushes landed after 5 s");
                    }
                    std::thread::yield_now();
                }
            };
            (f.cut_word0(i, fpd), seen)
        }); // the pushes return (Go's waitFor)
        let x = ld(f.w(i));
        st(f.w(i + 1), w1);
        if !cut {
            bad_cut += 1;
            if bad_cut == 1 {
                first_cut = format!("; first in round {round}, word0 {x:#x}");
            }
        }
        let d = drip_of(x);
        let after = d.trailing_zeros() as usize; // the pushes that landed after the cut
        if j == 0 {
            at0 += 1;
        }
        if (d & DRIP_V) != 0 || d == 0 || d != 1 << after || after > PUSHERS.saturating_sub(seen) {
            bad_field += 1;
            if bad_field == 1 {
                first_field = format!("; first in round {round} (j {j}, seen {seen}), log {d:#x}");
            }
        } else {
            ks[after] += 1;
            if after < PUSHERS.saturating_sub(seen) {
                raced += 1;
            }
            if j == 0 && after < PUSHERS {
                first0 += 1;
            }
        }
        if (x & !DRIP_WORD) != (w0 & !DRIP_WORD) {
            bad_last += 1;
            if bad_last == 1 {
                first_last = format!("; first in round {round}, word0 {x:#x} from {w0:#x}");
            }
        }
    }
    let both: usize = ks[..PUSHERS].iter().enumerate().filter(|(m, _)| *m > 0).map(|(_, n)| n).sum(); // rounds with pushes on both sides of the cut
    w15_case(&t, test, "cut", bad_cut == 0, &format!("{rounds} rounds, cutWord0 false in {bad_cut}{first_cut}"));
    w15_case(
        &t,
        test,
        "field",
        bad_field == 0,
        &format!(
            "{rounds} rounds, {bad_field} not the field 1<<k (valid clear, 0 <= k <= {PUSHERS}-seen, seen >= j the pushes the test's last load saw, j 0 to {PUSHERS} over the rounds){first_field}; rounds by k {}; pushed-first={first0} of the {at0} rounds with j = 0 (a push landed before the cut, k < {PUSHERS}), both-sides={both} (1 <= k <= {}), raced={raced} (a push landed after the test's last load of word0 and before the cut landed, k < {PUSHERS}-seen); reported, not judged",
            gov(&ks),
            PUSHERS - 1
        ),
    );
    w15_case(&t, test, "last", bad_last == 0, &format!("{rounds} rounds, {bad_last} with the last touch or the rest of word0 changed{first_last}"));
}

/// TestDripRegrowRead: the reader's snapshot, read by its sight.
/// TestDripRegrowRace's valid variant, with D's touch in a thread of its
/// own, parked inside its BUMPING hook after A's touch: A has realigned K
/// into unit 35 (the log RG_LOG_A, D's zero at bit 4) and D's retried count
/// is still to come. The test thread then reads K through f.read (count_at's
/// path); in the reader's first SLOT_WORDS call, between its loads of word0
/// and word1, it loads word0 (what the reader loaded: D is parked), lets D go
/// on and waits until D's touch has returned. D's count lands at A's unit
/// with the log cut, by CAS2 or by the hold, and D never reads through
/// slot_words after it is let go, so the order is fixed and nothing waits on
/// the reader. The reader's word1 is then D's count and its re-read of word0
/// the cut log, in the same unit: the snapshot tries again and returns the
/// slot's words as they rest. Preconditions: layout; parked; handshake;
/// retried. Outcomes: straddle (at the hook word0 holds a valid log with a
/// zero at bit g = q(A) - q(D) = 4 and g ones below it, and at rest the bare
/// marker, both at A's tick); pairing (the two words read equal the slot's
/// at rest). The reader's hook calls (hookcalls) are reported, not judged.
/// Both realign_modes.
#[test]
fn TestDripRegrowRead() {
    let t = T::new("TestDripRegrowRead");
    realign_modes(|mode| drip_regrow_read(&t, &format!("TestDripRegrowRead/{mode}")));
}

fn drip_regrow_read(t: &T, test: &str) {
    let (f, k, sl) = rg_race_key(false);
    let f = Arc::new(f);
    let (lok, ld_) = rg_layout(&f);
    let (mut s0, mut s1) = (0, 0);
    if sl.len() == 1 {
        (s0, s1) = rg_words(&f, sl[0]);
    }
    let ok = lok && sl.len() == 1 && drip_of(s0) == (DRIP_V | DRIP_MASK) && (s0 & TS_MASK) == RG_L0 && (s1 >> TAG_SHIFT) == tag(k) && !is_hot(s1);
    w15_case(
        t,
        test,
        "layout",
        ok,
        &format!(
            "{ld_}; K in {}, word0 {s0:#x} (log {:#x} want {:#x}, last touch {} want {RG_L0}), word1 {s1:#x}",
            gov(&sl),
            drip_of(s0),
            DRIP_V | DRIP_MASK,
            s0 & TS_MASK
        ),
    );
    if !ok {
        fatalf!(t, "{test}: layout");
    }
    let i = sl[0];

    let (parked, resume, d_done) = (Signal::new(), Signal::new(), Signal::new());
    let bumping = Arc::new(AtomicI32::new(0));
    let retry_last = Arc::new(AtomicU64::new(0));
    let a_state = Arc::new(Mutex::new((0i32, 0u64, 0u64))); // (aCalls, aW0, aW1)
    let g_bump = {
        let (f, bumping, retry_last, a_state, parked, resume) =
            (f.clone(), bumping.clone(), retry_last.clone(), a_state.clone(), parked.clone(), resume.clone());
        set_hook(&hooks::BUMPING, move |j| {
            if j != i {
                return;
            }
            if bumping.fetch_add(1, SeqCst) + 1 != 1 {
                // D's retried count
                retry_last.store(ld(f.w(i)) & TS_MASK, SeqCst);
                return;
            }
            f.touch_at(k, 0, RG_A); // A: realigns K into unit 35
            let (a, b) = rg_words(&f, i);
            *a_state.lock().unwrap() = (bumping.load(SeqCst), a, b);
            parked.close();
            resume.wait_timeout(secs(5)); // parked until the reader lets D go, never for good
        })
    };
    // Go's t.Cleanup: let D go and wait for it, before the hooks are reset.
    let _release = {
        let (resume, d_done) = (resume.clone(), d_done.clone());
        Defer(move || {
            resume.close();
            d_done.wait_timeout(secs(5));
        })
    };
    {
        let (f, d_done) = (f.clone(), d_done.clone());
        std::thread::spawn(move || {
            let _done = Defer(|| d_done.close());
            f.touch_at(k, 0, RG_D); // D
        });
    }
    if !parked.wait_timeout(secs(5)) {
        w15_case(t, test, "parked", false, &format!("D's touch did not reach its count's hook within 5 s (hook calls {})", bumping.load(SeqCst)));
        fatalf!(t, "{test}: parked");
    }
    let (a_calls, a_w0, a_w1) = *a_state.lock().unwrap();
    w15_case(
        t,
        test,
        "parked",
        a_calls == 1 && (a_w0 & TS_MASK) == RG_A && drip_of(a_w0) == RG_LOG_A && (a_w1 >> TAG_SHIFT) == tag(k) && !is_hot(a_w1),
        &format!(
            "after A's touch, D in its count: hook calls {a_calls} want 1, last touch {} want {RG_A}, log {:#x} want {RG_LOG_A:#x}, word1 {a_w1:#x} (K's tag {}, hot {})",
            a_w0 & TS_MASK,
            drip_of(a_w0),
            (a_w1 >> TAG_SHIFT) == tag(k),
            is_hot(a_w1)
        ),
    );

    // The reader: the hook acts on its first call only.
    let calls = Arc::new(AtomicI32::new(0));
    let hw0 = Arc::new(AtomicU64::new(0));
    let d_returned = Arc::new(AtomicBool::new(false));
    let g_read = {
        let (f, calls, hw0, d_returned, resume, d_done) = (f.clone(), calls.clone(), hw0.clone(), d_returned.clone(), resume.clone(), d_done.clone());
        set_hook(&hooks::SLOT_WORDS, move |j| {
            if j != i || calls.fetch_add(1, SeqCst) + 1 != 1 {
                return;
            }
            hw0.store(ld(f.w(i)), SeqCst); // what the reader loaded: D is parked
            resume.close();
            d_returned.store(d_done.wait_timeout(secs(5)), SeqCst);
        })
    };
    let (rw0, rw1, src) = f.read(k, RG_A, -1);
    drop(g_read);
    let hc = calls.load(SeqCst);
    resume.close(); // if the hook never let D go
    if !d_done.wait_timeout(secs(5)) {
        w15_case(t, test, "handshake", false, &format!("D's touch did not return within 5 s of the read (hookcalls {hc})"));
        fatalf!(t, "{test}: handshake");
    }
    drop(g_bump);
    let dr = d_returned.load(SeqCst);
    w15_case(
        t,
        test,
        "handshake",
        hc >= 1 && dr,
        &format!(
            "the reader's first hook call let D go and D's touch returned inside it: {dr}; hookcalls {hc} (reported, not judged: 2 on the head, 1 without bump's cut or the snapshot)"
        ),
    );
    let (b, rl) = (bumping.load(SeqCst), retry_last.load(SeqCst));
    w15_case(
        t,
        test,
        "retried",
        b == 2 && rl == RG_A,
        &format!("D's hook calls {b} want 2, last touch at the retry {rl} want A's {RG_A}; hookcalls {hc} (reported, not judged)"),
    );

    let fs = slots_of(&f, k);
    let (w0, w1) = rg_words(&f, i);
    let g = (rg_quantum(RG_A) - rg_quantum(RG_D)) as u64; // 561 - 557 = 4: D's code in A's log
    let h0 = hw0.load(SeqCst);
    let d = drip_of(h0);
    let low = (1u64 << g) - 1;
    let at_hook = (d & DRIP_V) != 0 && (1..=10).contains(&g) && (d >> g) & 1 == 0 && (d & low) == low && (h0 & TS_MASK) == RG_A;
    let at_rest = drip_of(w0) == 1 && (w0 & TS_MASK) == RG_A;
    w15_case(
        t,
        test,
        "straddle",
        at_hook && at_rest,
        &format!(
            "at the hook log {d:#x} (valid {}, bit {g} is {}, the {g} bits below it {:#x} want {low:#x}), last touch {}; at rest log {:#x} want 1 (the bare marker), last touch {}; want A's tick {RG_A}; hookcalls {hc} (reported, not judged)",
            (d & DRIP_V) != 0,
            (d >> g) & 1,
            d & low,
            h0 & TS_MASK,
            drip_of(w0),
            w0 & TS_MASK
        ),
    );
    w15_case(
        t,
        test,
        "pairing",
        src == SRC_TABLE && fs.len() == 1 && fs[0] == i && rw0 == w0 && rw1 == w1,
        &format!(
            "read from {src} want the table ({SRC_TABLE}): {rw0:#x} {rw1:#x} (log {:#x}); K in {}, at rest {w0:#x} {w1:#x} (log {:#x}); hookcalls {hc} (reported, not judged)",
            drip_of(rw0),
            gov(&fs),
            drip_of(w0)
        ),
    );
}

/// TestDripRegrowReadBound: the snapshot's bound of 4 attempts. K, touched
/// once, holds a valid log with the field 0x7ff. SLOT_WORDS, on each of its
/// first four calls, records word0 (what the attempt loaded first: there is
/// no other writer) and then pushes a gap-0 event into it by hand (next0 at
/// the last touch, by a CAS), so that every attempt's re-read differs within
/// the unit. From 0x7ff the four pushes give 0x7fe, 0x7fc, 0x7f8 and 0x7f0.
/// f.read must then return K's words from the table after 4 attempts: the
/// word0 the fourth attempt loaded first (the field 0x7f8) with its word1,
/// and never a false return while K holds the slot; the slot at rest holds
/// 0x7f0. A fifth call, which a bound of 4 never makes, would push nothing.
/// Preconditions: setup; pushes. Outcomes, which a snapshot that returns
/// after its first attempt fails: calls (the hook ran 4 times) and returned
/// (from the table, word1 K's, word0 the fourth attempt's first load). Plain
/// mode.
#[test]
fn TestDripRegrowReadBound() {
    let t = T::new("TestDripRegrowReadBound");
    let test = "TestDripRegrowReadBound";
    let f = Arc::new(new_minute_filter(1000));
    let k = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    f.touch_at(k, 0, RG_L0);
    let sl = slots_of(&f, k);
    let (mut w0, mut w1) = (0, 0);
    if sl.len() == 1 {
        (w0, w1) = rg_words(&f, sl[0]);
    }
    let ok = sl.len() == 1 && drip_of(w0) == (DRIP_V | 0x7ff) && (w0 & TS_MASK) == RG_L0 && (w1 >> TAG_SHIFT) == tag(k) && !is_hot(w1);
    w15_case(
        &t,
        test,
        "setup",
        ok,
        &format!(
            "K in {}, word0 {w0:#x} (log {:#x} want {:#x}, last touch {} want {RG_L0}), word1 {w1:#x} (K's tag {}, hot {})",
            gov(&sl),
            drip_of(w0),
            DRIP_V | 0x7ff,
            w0 & TS_MASK,
            (w1 >> TAG_SHIFT) == tag(k),
            is_hot(w1)
        ),
    );
    if !ok {
        fatalf!(t, "setup");
    }
    let i = sl[0];
    // logs[n]: K's log after n gap-0 pushes from 0x7ff, worked by hand (a zero
    // shifted in at the bottom, the field's top bit off its end).
    let logs: [u64; 5] = [DRIP_V | 0x7ff, DRIP_V | 0x7fe, DRIP_V | 0x7fc, DRIP_V | 0x7f8, DRIP_V | 0x7f0];
    // (calls, lost, the first four calls' word0)
    let st_ = Arc::new(Mutex::new((0usize, 0usize, [0u64; 4])));
    let g = {
        let (f, st_) = (f.clone(), st_.clone());
        set_hook(&hooks::SLOT_WORDS, move |j| {
            if j != i {
                return;
            }
            let x = ld(f.w(i));
            let mut s = st_.lock().unwrap();
            s.0 += 1;
            if s.0 > s.2.len() {
                return; // a fifth call: no push
            }
            let c = s.0;
            s.2[c - 1] = x;
            if !cas(f.w(i), x, f.next0(x, RG_L0)) {
                s.1 += 1;
            }
        })
    };
    let (rw0, rw1, src) = f.read(k, RG_L0, -1);
    drop(g);

    let (calls, lost, seen) = *st_.lock().unwrap();
    let (e0, e1) = rg_words(&f, i);
    let n = calls.min(seen.len());
    let mut got = Vec::new();
    let mut pushes = lost == 0 && calls >= 1 && drip_of(e0) == logs[n] && (e0 & !DRIP_WORD) == (w0 & !DRIP_WORD) && e1 == w1;
    for c in 0..n {
        got.push(drip_of(seen[c]));
        pushes = pushes && drip_of(seen[c]) == logs[c] && (seen[c] & !DRIP_WORD) == (w0 & !DRIP_WORD);
    }
    w15_case(
        &t,
        test,
        "pushes",
        pushes,
        &format!(
            "calls {calls}, pushes lost {lost}; the calls' logs {} want {}; at rest log {:#x} want {:#x} (one push past the last call), word1 unchanged {}, the rest of word0 unchanged {}",
            gov_hex(&got),
            gov_hex(&logs[..n]),
            drip_of(e0),
            logs[n],
            e1 == w1,
            (e0 & !DRIP_WORD) == (w0 & !DRIP_WORD)
        ),
    );
    w15_case(&t, test, "calls", calls == 4, &format!("the hook ran {calls} times want 4, one per attempt"));
    let fourth = calls >= 4 && rw0 == seen[3];
    w15_case(
        &t,
        test,
        "returned",
        src == SRC_TABLE && rw1 == w1 && fourth && drip_of(rw0) == (DRIP_V | 0x7f8) && (rw0 & TS_MASK) == RG_L0,
        &format!(
            "read from {src} want the table ({SRC_TABLE}); word1 {rw1:#x} want K's {w1:#x}; word0 {rw0:#x} (log {:#x} want {:#x}, last touch {} want {RG_L0}), the fourth attempt's first load {fourth}",
            drip_of(rw0),
            DRIP_V | 0x7f8,
            rw0 & TS_MASK
        ),
    );
}

/// TestDripRegrowReadAbsent: a read that finds no slot takes no snapshot.
/// read passes -1 to slot_words on every miss, and slot_words returns false
/// for it before any load, under tfregrow as without it: slot_words_snap,
/// given -1, would panic indexing. A key never touched must read Count 0
/// and Seen false through count_at, with no panic, and read from neither
/// the table nor the stash. A key evicted to the stash
/// (TestCountAcrossSameTagHandOver's eviction: two lines, 8 slots, N's
/// insert evicting K, the lightest, with one event against the 7 others'
/// four) reads, through f.read, the stash's words, K's pair as it left its
/// slot with the displaced bit cleared (stash_put; K lives undisplaced in
/// its primary line), from SRC_STASH. Plain mode, no hook.
#[test]
fn TestDripRegrowReadAbsent() {
    let t = T::new("TestDripRegrowReadAbsent");
    let test = "TestDripRegrowReadAbsent";
    let f = new_minute_filter(1000);
    let h = key_at(&f, RG_LINE, two_line_fps(&f, RG_LINE, 0x6600, 1)[0], 0x321);
    let mut r = Result::default();
    let mut src = -1;
    let p = rg_panic(|| {
        r = f.count_at(h, 1_000, RG_L0);
        (_, _, src) = f.read(h, RG_L0, -1);
    });
    w15_case(
        &t,
        test,
        "absent",
        p.is_empty() && r.count == 0 && !r.seen && src == 0,
        &format!("never touched: CountAt {} want Count 0, Seen false; read from {src} want 0 (neither); panic {p:?}", gov_result(&r)),
    );

    let (g, k, n, lok, ld_) = rg_recall_layout();
    let ks = slots_of(&g, k);
    let (mut kw0, mut kw1) = (0, 0);
    if ks.len() == 1 {
        (kw0, kw1) = rg_words(&g, ks[0]);
    }
    let e0 = g.evictions();
    g.touch_at(n, 0, RG_L0); // N's insert evicts K
    let (sw0, sw1, sok) = g.stash_get(g.stash_id(k, fingerprint(k), tag(k)), RG_L0, false);
    let want0 = kw0 & !DISP_BIT;
    let ok = lok
        && ks.len() == 1
        && (kw0 & DISP_BIT) == 0
        && (kw0 & TS_MASK) == RG_L0
        && g.evictions() - e0 == 1
        && slots_of(&g, k).is_empty()
        && slots_of(&g, n).len() == 1
        && sok
        && sw0 == want0
        && sw1 == kw1;
    w15_case(
        &t,
        test,
        "evicted",
        ok,
        &format!(
            "{ld_}; K's words before N's insert {kw0:#x} {kw1:#x} (displaced {}); evictions +{} want +1, K in {} want none, N in {}; the stash's entry {sw0:#x} {sw1:#x} (found {sok}) want {want0:#x} {kw1:#x}",
            (kw0 & DISP_BIT) != 0,
            g.evictions() - e0,
            gov(&slots_of(&g, k)),
            gov(&slots_of(&g, n))
        ),
    );
    let (mut rw0, mut rw1, mut rsrc) = (0, 0, -1);
    let p = rg_panic(|| (rw0, rw1, rsrc) = g.read(k, RG_L0, -1));
    w15_case(
        &t,
        test,
        "stash",
        p.is_empty() && rsrc == SRC_STASH && rw0 == want0 && rw1 == kw1 && rw0 == sw0 && rw1 == sw1,
        &format!(
            "read from {rsrc} want the stash ({SRC_STASH}): {rw0:#x} {rw1:#x} want K's {want0:#x} {kw1:#x}, the stash's {sw0:#x} {sw1:#x}; panic {p:?}"
        ),
    );
}

/// rgPanic runs fn and returns the text of a panic in it, or "" if there
/// was none: a panic is reported by its check, and the run goes on.
fn rg_panic(f: impl FnOnce()) -> String {
    match std::panic::catch_unwind(std::panic::AssertUnwindSafe(f)) {
        Ok(()) => String::new(),
        Err(e) => e
            .downcast_ref::<String>()
            .cloned()
            .or_else(|| e.downcast_ref::<&str>().map(|s| (*s).to_string()))
            .unwrap_or_else(|| "a panic".to_string()),
    }
}

/// gov_hex prints a slice of logs as Go's %#x prints a []uint64: [0x7ff 0x7fe].
fn gov_hex(v: &[u64]) -> String {
    let s: Vec<String> = v.iter().map(|x| format!("{x:#x}")).collect();
    format!("[{}]", s.join(" "))
}

/// word0 changes within its unit on the first three attempts, and on the last
/// another key of the same tag takes the slot, in the same unit, between the
/// loads of word0 and word1. The attempts are spent, but the pair (the old
/// key's word0, the new key's register) must be refused.
#[test]
fn TestSlotWordsSnapHandOver() {
    let t = T::new("TestSlotWordsSnapHandOver");
    let f = Arc::new(new_test(1000, MINUTE));
    const FPD: u64 = 0x1234 << 1;
    const TG: u64 = 0x5a5;
    let last = 100 * f.unit + 1;
    st(f.w(0), (FPD << 47) | last);
    st(f.w(1), (TG << TAG_SHIFT) | 1);
    let n = Arc::new(AtomicI32::new(0));
    let h = set_hook(&hooks::SLOT_WORDS, {
        let (f, n) = (f.clone(), n.clone());
        move |_| {
            if n.fetch_add(1, SeqCst) < 3 {
                f.w(0).fetch_add(1, SeqCst);
                return;
            }
            st(f.w(0), (0x4321 << 48) | last);
            st(f.w(1), (TG << TAG_SHIFT) | 9);
        }
    });
    let (w0, w1, ok) = f.slot_words(0, FPD, TG);
    drop(h);
    let n = n.load(SeqCst);
    if ok || n != 4 {
        errorf!(t, "after {n} attempts slot_words returns {w0:x}, {w1:x} as the key's");
    }
}
