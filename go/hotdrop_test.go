package temporalfilter

import (
	"bytes"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

// TestSlotExitFreesHotEntry (claims A40): a hot key's history that its slot
// discards past the horizon gives its entry up at once: by a touch's reset
// (realign, with its 16-byte CAS and with its hold), by the sweep, and by an
// insert over the expired occupant. Before, the entry stayed held, and
// HotInUse counted it, until a promotion found no free entry and reclaimed
// it.
func TestSlotExitFreesHotEntry(t *testing.T) {
	const t0 = 60_000
	promoted := func(t *testing.T) (*Filter, uint64) {
		t.Helper()
		f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, Hot: 4,
			Clock: func() uint64 { return 1 }})
		if err != nil {
			t.Fatal(err)
		}
		k := mix64(1)
		for range 32 { // past the register's 31 events in a unit: promoted
			f.TouchAt(k, 0, t0)
		}
		if f.Promoted() != 1 || f.HotInUse() != 1 {
			t.Fatalf("K not promoted (promoted %d, in use %d)", f.Promoted(), f.HotInUse())
		}
		return f, k
	}
	t.Run("reset", func(t *testing.T) {
		realignModes(t, func(t *testing.T) {
			f, k := promoted(t)
			now := t0 + f.horizon + f.unit // K's history is past the horizon: its touch starts afresh
			f.TouchAt(k, 0, now)
			if n := f.HotInUse(); n != 0 {
				t.Fatalf("hot entries in use after K's reset: %d, want 0", n)
			}
			if r := f.CountAt(k, f.horizon, now); r.Count != 1 || r.Saturated {
				t.Fatalf("K reads %+v after its reset, want count 1", r)
			}
		})
	})
	t.Run("sweep", func(t *testing.T) {
		f, k := promoted(t)
		i := f.locate(k, fingerprint(k), tag(k))
		f.sweepLine(uint64(i/wordsPerLine), t0+f.horizon+1)
		if f.words[i] != 0 {
			t.Fatal("K's expired slot not swept")
		}
		if n := f.HotInUse(); n != 0 {
			t.Fatalf("hot entries in use after the sweep: %d, want 0", n)
		}
	})
	t.Run("insert", func(t *testing.T) {
		f, k := promoted(t)
		i := f.locate(k, fingerprint(k), tag(k))
		line, tL := uint64(i/wordsPerLine), t0+f.horizon+1
		// Fill K's line's other slots, live at tL, so a key of this line takes K's.
		for s := 0; s < wordsPerLine; s += 2 {
			if j := int(line)*wordsPerLine + s; j != i {
				f.words[j], f.words[j+1] = 0x7777<<48|tL, 0x777<<tagShift|1
			}
		}
		for j := uint64(1 << 40); ; j++ {
			if h := mix64(j); f.primary(h) == line && fingerprint(h) != fingerprint(k) {
				f.TouchAt(h, 0, tL)
				break
			}
		}
		if f.locate(k, fingerprint(k), tag(k)) == i {
			t.Fatal("K's expired slot not taken")
		}
		if n := f.HotInUse(); n != 0 {
			t.Fatalf("hot entries in use after an insert over K's expired slot: %d, want 0", n)
		}
	})
}

