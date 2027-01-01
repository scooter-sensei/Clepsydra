//! pressure_test.go: the search pressure's store (`set_pressure`).

use std::sync::Arc;
use std::sync::atomic::Ordering::SeqCst;

use super::check::*;
use super::helpers::*;
use super::linebits_test::full_line;
use crate::cuckoo::PRESSURE_ONE;
use crate::hooks;
use crate::slots::*;

/// TestPressureStoredWhenItMoves: a search that ends at the pressure it read
/// stores nothing, so what another core stored meanwhile stays; one that
/// moves it stores its own value over that. The PICKED hook, run inside the
/// search, is the other core.
#[test]
fn TestPressureStoredWhenItMoves() {
    let t = T::new("TestPressureStoredWhenItMoves");
    const NOW: u64 = 10_000_000;
    const OTHER: u32 = 40_000;
    // full: every line is, so the search fails; else only the key's two
    for (full, read, want) in [(false, 0, OTHER), (false, 7, OTHER), (false, 800, 700), (true, PRESSURE_ONE, OTHER), (true, 0, PRESSURE_ONE >> 3)] {
        let f = Arc::new(new_minute_filter(1024));
        let line = 37 % f.lines;
        let h = key_at(&f, line, 9, 9);
        for l in 0..f.lines {
            if full || l == line || l == f.alt(line, fingerprint(h)) {
                full_line(&f, l, NOW);
            }
        }
        f.pressure.store(read, SeqCst);
        let hook = set_hook(&hooks::PICKED, {
            let f = f.clone();
            move |_| f.pressure.store(OTHER, SeqCst)
        });
        f.touch_at(h, 60_000, NOW);
        drop(hook);
        let (got, evicted) = (f.pressure.load(SeqCst), f.evictions());
        if (evicted != 0) != full {
            fatalf!(t, "pressure {read}, full {full}: {evicted} evictions");
        }
        if got != want {
            errorf!(t, "pressure {read}, full {full}: {got} after the search, want {want}");
        }
    }
}
