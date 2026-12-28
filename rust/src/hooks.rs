//! The reference's package variables: the test hooks (`testHook*`, each nil
//! unless a test sets it), `forceCT`, `forceBG` and `buzzOff`.
//!
//! A hook is a `static` whose `run` costs one relaxed load while unset, as
//! the reference's nil check of a package variable. Hooks are process-wide,
//! as in Go: the suite runs one test at a time (`RUST_TEST_THREADS=1`, set in
//! `.cargo/config.toml`), as `go test` runs a package's tests.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};

type HookFn<A> = Arc<dyn Fn(A) + Send + Sync>;

/// A test hook: `func()` (`Hook`) or `func(i int)` (`Hook<isize>`), nil
/// until set.
pub(crate) struct Hook<A: 'static = ()> {
    on: AtomicBool,
    f: Mutex<Option<HookFn<A>>>,
}

impl<A: 'static> Hook<A> {
    pub(crate) const fn new() -> Self {
        Hook { on: AtomicBool::new(false), f: Mutex::new(None) }
    }

    /// `if testHookX != nil { testHookX(a) }`.
    #[inline(always)]
    pub(crate) fn run(&self, a: A) {
        if self.on.load(Ordering::Relaxed) {
            self.call(a);
        }
    }

    #[cold]
    fn call(&self, a: A) {
        // The hook is taken out of the lock before it runs: a hook may clear
        // or replace itself, and may run the code that runs it.
        let f = self.f.lock().unwrap_or_else(std::sync::PoisonError::into_inner).clone();
        if let Some(f) = f {
            f(a);
        }
    }

    /// `testHookX = f`.
    #[cfg(test)]
    pub(crate) fn set(&self, f: impl Fn(A) + Send + Sync + 'static) {
        *self.f.lock().unwrap_or_else(std::sync::PoisonError::into_inner) = Some(Arc::new(f));
        self.on.store(true, Ordering::SeqCst);
    }

    /// `testHookX = nil`.
    #[cfg(test)]
    pub(crate) fn clear(&self) {
        self.on.store(false, Ordering::SeqCst);
        *self.f.lock().unwrap_or_else(std::sync::PoisonError::into_inner) = None;
    }
}