// TestStashDiscardFreesHotEntry (claims A53): K's hot history leaves its slot
// for the stash, or waits for a slot, and is discarded there past the horizon:
// another key's history takes its way, K comes back afresh or is stashed again,
// or the placer finds it expired. Or it is never kept: a newer history of K is
// there, or it has expired on the way to a full set. Its entry is given up at once, as a slot's
// is. Before, it stayed held until a reclaim, and a touch that had found K's
// slot added to it there, where nothing pointed.
func TestStashDiscardFreesHotEntry(t *testing.T) {
	const t0 = 200_000
	for _, by := range []string{"another key", "return", "stashed again", "wait", "wait return", "placer", "newer", "full"} {
		t.Run(by, func(t *testing.T) {
			f, k := hotRig(t, 7, t0)
			i, tL := slotsOf(f, k)[0], t0+f.horizon+1
			fp, tg := fingerprint(k), tag(k)
			id, w0, w1 := f.stashID(k, fp, tg), f.words[i], f.words[i+1]
			r1, _ := f.nextReg(0, tg, tL, tL, true)
			f.words[i], f.words[i+1] = 0, 0
			switch by {
			case "wait", "wait return":
				f.bg, f.bgManual = true, true
				f.stashWait(id, w0, w1, t0)
			case "placer":
				f.stashPutAs(id, w0, w1, t0, true)
			case "newer":
				f.stashPut(id, fp<<48|tL, r1, tL)
				f.stashPut(id, w0, w1, t0)
			case "full":
				fillStashSet(f, id, tL)
				f.stashPut(id, w0, w1, tL)
			default:
				f.stashPut(id, w0, w1, t0)
			}
			if err := hotRefs(f); err != "" {
				t.Fatal(err)
			}
			switch by {
			case "another key":
				fillStashSet(f, id, tL)
			case "return", "wait return":
				f.raiseStashUntil(tL) // another key's stashed history is live: the stash is read
				f.TouchAt(k, 0, tL)
			case "stashed again":
				f.stashPut(id, fp<<48|tL, r1, tL)
			case "wait":
				f.stashWait(id, fp<<48|tL, r1, tL)
			case "placer":
				for s := range uint64(len(f.stash.Load().e)) / stashWays {
					f.placeSet(f.stash.Load(), s, tL)
				}
			}
			if n := f.HotInUse(); n != 0 {
				t.Errorf("hot entries in use: %d, want 0", n)
			}
			if err := hotRefs(f); err != "" {
				t.Error(err)
			}
		})
	}
}

// TestExpiredStashWayKeepsSharedEntry (claims A40): K, hot, is evicted, and
// comes back at a clock that has its stashed history expired: afresh, and
// promoted to the same entry. Another key's history then takes the way that
// the old one had. K's entry stays: the way must not still point to it.
func TestExpiredStashWayKeepsSharedEntry(t *testing.T) {
	if forceCT || forceBG {
		t.Skip("ConstantTime and Background inserts don't install on the call path")
	}
	f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, Hot: 1,
		Clock: func() uint64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	const t0 = 200_000
	k := mix64(1)
	for range 32 {
		f.TouchAt(k, 0, t0)
	}
	fp, tg := fingerprint(k), tag(k)
	i, id := f.locate(k, fp, tg), f.stashID(k, fp, tg)
	if f.Promoted() != 1 || i < 0 || !isHot(f.words[i+1]) {
		t.Fatal("K not promoted")
	}
	w0, w1 := f.words[i], f.words[i+1]
	f.words[i], f.words[i+1] = 0, 0
	f.stashPut(id, w0, w1, t0)
	set, _ := f.stashSet(id)
	tL := t0 + 28*f.unit // past reclaim
	for range 32 {
		f.TouchAt(k, 0, tL)
	}
	if i = f.locate(k, fp, tg); f.Promoted() != 2 || i < 0 || f.words[i+1] != w1 {
		t.Fatal("K not promoted to its old entry")
	}
	for j := uint64(1 << 40); ; j++ { // another key of the set takes the expired way
		h := mix64(j)
		oid := f.stashID(h, fingerprint(h), tag(h))
		if s, _ := f.stashSet(oid); &s[0] != &set[0] || oid == id {
			continue
		}
		w1, _ := f.nextReg(0, tag(h), tL, tL, true)
		f.stashPut(oid, fingerprint(h)<<48|tL, w1, tL)
		break
	}
	if n := f.HotInUse(); n != 1 {
		t.Fatalf("hot entries in use: %d, want 1 (K's live one)", n)
	}
	f.TouchAt(k, 0, tL)
	if r := f.CountAt(k, f.horizon, tL); r.Upper < 33 {
		t.Fatalf("K reads %+v after another key took its expired stash way, want Upper >= 33", r)
	}
}

// hotRig: a filter with one hot entry, and K hot in it from 40 events at
// t0, in the first slot of line.
func hotRig(t *testing.T, line, t0 uint64) (*Filter, uint64) {
	t.Helper()
	f, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, Hot: 1,
		Clock: func() uint64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	f.ct, f.bg = false, false // inserts install on the call path (TF_CT, TF_BG)
	k := keyAt(f, line, twoLineFPs(f, line, 0x7100, 1)[0], 0x5a5)
	for range 40 { // past the register's 31 events in a unit: promoted
		f.TouchAt(k, 0, t0)
	}
	if ks := slotsOf(f, k); len(ks) != 1 || ks[0] != int(line*wordsPerLine) || f.Promoted() != 1 {
		t.Fatalf("setup: K in %v, promoted %d", ks, f.Promoted())
	}
	return f, k
}

// wantCount: K's events, n of them in the window, are all in its answer.
func wantCount(t *testing.T, f *Filter, k, window, now uint64, n int) {
	t.Helper()
	if r := f.CountAt(k, window, now); !r.Saturated && r.Upper < n {
		t.Errorf("K reads %+v after %d events: Upper below the truth", r, n)
	}
	if err := hotRefs(f); err != "" {
		t.Error(err)
	}
}

// TestSlotExitKeepsReturnedKeysEntry (claims A53): K's hot history is past the
// horizon, and N's insert takes K's slot, or relocates M over it, or a touch
// of K resets it, or the sweep clears it. As the slot's exit closes K's hot entry, K comes back on
// another goroutine: 100 events, which promote it to the same entry,
// reclaimed and given to K again. They must wait for the close. Closed after
// that, the entry already held K's new history, and K's next touch started
// afresh: K read 6 for its 106 events, with nothing in the answer to say so
// (the picture of case 2043 of the concurrent fuzzer).
func TestSlotExitKeepsReturnedKeysEntry(t *testing.T) {
	for _, by := range []string{"insert", "relocate", "reset", "sweep"} {
		t.Run(by, func(t *testing.T) {
			realignModes(t, func(t *testing.T) { slotExitKeepsReturnedKeysEntry(t, by) })
		})
	}
}

func slotExitKeepsReturnedKeysEntry(t *testing.T, by string) {
	const p, t0 = 7, 61_000
	line := uint64(p) // K's
	g := newMinuteFilter(t, 1000)
	m := keyAt(g, p, twoLineFPs(g, p, 0x7300, 1)[0], 0x5a7)
	if by == "relocate" {
		line = g.alt(p, fingerprint(m)) // M's other line
	}
	f, k := hotRig(t, line, t0)
	t1 := t0 + f.horizon + 4*f.unit // K's history past the horizon, and its entry past reclaim
	i := slotsOf(f, k)[0]
	var fn uint64 // N's other line isn't M's
	for _, c := range twoLineFPs(f, p, 0x7200, 64) {
		if f.alt(p, c) != f.alt(p, fingerprint(m)) {
			fn = c
			break
		}
	}
	n := keyAt(f, p, fn, 0x5a6)
	switch by {
	case "relocate": // N's lines full, M first in line p, its other line K's
		f.TouchAt(m, 0, t1)
		b := f.alt(p, fn)
		for j, l := range []uint64{p, p, p, b, b, b, b} {
			f.TouchAt(keyAt(f, l, 0x7400+uint64(j), 0x100+uint64(j)), 0, t1)
		}
	case "reset":
		n = k
	}
	var back chan struct{}
	var fired atomic.Bool
	testHookHotDropping = func() {
		if fired.CompareAndSwap(false, true) {
			back = during(func() {
				for range 100 {
					f.TouchAt(k, 0, t1)
				}
			})
			select {
			case <-back:
				t.Error("K's 100 events did not wait for the close of its old entry")
			default:
			}
		}
	}
	defer func() { testHookHotDropping = nil }()
	if by == "sweep" {
		f.sweepLine(line, t1)
	} else {
		f.TouchAt(n, 0, t1)
	}
	if back == nil {
		t.Fatal("K's old entry was not closed")
	}
	waitFor(t, back, "K's return")
	testHookHotDropping = nil
	if by == "relocate" && (len(slotsOf(f, m)) != 1 || slotsOf(f, m)[0] != i) {
		t.Fatalf("M in %v, not relocated over K", slotsOf(f, m))
	}
	for range 6 {
		f.TouchAt(k, 0, t1)
	}
	wantCount(t, f, k, 1, t1, 106)
}