// Test hooks, if set: COPIED runs between a relocation's copy and its
// hand-off, VICTIM between an eviction's choice of victim and its install,
// TAKEN after a touch takes a waiting key out of the wait room, STAMPED after
// a touch moves its slot's last touch to a later unit, before the register
// follows (realign, word1 busy); PICKED after a relocation reads the entry at
// word index i, before it copies it; PLACING after the Background placer
// marks a waiting key's wait-room entry busy, before it installs the key;
// SWEEPING after the decay sweep's first write to an expired slot, before its
// last; INSTALLING after an install takes slot i's word1 busy, before its
// word0; BUMPING after bump checks slot i's words, before its count's swap
// (or the hold that makes it); BUMPED after that swap succeeds, before bump
// returns; OPEN_SEEN after an insert reads slot i's word0 free or expired,
// before its word1; SWEEP_SEEN after the decay sweep reads slot i's word0,
// before its word1;
// SWEEP_READ after it reads word1, before its hold; HOT_ADDING after bump
// checks slot i's words and finds a hot pointer, before it adds to the entry;
// STAMPING after a hot key's touch into a later unit reads word0 and the
// pointer, before its stamp; SLOT_READ after slotWords loads slot i's word0,
// before its word1; HOT_DROPPING after a slot's exit past the horizon, before
// the hot entry of its history is closed (hotDrop, unpoint, realign2);
// HOT_TAKEN after a promotion of the key in slot i takes an entry, before word1
// points to it; UNPOINTING after bump finds slot i's hot entry not the key's,
// before a register replaces the pointer; CLEARING after clearSat finds no hot
// bucket in slot i, before it clears the bit.
pub(crate) static COPIED: Hook = Hook::new();
/// EARLY_FETCH runs as touch fetches a bucket of the key's overflow early,
/// with the address fetched. The tests' only: other builds don't have it.
#[cfg(test)]
pub(crate) static EARLY_FETCH: Hook<usize> = Hook::new();
pub(crate) static VICTIM: Hook = Hook::new();
pub(crate) static TAKEN: Hook = Hook::new();
/// EARLY_RELEASED runs in evict once it has released the caller's own stripe,
/// before the victim's history goes to the stash (M5).
pub(crate) static EARLY_RELEASED: Hook = Hook::new();
/// STASH_ARRIVE runs as a history of the identity arrives in the stash or the
/// wait room (stash_put_as, stash_wait): the tests' check that every arrival
/// outside ConstantTime holds its claim stripe, as stash_live needs. It passes
/// the address of the filter's Core, the hook's *Filter in Go: arrivals also
/// come from other filters' Background placers, and each is judged against
/// its own filter's stripes.
pub(crate) static STASH_ARRIVE: Hook<(usize, u64)> = Hook::new();
pub(crate) static STAMPED: Hook = Hook::new();
pub(crate) static STAMPING: Hook = Hook::new();
pub(crate) static PLACING: Hook = Hook::new();
/// In ReadFrom, once it has moved the built-in clock on, before the cached
/// tick follows (TestCoarseClockRestoreRefresh).
pub(crate) static CLOCK_MOVED: Hook = Hook::new();
pub(crate) static SWEEPING: Hook = Hook::new();
pub(crate) static PICKED: Hook<isize> = Hook::new();
pub(crate) static INSTALLING: Hook<isize> = Hook::new();
pub(crate) static BUMPING: Hook<isize> = Hook::new();
pub(crate) static BUMPED: Hook<isize> = Hook::new();
pub(crate) static OPEN_SEEN: Hook<isize> = Hook::new();
pub(crate) static SWEEP_SEEN: Hook<isize> = Hook::new();
pub(crate) static SWEEP_READ: Hook<isize> = Hook::new();
pub(crate) static HOT_ADDING: Hook<isize> = Hook::new();
pub(crate) static SLOT_READ: Hook<isize> = Hook::new();
pub(crate) static HOT_DROPPING: Hook = Hook::new();
pub(crate) static HOT_TAKEN: Hook<isize> = Hook::new();
pub(crate) static UNPOINTING: Hook<isize> = Hook::new();
pub(crate) static CLEARING: Hook<isize> = Hook::new();
/// RESTORE_ADD runs in hot_add when it counts a hot restore's touch (slot
/// -1: miss's add, after the history went in or waits with the touch's
/// push), before the add (lab/sw W11).
pub(crate) static RESTORE_ADD: Hook = Hook::new();
/// SKETCH_PART, if set, is given the overflow table's part of an answer for
/// h (its Upper) each time add_sketch adds one: the tests' check of Upper
/// against a key's events takes out the part the call itself added (lab/sw
/// W10b), which reads around the call can miss while other callers sweep the
/// table. `(h, upper)`.
pub(crate) static SKETCH_PART: Hook<(u64, i64)> = Hook::new();

// GHOST_READ runs after the overflow table's estimate loads its buckets,
// before it checks the epoch again; GHOST_READING after it loads a bucket's
// other words, before word 0, which holds the floors; GHOST_ADDING after an
// add's pass loads the epoch, before it scans its buckets; GHOST_FLOOR after
// a floor raise loads the epoch, before it loads the floor. The last two open
// the window an epoch move must not slip into: what the pass loads next it
// decodes against an epoch that may no longer be current.
pub(crate) static GHOST_READ: Hook = Hook::new();
pub(crate) static GHOST_READING: Hook = Hook::new();
pub(crate) static GHOST_ADDING: Hook = Hook::new();
pub(crate) static GHOST_FLOOR: Hook = Hook::new();
/// GHOST_SCANNING runs after scan_estimate loads the epoch, before the scan
/// (TestGhostScanAcrossEpoch).
pub(crate) static GHOST_SCANNING: Hook = Hook::new();

/// testNoOneStep turns the one-step repeat off (tests: the twin in
/// TestOneStepMatchesTouch).
pub(crate) static NO_ONE_STEP: AtomicBool = AtomicBool::new(false);

/// ONE_STEP runs after one_step's loads, before its swap (testHookOneStep).
pub(crate) static ONE_STEP: Hook = Hook::new();

/// testNoLineBits: searches neither read nor set the line bits (tests: the
/// twin in TestLineBitsMatchSearch).
pub(crate) static NO_LINE_BITS: AtomicBool = AtomicBool::new(false);

/// LINE_SKIP runs when a search skips a line (testHookLineSkip).
pub(crate) static LINE_SKIP: Hook = Hook::new();

/// forceCT turns ConstantTime on in every filter (tests: `TF_CT=1`).
pub(crate) static FORCE_CT: AtomicBool = AtomicBool::new(false);

/// forceBG turns Background on in every filter (tests: `TF_BG=1`).
pub(crate) static FORCE_BG: AtomicBool = AtomicBool::new(false);

/// buzzOff turns buzz entries off in every filter (tests: the register's own
/// decisions, beside them).
pub(crate) static BUZZ_OFF: AtomicBool = AtomicBool::new(false);