// TestSlotExitAfterStalledTouches (claims A53): two touches of K, hot, each
// move its slot's last touch on and stall before they add to its entry. The
// slot then expires, 46 units after the entry's newest event, and N takes it.
// K comes back by a caller 6 units behind the slot's last touch: the entry,
// past reclaim by its clock too, is K's again, and its events are older than
// that last touch. No comparison of times tells the two uses of the entry
// apart; the order does: K's return waits for the close.
func TestSlotExitAfterStalledTouches(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const p, t0 = 7, 61_000
		f, k := hotRig(t, p, t0)
		at := func(units uint64) uint64 { return t0 + units*f.unit }
		n := keyAt(f, p, twoLineFPs(f, p, 0x7200, 1)[0], 0x5a6)
		var back chan struct{}
		var fired atomic.Bool
		testHookHotDropping = func() {
			if fired.CompareAndSwap(false, true) {
				back = during(func() {
					for range 100 {
						f.TouchAt(k, 0, at(40))
					}
				})
			}
		}
		stalled := 0
		testHookHotAdding = func(int) {
			switch stalled++; stalled {
			case 1:
				f.TouchAt(k, 0, at(46)) // the second
			case 2:
				testHookHotAdding = nil
				f.TouchAt(n, 0, at(71))
				if back != nil {
					waitFor(t, back, "K's return")
				}
			}
		}
		defer func() { testHookHotAdding, testHookHotDropping = nil, nil }()
		f.TouchAt(k, 0, at(23)) // the first
		if stalled != 2 || back == nil {
			t.Fatalf("%d touches stalled, K back %v", stalled, back != nil)
		}
		for range 6 {
			f.TouchAt(k, 0, at(46))
		}
		wantCount(t, f, k, 10*f.unit, at(46), 107) // without the touch at 23
	})
}

// fillStashSet puts four histories heavier than K's, live at now, in K's set.
func fillStashSet(f *Filter, id, now uint64) {
	f.allocStash()
	set, _ := f.stashSet(id)
	r := register{31, 31, 63, 127, 255, 255, 511}
	for j, put := uint64(1<<40), 0; put < stashWays; j++ {
		h := mix64(j)
		oid := f.stashID(h, fingerprint(h), tag(h))
		if s, _ := f.stashSet(oid); &s[0] != &set[0] || oid == id {
			continue
		}
		f.stashPut(oid, fingerprint(h)<<48|satBit|now, tag(h)<<tagShift|r.pack(), now)
		put++
	}
}

// TestReclaimForgetsStashWay (claims A53): K, hot, is evicted, and comes back
// by a caller whose clock has its stashed history expired: afresh, and
// promoted to the same entry, reclaimed. The way was left in the stash,
// pointing to the entry, and to a caller 27 units behind it was still live:
// one that needed the way spilled it and closed K's new entry. K read 6 for
// 46 events. The reclaim now clears the way.
func TestReclaimForgetsStashWay(t *testing.T) {
	const t0 = 200_000
	f, k := hotRig(t, 7, t0)
	i := slotsOf(f, k)[0]
	id, w0, w1 := f.stashID(k, fingerprint(k), tag(k)), f.words[i], f.words[i+1]
	f.words[i], f.words[i+1] = 0, 0
	f.stashPut(id, w0, w1, t0)
	t1 := t0 + 28*f.unit
	for range 40 {
		f.TouchAt(k, 0, t1)
	}
	if f.Promoted() != 2 || f.HotInUse() != 1 {
		t.Fatalf("K back, promoted %d, in use %d", f.Promoted(), f.HotInUse())
	}
	fillStashSet(f, id, t0+f.unit)
	for range 6 {
		f.TouchAt(k, 0, t1)
	}
	wantCount(t, f, k, 1, t1, 46)
}

// TestReclaimedEntryIsNotStashed (claims A53): N evicts K, hot. After N takes
// K's words and before it stashes them, a promotion of K2 by a faster caller
// reclaims K's entry: no way points to it yet, so the reclaim has none to
// clear. The stash must not keep K's pointer: once the entry was K's again,
// the way would share it.
func TestReclaimedEntryIsNotStashed(t *testing.T) {
	const p, t0 = 7, 200_000
	f, k := hotRig(t, p, t0)
	i, id := slotsOf(f, k)[0], f.stashID(k, fingerprint(k), tag(k))
	n := keyAt(f, p, twoLineFPs(f, p, 0x7200, 1)[0], 0x5a6)
	k2 := keyAt(f, 100, twoLineFPs(f, 100, 0x7500, 1)[0], 0x5a8)
	fired := false
	testHookInstalling = func(j int) {
		if !fired && j == i {
			fired = true
			for range 40 {
				f.TouchAt(k2, 0, t0+28*f.unit)
			}
		}
	}
	defer func() { testHookInstalling = nil }()
	vw0, vw1 := f.words[i], f.words[i+1]
	if f.evict(p, fingerprint(n)<<48|t0, tag(n)<<tagShift|1, t0, n>>(64-claimStripeBits), nil, i, vw0, vw1, nil) != i || !fired {
		t.Fatal("N did not evict K")
	}
	if f.Promoted() != 2 || f.hotGone(f.stashID(k2, fingerprint(k2), tag(k2)), f.words[slotsOf(f, k2)[0]+1]) {
		t.Fatal("K2 does not have K's entry")
	}
	if set, _ := f.stashSet(id); set != nil {
		for _, e := range set {
			if e.id == id {
				t.Errorf("the stash keeps K's pointer %#x to an entry that is K2's", e.w1)
			}
		}
	}
	if err := hotRefs(f); err != "" {
		t.Error(err)
	}
}

// TestReclaimedEntryStopsWaiting (claims A53): K, hot, waits for a slot, and a
// promotion of K2 by a faster caller reclaims its entry: while a touch that
// took K out of the wait room holds its words, to put them back, or while the
// placer does, K's way marked busy, and another key takes the slot it found.
// The reclaim can't clear the way, so K's pointer must not go back to it.
func TestReclaimedEntryStopsWaiting(t *testing.T) {
	const p, t0 = 7, 200_000
	for _, by := range []string{"touch", "placer"} {
		t.Run(by, func(t *testing.T) {
			f, k := hotRig(t, p, t0)
			i, id := slotsOf(f, k)[0], f.stashID(k, fingerprint(k), tag(k))
			w0, w1 := f.words[i], f.words[i+1]
			f.words[i], f.words[i+1] = 0, 0
			k2 := keyAt(f, 100, twoLineFPs(f, 100, 0x7500, 1)[0], 0x5a8)
			reclaim := func() {
				for range 40 {
					f.TouchAt(k2, 0, t0+28*f.unit)
				}
			}
			if by == "touch" {
				reclaim()
				f.stashWait(id, w0, w1, t0)
			} else {
				f.stashWait(id, w0, w1, t0)
				n := keyAt(f, p, twoLineFPs(f, p, 0x7200, 1)[0], 0x5a6)
				testHookPlacing = func() {
					testHookPlacing = nil
					reclaim()
					f.TouchAt(n, 0, t0)
				}
				defer func() { testHookPlacing = nil }()
				f.placeNext(f.room.Load(), t0)
				if s := slotsOf(f, n); len(s) != 1 || s[0] != i {
					t.Fatalf("N in %v, want slot %d", s, i)
				}
			}
			if f.Promoted() != 2 || len(slotsOf(f, k)) != 0 {
				t.Fatalf("promoted %d, K in %v", f.Promoted(), slotsOf(f, k))
			}
			set, _ := f.room.Load().set(id)
			for _, e := range set {
				if e.id == id {
					t.Errorf("the wait room keeps K's pointer %#x to an entry that is K2's", e.w1)
				}
			}
			if err := hotRefs(f); err != "" {
				t.Error(err)
			}
			if n := f.deferred.Load(); n != 0 {
				t.Errorf("%d keys wait, want 0", n)
			}
		})
	}
}

// TestStaleAddWaitsForPromotion (claims A53): a touch T of K, hot, moves its
// slot's last touch and stalls before it adds to K's entry, which K2 then
// reclaims and gives back by a demotion. K, its register full again, takes the
// same entry for a promotion, and before word1 points to it T resumes and N
// moves K to its other line: the promotion fails and gives the entry back.
// T's add must not be in it. It found the entry K's and added, and its event
// went with the entry: K read 32 for 33 events.
func TestStaleAddWaitsForPromotion(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const p, t0 = 7, 61_000
		f, k := hotRig(t, p, t0)
		at := func(units uint64) uint64 { return t0 + units*f.unit }
		release := make(chan struct{})
		var stalled atomic.Bool
		testHookHotAdding = func(int) {
			if stalled.CompareAndSwap(false, true) {
				<-release
			}
		}
		stale := during(func() { f.TouchAt(k, 0, at(23)) }) // T
		if !stalled.Load() {
			t.Fatal("T did not reach K's entry")
		}
		k2 := keyAt(f, 100, twoLineFPs(f, 100, 0x7500, 1)[0], 0x5a8)
		for range 40 {
			f.TouchAt(k2, 0, at(27))
		}
		f.TouchAt(k2, 0, at(34))
		if f.Promoted() != 2 || f.HotInUse() != 0 {
			t.Fatalf("K2 promoted %d, in use %d: not reclaimed and demoted", f.Promoted(), f.HotInUse())
		}
		a, fn := f.alt(p, fingerprint(k)), uint64(0)
		for _, c := range twoLineFPs(f, p, 0x7200, 64) {
			if f.alt(p, c) != a {
				fn = c
				break
			}
		}
		b, n := f.alt(p, fn), keyAt(f, p, fn, 0x5a6)
		for j, l := range []uint64{p, p, p, b, b, b, b} { // N's lines full, K's other line empty
			f.TouchAt(keyAt(f, l, 0x7300+uint64(j), 0x100+uint64(j)), 0, at(34))
		}
		for range 31 {
			f.TouchAt(k, 0, at(34))
		}
		taken := false
		testHookHotTaken = func(int) {
			if !taken {
				taken = true
				close(release)
				select {
				case <-stale:
				case <-time.After(20 * time.Millisecond):
				}
				f.TouchAt(n, 0, at(34))
			}
		}
		defer func() { testHookHotAdding, testHookHotTaken = nil, nil }()
		f.TouchAt(k, 0, at(34))
		if ks := slotsOf(f, k); !taken || len(ks) != 1 || uint64(ks[0]/wordsPerLine) != a {
			t.Fatalf("K in %v, taken %v: N did not move it during its promotion", ks, taken)
		}
		waitFor(t, stale, "T")
		wantCount(t, f, k, 20*f.unit, at(34), 33)
	})
}

// TestDemotionChecksSlot (claims A53): a touch of K adds to K's entry with the
// slot it found K in, where a key of K's tag now has a pointer to the same
// entry, left from before the entry was K's. The add starts a unit with counts
// that fit a register, and hands them back to the slot: only if it is K's. It
// compared word1 alone, and K's history went to the other key.
func TestDemotionChecksSlot(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const t0 = 61_000
		f, k := hotRig(t, 7, t0)
		i, now := slotsOf(f, k)[0], t0+7*f.unit
		o := keyAt(f, 100, twoLineFPs(f, 100, 0x7500, 1)[0], tag(k))
		f.TouchAt(o, 0, now)
		j := slotsOf(f, o)[0]
		f.words[j+1] = f.words[i+1]
		if !f.stampAdd(k, i, j, now) {
			t.Fatal("the add found the entry not K's")
		}
		if !isHot(f.words[j+1]) {
			t.Errorf("K's counts were handed to the other key's slot: %#x", f.words[j+1])
		}
		wantCount(t, f, k, f.horizon, now, 41)
	})
}

// stampAdd: a touch of K (in slot i) at now that found it in slot j before.
func (f *Filter) stampAdd(k uint64, i, j int, now uint64) bool {
	f.words[i] = f.words[i]&^tsMask | now
	return f.hotAdd(f.words[i+1], f.stashID(k, fingerprint(k), tag(k)), now, &f.words[j+1], f.words[i]>>47)
}

// TestStaleAddKeepsPromotedEntry (claims A53): a touch T of K finds K's entry
// another key's (K2 reclaimed it) and stalls before a register replaces the
// pointer. K2 gives the entry back, and touches of K in the same tick replace
// the pointer, count, and promote K to the same entry: both words of the slot
// are again what T read, but the entry is K's. T took it for the dead one and
// closed it: K read 1 for 41 events.
func TestStaleAddKeepsPromotedEntry(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const t0 = 61_000
		f, k := hotRig(t, 7, t0)
		w1 := f.words[slotsOf(f, k)[0]+1]
		k2 := keyAt(f, 100, twoLineFPs(f, 100, 0x7500, 1)[0], 0x5a8)
		for range 40 {
			f.TouchAt(k2, 0, t0+27*f.unit)
		}
		stalled := false
		testHookUnpointing = func(int) {
			if stalled {
				return
			}
			stalled = true
			f.TouchAt(k2, 0, t0+34*f.unit) // its entry handed back
			for range 40 {
				f.TouchAt(k, 0, t0)
			}
			if a := f.words[slotsOf(f, k)[0]+1]; a != w1 {
				t.Errorf("setup: word1 %#x, want %#x again", a, w1)
			}
		}
		defer func() { testHookUnpointing = nil }()
		f.TouchAt(k, 0, t0) // T
		if !stalled {
			t.Fatal("T did not find K's entry another key's")
		}
		wantCount(t, f, k, 1, t0, 41)
	})
}

// fullRig: K2 hot in the one entry, and K with a register that is full in
// every bucket, nothing spilled yet, all at t0.
func fullRig(t *testing.T, t0 uint64) (f *Filter, k, k2 uint64) {
	t.Helper()
	f, k2 = hotRig(t, 100, t0)
	k = keyAt(f, 7, twoLineFPs(f, 7, 0x7500, 1)[0], 0x5a8)
	f.TouchAt(k, 0, t0)
	i, r := slotsOf(f, k)[0], register{31, 31, 63, 127, 255, 255, 511}
	f.words[i+1] = f.words[i+1]&^regMask | r.pack()
	return f, k, k2
}

const fullCount = 31 + 31 + 63 + 127 + 255 + 255 + 511

// TestPromotionSeesSpill (claims A54): K's register is full, and two touches
// overflow it, T1 with no entry free and T2 promoting K. T1 can't count its
// event and sets the saturated bit instead; the entry must not go in without
// it. First T1 stalls before it sets the bit, and T2's entry is in by then:
// T1 must look again. Then T2 stalls between its entry and word1, and T1 sets
// the bit: T2's entry, copied without it, must not go in. K read 1274 for
// 1275 events, not Saturated.
func TestPromotionSeesSpill(t *testing.T) {
	for _, first := range []string{"promotion", "spill"} {
		t.Run(first, func(t *testing.T) {
			realignModes(t, func(t *testing.T) {
				const t0 = 61_000
				f, k, k2 := fullRig(t, t0)
				free := func() { f.TouchAt(k2, 0, t0+7*f.unit) } // K2's entry handed back
				other := false
				if first == "promotion" {
					testHookBumping = func(int) {
						if !other {
							other = true
							free()
							f.TouchAt(k, 0, t0) // T2
						}
					}
				} else {
					free()
					testHookHotTaken = func(int) {
						if !other {
							other = true
							f.TouchAt(k, 0, t0) // T1
						}
					}
				}
				defer func() { testHookBumping, testHookHotTaken = nil, nil }()
				f.TouchAt(k, 0, t0)
				if !other || f.Promoted() < 2 || f.HotRefused() == 0 {
					t.Fatalf("other touch %v, promoted %d, refused %d", other, f.Promoted(), f.HotRefused())
				}
				wantCount(t, f, k, f.horizon, t0, fullCount+2)
			})
		})
	}
}

// TestPromotionChecksUnit (claims A54): K is so fast that its register is full
// within every unit, with no entry free. One comes free, and a touch T of K
// takes it, copies the register, and stalls over the start of the next unit.
// 1300 events there fill the register again: word1 is what T copied, bit for
// bit, and stands for another unit. T's entry, dated to the old one, must not
// go in: K read 32 for the new unit's 1300 events, not Saturated.
func TestPromotionChecksUnit(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const t0 = 61_000
		f, k, k2 := fullRig(t, t0)
		i, w1 := slotsOf(f, k)[0], uint64(0)
		f.TouchAt(k, 0, t0)           // spilled: Saturated
		f.TouchAt(k2, 0, t0+7*f.unit) // its entry handed back
		w1 = f.words[i+1]
		stalled := false
		testHookHotTaken = func(int) {
			if !stalled {
				stalled = true
				for range 1300 {
					f.TouchAt(k, 0, t0+f.unit)
				}
				if f.words[i+1] != w1 {
					t.Errorf("setup: word1 %#x, want %#x again", f.words[i+1], w1)
				}
			}
		}
		defer func() { testHookHotTaken = nil }()
		f.TouchAt(k, 0, t0) // T
		if !stalled {
			t.Fatal("T was not promoting K")
		}
		wantCount(t, f, k, 1, t0+f.unit, 1300)
	})
}

// TestClearSatChecksRegister (claims A54): K's saturated bit is left over from
// a bucket that has aged out. A touch C finds no bucket hot and stalls before
// it clears the bit. Two touches fill the newest bucket and spill: the second
// finds the bit set and leaves it so. C's clear must not take it: K read 31
// for the unit's 32 events, not Saturated.
func TestClearSatChecksRegister(t *testing.T) {
	realignModes(t, func(t *testing.T) {
		const t0 = 61_000
		f := newMinuteFilter(t, 1000)
		f.hotN = 0
		k := keyAt(f, 7, twoLineFPs(f, 7, 0x7100, 1)[0], 0x5a5)
		for range 29 {
			f.TouchAt(k, 0, t0)
		}
		i, stalled := slotsOf(f, k)[0], false
		f.words[i] |= satBit
		testHookClearing = func(int) {
			if !stalled {
				stalled = true
				f.TouchAt(k, 0, t0)
				f.TouchAt(k, 0, t0)
			}
		}
		defer func() { testHookClearing = nil }()
		f.TouchAt(k, 0, t0) // C
		if !stalled {
			t.Fatal("C did not clear the bit")
		}
		wantCount(t, f, k, 1, t0, 32)
	})
}

// TestSnapshotForgetsSharedWay (claims A53): a snapshot of a version that left
// a way pointing to the entry K's slot uses, or to another key's, is read
// without it. So is a way whose identity no line has, which no filter writes.
func TestSnapshotForgetsSharedWay(t *testing.T) {
	const t0 = 200_000
	f, k := hotRig(t, 7, t0)
	i := slotsOf(f, k)[0]
	id := f.stashID(k, fingerprint(k), tag(k))
	f.allocStash()
	set, _ := f.stashSet(id)
	set[1] = stashEntry{id, f.words[i]&^dispBit - 10, f.words[i+1]} // K's own, shared
	f.stash.Load().e[0] = stashEntry{id ^ 1, f.words[i]&^dispBit - 10, f.words[i+1] ^ 1<<tagShift}
	if hotRefs(f) == "" {
		t.Fatal("setup: the state is sound")
	}
	var b bytes.Buffer
	if _, err := f.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	g, err := New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, Hot: 1,
		Clock: func() uint64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	g.ct, g.bg = false, false
	if _, err := g.ReadFrom(&b); err != nil {
		t.Fatal(err)
	}
	if err := hotRefs(g); err != "" {
		t.Errorf("after the load: %s", err)
	}
	if r, w := g.CountAt(k, g.horizon, t0), f.CountAt(k, f.horizon, t0); r != w {
		t.Errorf("K reads %+v after the load, %+v before", r, w)
	}
	wild := f.lines<<28 | id&(1<<28-1)
	f.hot.Load().e[hotIdx(f.words[i+1])].id.Store(wild)
	f.stash.Load().e[0] = stashEntry{wild, f.words[i]&^dispBit - 10, f.words[i+1]}
	b.Reset()
	if _, err := f.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	if _, err := g.ReadFrom(&b); err != nil {
		t.Fatal(err)
	}
	if err := hotRefs(g); err != "" || g.HotInUse() != 0 {
		t.Errorf("after the load of a way of no line's: %s, in use %d", err, g.HotInUse())
	}

	// Nor does one write a hot way without the hot entries.
	f.hot.Store(nil)
	b.Reset()
	if _, err := f.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	if g, err = New(Config{Capacity: 1000, Horizon: time.Minute, Resolution: time.Millisecond, Hot: 1,
		Clock: func() uint64 { return 1 }}); err != nil {
		t.Fatal(err)
	}
	g.ct, g.bg = false, false
	if _, err := g.ReadFrom(&b); err != nil {
		t.Fatal(err)
	}
	for _, e := range g.stash.Load().e {
		if e.id != 0 {
			t.Errorf("after the load of a way without the hot entries: %+v kept", e)
		}
	}
}

// hotRefs checks a quiescent filter's hot entries (hot.go): a way of the
// stash or the wait room points only to its own key's entry, and an entry that
// is a key's has one reference by the key. It returns what is wrong, or "".
func hotRefs(f *Filter) string {
	t := f.hot.Load()
	if t == nil {
		return ""
	}
	refs := map[uint64]int{}
	for i := 0; i < len(f.words); i += 2 {
		if w0, w1 := f.words[i], f.words[i+1]; w0 != 0 && w1>>tagShift != tagBusy && isHot(w1) &&
			t.e[hotIdx(w1)].id.Load() == f.slotID(uint64(i/wordsPerLine), w0, w1) {
			refs[hotIdx(w1)]++
		}
	}
	for _, p := range []*stashTable{f.stash.Load(), f.room.Load()} {
		if p == nil {
			continue
		}
		for _, e := range p.e {
			if e.id == 0 || e.w1>>tagShift == tagBusy || !isHot(e.w1) {
				continue
			}
			if o := t.e[hotIdx(e.w1)].id.Load(); o != e.id {
				return fmt.Sprintf("a way of key %#x points to hot entry %d, which is %#x's", e.id, hotIdx(e.w1), o)
			}
			refs[hotIdx(e.w1)]++
		}
	}
	for idx := range t.e {
		if id, n := t.e[idx].id.Load(), refs[uint64(idx)]; id != 0 && n != 1 {
			return fmt.Sprintf("hot entry %d has %d references by its key %#x, want 1", idx, n, id)
		}
	}
	return ""
}
