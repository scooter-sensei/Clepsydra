#!/usr/bin/env bash
# Model checks of the slot protocol (verify/tla/*.tla) with TLC.
#
#   verify/tla.sh [model...]   WaitRoom, RegisterEpoch, SlotUnit, Relocate, RoomWays, SlotHold,
#                              TagStripe, BumpABA, HotEntry, StashSet,
#                              StashScan, EarlyRelease
#                              (default: all): the protocol as committed at
#                              a few sizes, then each guard undone (each
#                              must break an invariant)
#
# Needs java (11 or later) and tla2tools.jar (TLA+ tools 1.7.4, from
# github.com/tlaplus/tlaplus/releases), at $TLA2TOOLS or
# ~/tools/tla/tla2tools.jar. Each run translates the PlusCal (pcal.trans) in
# a scratch directory, so the committed .tla stays as written. Prints one
# line per run and exits non-zero if a run's outcome isn't the one wanted.
# TLA_BIG=1 adds the large sizes the claims cite (WaitRoom 2 touchers x 2
# rounds, 72 M states; RegisterEpoch 3 touchers, 52 M states: tens of
# minutes each; SlotUnit 3 touchers, 4.7-61 M states, but by hold from a
# hot pointer 1.17 G states in 24 hours, and with a reclaimed entry more
# than 29 hours: their state files outgrow a /tmp held in memory, so set
# TMPDIR to a disk, and they fill a 7 GB WSL's page cache until it stops
# answering; the scratch directory, tlc.log included, goes when the script
# exits, so copy a long run's log out). TLC_WORKERS (default 4) sets TLC's
# threads.
set -uo pipefail
cd "$(dirname "$0")/tla"
J=${TLA2TOOLS:-$HOME/tools/tla/tla2tools.jar}
[ -f "$J" ] || { echo "tla2tools.jar not found (set TLA2TOOLS)"; exit 2; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bad=0
runs=0

# run <want: ok|violation> <model> <label> <invariants> <constant definitions...>
run() {
	local want=$1 m=$2 label=$3 inv=$4 got=ok states why c d
	shift 4
	runs=$((runs + 1))
	d="$tmp/$m-$runs"
	mkdir -p "$d" && tr -d '\r' <"$m.tla" >"$d/$m.tla"
	(cd "$d" && java -cp "$J" pcal.trans -nocfg "$m.tla" >pcal.log 2>&1) || { cat "$d/pcal.log"; bad=1; return; }
	{
		echo "SPECIFICATION Spec"
		echo "CONSTANTS"
		for c in "$@"; do echo "  $c"; done
		echo "INVARIANTS $inv"
	} >"$d/$m.cfg"
	(cd "$d" && java -XX:+UseParallelGC -cp "$J" tlc2.TLC -workers "${TLC_WORKERS:-4}" -cleanup "$m" >tlc.log 2>&1)
	grep -q 'is violated\|Deadlock reached\|^Error:' "$d/tlc.log" && got=violation
	states=$(grep -o '[0-9,]* distinct states found' "$d/tlc.log" | tail -1)
	why=$(grep -m1 -o 'Invariant [A-Za-z0-9]* is violated\|Deadlock reached\|unexpected exception\|Parsing or semantic analysis failed' "$d/tlc.log")
	printf '%-13s %-40s %-9s (want %s) %s%s\n' "$m" "$label" "$got" "$want" "$states" "${why:+; $why}"
	[ "$got" = "$want" ] || bad=1
}

# procs <prefix> <n>: a TLA+ set of n process names.
procs() {
	local s="" i
	for i in $(seq "$2"); do s="$s${s:+, }\"$1$i\""; done
	echo "{$s}"
}

# WaitRoom (claims A20): Background's wait room against touches and reads.
waitroom() {
	local inv="NoDup ReadNotLow NoFresh Conserved" sz v
	local sizes="1 1,2 1,1 2"
	[ "${TLA_BIG:-}" = 1 ] && sizes="$sizes,2 2"
	IFS=, read -ra szs <<<"$sizes"
	for sz in "${szs[@]}"; do
		set -- $sz
		run ok WaitRoom "fixed, $1 toucher(s), $2 round(s)" "$inv" "Touchers = $(procs t "$1")" "Rounds = $2" 'Variant = "fixed"'
	done
	for v in noTouchMove lateBegin earlyDone noPlacerMove noBusyWait; do
		run violation WaitRoom "$v" "$inv" "Touchers = $(procs t 1)" "Rounds = 1" "Variant = \"$v\""
	done
}

# RegisterEpoch (claims A21, A33): a register's 4-bit epoch against its last touch.
registerepoch() {
	local inv="NotAged Kept ReaderRight" c='Clocks = {101, 107, 108, 116, 126}' v i
	run ok RegisterEpoch "fixed, 2 touchers" "$inv" "Touchers = $(procs t 2)" "$c" 'Variant = "fixed"' "H = 24"
	[ "${TLA_BIG:-}" = 1 ] && run ok RegisterEpoch "fixed, 3 touchers" "$inv" "Touchers = $(procs t 3)" "$c" 'Variant = "fixed"' "H = 24"
	for i in NotAged Kept ReaderRight; do
		run violation RegisterEpoch "old (before c026b30): $i" "$i" "Touchers = $(procs t 2)" "$c" 'Variant = "old"' "H = 24"
	done
	for v in noHold ownRef noWait noReread; do
		run violation RegisterEpoch "$v" "$inv" "Touchers = $(procs t 2)" "$c" "Variant = \"$v\"" "H = 24"
	done
	# Realign by one CAS of both words (no hold): with the count's CAS of
	# word1 alone (cas2r, claims A33 as first committed), or with the count's
	# CAS comparing word0 too (cas2: as committed on amd64, claims A29; first
	# tried as E21).
	for v in cas2r cas2; do
		local what=A33
		[ $v = cas2 ] && what="amd64, A29"
		run ok RegisterEpoch "$v ($what), 2 touchers" "$inv" "Touchers = $(procs t 2)" "$c" "Variant = \"$v\"" "H = 24"
		[ "${TLA_BIG:-}" = 1 ] && run ok RegisterEpoch "$v ($what), 3 touchers" "$inv" "Touchers = $(procs t 3)" "$c" "Variant = \"$v\"" "H = 24"
	done
	run violation RegisterEpoch "cas2NoReread: ReaderRight" ReaderRight "Touchers = $(procs t 2)" "$c" 'Variant = "cas2NoReread"' "H = 24"
}

# SlotUnit (claims D29): a register stores no unit and is read at word0's;
# realign, stamp, demote and unpoint keep the pair at one unit.
slotunit() {
	local inv="Aligned ReaderRight" c='Clocks = {1, 2, 3}' v s r
	for v in cas2 hold; do
		for s in reg ptr; do
			for r in FALSE TRUE; do
				[ $s = reg ] && [ $r = TRUE ] && continue
				run ok SlotUnit "$v, start $s, reclaim $r, 2 touchers" "$inv" "Touchers = $(procs t 2)" "$c" "Variant = \"$v\"" "Start = \"$s\"" "Reclaim = $r"
				[ "${TLA_BIG:-}" = 1 ] && run ok SlotUnit "$v, start $s, reclaim $r, 3 touchers" "$inv" "Touchers = $(procs t 3)" "$c" "Variant = \"$v\"" "Start = \"$s\"" "Reclaim = $r"
			done
		done
	done
	for r in Aligned ReaderRight; do
		run violation SlotUnit "lockfreeUnit (no stored unit, no realign): $r" "$r" "Touchers = $(procs t 2)" "$c" 'Variant = "lockfreeUnit"' 'Start = "reg"' 'Reclaim = FALSE'
	done
	run violation SlotUnit "plainStamp" "$inv" "Touchers = $(procs t 2)" "$c" 'Variant = "plainStamp"' 'Start = "ptr"' 'Reclaim = FALSE'
	run violation SlotUnit "plainDemote" "$inv" "Touchers = $(procs t 2)" "$c" 'Variant = "plainDemote"' 'Start = "ptr"' 'Reclaim = FALSE'
	run violation SlotUnit "plainUnpoint" "$inv" "Touchers = $(procs t 2)" "$c" 'Variant = "plainUnpoint"' 'Start = "ptr"' 'Reclaim = TRUE'
}

# Relocate (claims A23): a relocation's copy, hidden until its hand-off,
# against the key's touches, a read and an eviction.
relocate() {
	local inv="ReadNotLow TouchNotLow OneHome Conserved" e cf r v
	local k='Touches = 1' rd='Reads = 1' ev='Evict = TRUE' first='CopyFirst = TRUE'
	for e in FALSE TRUE; do
		for cf in TRUE FALSE; do
			run ok Relocate "hidden, evict $e, copy first $cf" "$inv" "$k" "$rd" "Evict = $e" "CopyFirst = $cf" 'Variant = "hidden"'
		done
	done
	if [ "${TLA_BIG:-}" = 1 ]; then
		run ok Relocate "hidden, 2 touches, evict, copy first" "$inv" 'Touches = 2' "$rd" "$ev" "$first" 'Variant = "hidden"'
	fi
	for r in NotMoved NotAbandoned NotEvicted; do
		run violation Relocate "hidden, reachable: $r" "$r" "$k" "$rd" "$ev" "$first" 'Variant = "hidden"'
	done
	run violation Relocate "visible (before A23): a read" "ReadNotLow" "$k" "$rd" 'Evict = FALSE' "$first" 'Variant = "visible"'
	run violation Relocate "visible: a touch" "TouchNotLow" 'Touches = 2' 'Reads = 0' 'Evict = FALSE' "$first" 'Variant = "visible"'
	run violation Relocate "visible: an event lost" "Conserved" 'Touches = 2' 'Reads = 0' "$ev" "$first" 'Variant = "visible"'
	for v in noMoveCount noHandoffCheck; do
		run violation Relocate "$v" "$inv" "$k" "$rd" "$ev" "$first" "Variant = \"$v\""
	done
	run ok Relocate "hiddenNoEvictCheck" "$inv" "$k" "$rd" "$ev" "$first" 'Variant = "hiddenNoEvictCheck"'
}

# RoomWays (claims A24): one wait-room set shared by a key the placer
# commits and a key that waits beside it.
roomways() {
	local inv="KKept KOwn LOnce" w i
	for w in 1 2; do
		run ok RoomWays "fixed, $w way(s)" "$inv" 'Variant = "fixed"' "Ways = $w"
	done
	for i in KKept KOwn; do
		run violation RoomWays "old (before A24): $i" "$i" 'Variant = "old"' "Ways = 2"
	done
}

# SlotHold (claims A26, A27): a hold of an occupied slot (the decay sweep,
# an insert over an expired entry) against the occupant's touches.
slothold() {
	local inv="NoDup NoZombie Kept NoStuck" h lr r
	for h in sweep insert; do
		for lr in "TRUE FALSE" "FALSE TRUE" "TRUE TRUE"; do
			read -r l re <<<"$lr"
			run ok SlotHold "fixed, $h, lagging $l, reinsert $re" "$inv" 'Variant = "fixed"' "Holder = \"$h\"" "Lagging = $l" "Reinsert = $re"
		done
	done
	for r in NeverTaken NeverPutBack NeverWaited; do
		run violation SlotHold "fixed, reachable: $r" "$r" 'Variant = "fixed"' 'Holder = "sweep"' 'Lagging = TRUE' 'Reinsert = TRUE'
	done
	run violation SlotHold "oldSweep (before 2408705): NoZombie" "NoZombie" 'Variant = "oldSweep"' 'Holder = "sweep"' 'Lagging = FALSE' 'Reinsert = TRUE'
	for h in sweep insert; do
		run violation SlotHold "noCount, $h: NoDup" "NoDup" 'Variant = "noCount"' "Holder = \"$h\"" 'Lagging = TRUE' 'Reinsert = FALSE'
	done
	run violation SlotHold "noPutBack: NoStuck" "NoStuck" 'Variant = "noPutBack"' 'Holder = "sweep"' 'Lagging = TRUE' 'Reinsert = FALSE'
}

# TagStripe (claims A28): which stripe a hold counts on. Two keys; the
# holder reads word0 and word1 in steps of their own.
tagstripe() {
	local inv="NoDup ReadNotLow Kept NoStuck" h st same
	for h in insert sweep; do
		for st in free J; do
			[ $h = sweep ] && [ $st = free ] && continue
			for same in FALSE TRUE; do
				[ $st = free ] && [ $same = TRUE ] && continue
				run ok TagStripe "tag, $h, start $st, same tag $same" "$inv" 'Variant = "tag"' "Holder = \"$h\"" "Start = \"$st\"" "SameTag = $same" 'Reader = TRUE'
			done
		done
	done
	run violation TagStripe "fp (before A28), insert over word0 0: NoDup" NoDup 'Variant = "fp"' 'Holder = "insert"' 'Start = "free"' 'SameTag = FALSE' 'Reader = FALSE'
	run violation TagStripe "fp, insert over word0 0: ReadNotLow" ReadNotLow 'Variant = "fp"' 'Holder = "insert"' 'Start = "free"' 'SameTag = FALSE' 'Reader = TRUE'
	run violation TagStripe "fp, sweep, torn: NoDup" NoDup 'Variant = "fp"' 'Holder = "sweep"' 'Start = "J"' 'SameTag = FALSE' 'Reader = FALSE'
	run violation TagStripe "fp, insert over J, torn: NoDup" NoDup 'Variant = "fp"' 'Holder = "insert"' 'Start = "J"' 'SameTag = FALSE' 'Reader = FALSE'
	run ok TagStripe "reread, sweep, other tag" "$inv" 'Variant = "reread"' 'Holder = "sweep"' 'Start = "J"' 'SameTag = FALSE' 'Reader = TRUE'
	run violation TagStripe "reread, sweep, same tag: NoDup" NoDup 'Variant = "reread"' 'Holder = "sweep"' 'Start = "J"' 'SameTag = TRUE' 'Reader = FALSE'
	run violation TagStripe "reread, insert over J, same tag: ReadNotLow" ReadNotLow 'Variant = "reread"' 'Holder = "insert"' 'Start = "J"' 'SameTag = TRUE' 'Reader = TRUE'
}

# BumpABA (claims A29): a touch's count CAS across hand-overs: before the
# CAS to a key with the same tag (the count lands there), after it (the
# count went with the key's history), a hold that puts word1 back, and a
# second hand-over.
bumpaba() {
	local same hold second
	for hold in FALSE TRUE; do
		for second in FALSE TRUE; do
			run ok BumpABA "tag, other tag, hold $hold, second $second" "KKept KExact K2Kept" 'Variant = "tag"' 'SameTag = FALSE' "Hold = $hold" "Second = $second"
		done
		run ok BumpABA "tag, same tag, hold $hold" "KKept K2Kept" 'Variant = "tag"' 'SameTag = TRUE' "Hold = $hold" 'Second = FALSE'
	done
	run violation BumpABA "tag, same tag after the count: KExact" KExact 'Variant = "tag"' 'SameTag = TRUE' 'Hold = FALSE' 'Second = FALSE'
	run violation BumpABA "tag, same tag, then another: KKept" KKept 'Variant = "tag"' 'SameTag = TRUE' 'Hold = FALSE' 'Second = TRUE'
	run violation BumpABA "noWait, same tag, hold: KKept" KKept 'Variant = "noWait"' 'SameTag = TRUE' 'Hold = TRUE' 'Second = FALSE'
	for same in FALSE TRUE; do
		run ok BumpABA "post, same tag $same, hold, second" "KKept K2Kept" 'Variant = "post"' "SameTag = $same" 'Hold = TRUE' 'Second = TRUE'
	done
	run violation BumpABA "post (first fix B), other tag: KExact" KExact 'Variant = "post"' 'SameTag = FALSE' 'Hold = FALSE' 'Second = FALSE'
	run ok BumpABA "old, other tag, hold, second" "KKept KExact K2Kept" 'Variant = "old"' 'SameTag = FALSE' 'Hold = TRUE' 'Second = TRUE'
	run violation BumpABA "old (before A29), same tag: KKept" KKept 'Variant = "old"' 'SameTag = TRUE' 'Hold = FALSE' 'Second = FALSE'
	run violation BumpABA "tag, reachable: NeverAgain" NeverAgain 'Variant = "tag"' 'SameTag = TRUE' 'Hold = FALSE' 'Second = FALSE'
	# As committed: the count as one CAS of both words (first tried as E21),
	# or, without a 16-byte CAS, under a hold of word1 with word0 compared.
	for v in cas2 held; do
		for same in FALSE TRUE; do
			run ok BumpABA "$v, same tag $same, hold, second" "KKept KExact K2Kept" "Variant = \"$v\"" "SameTag = $same" 'Hold = TRUE' 'Second = TRUE'
		done
	done
}

# HotEntry: a hot entry's lock-free add (bucket 0's word: closed bit and
# generation) against a writer that advances the entry, demotes it,
# reclaims it for another key, or spills its key's history (claims A32).
hotentry() {
	local w a v
	for w in advance demote reclaim spill; do
		for a in 1 2; do
			run ok HotEntry "fixed, $w, $a adder(s)" "KExact K3Exact" 'Variant = "fixed"' "Writer = \"$w\"" "Adders = $(procs a "$a")"
		done
	done
	for v in NeverRetried NeverLocked; do
		run violation HotEntry "fixed, reachable: $v" "$v" 'Variant = "fixed"' 'Writer = "advance"' "Adders = $(procs a 1)"
	done
	run violation HotEntry "noGen, demote: KExact" KExact 'Variant = "noGen"' 'Writer = "demote"' "Adders = $(procs a 1)"
	run violation HotEntry "noGen, reclaim: K3Exact" K3Exact 'Variant = "noGen"' 'Writer = "reclaim"' "Adders = $(procs a 1)"
	run violation HotEntry "noClose, advance: KExact" KExact 'Variant = "noClose"' 'Writer = "advance"' "Adders = $(procs a 1)"
	run violation HotEntry "idFirst, reclaim: K3Exact" K3Exact 'Variant = "idFirst"' 'Writer = "reclaim"' "Adders = $(procs a 1)"
	run violation HotEntry "noSpillClose (before A32), spill: KExact" KExact 'Variant = "noSpillClose"' 'Writer = "spill"' "Adders = $(procs a 1)"
	run violation HotEntry "noClose, spill: KExact" KExact 'Variant = "noClose"' 'Writer = "spill"' "Adders = $(procs a 1)"
}

# StashSet (claims A44, D26): can a live pair of one identity form in a
# stash set? Merge's install without a recall (before D26) makes one.
stashset() {
	local o='Others = {"X", "Y"}' w
	for w in 2 3; do
		run ok StashSet "plain, W = $w: no live pair" NoLivePair "W = $w" 'H = 2' 'Tmax = 6' "$o" 'Variant = "plain"'
		run violation StashSet "plain, W = $w: a pair (the probe's)" NoPair "W = $w" 'H = 2' 'Tmax = 6' "$o" 'Variant = "plain"'
		run violation StashSet "merge, W = $w: a live pair (Merge installs without recall)" NoLivePair "W = $w" 'H = 2' 'Tmax = 6' "$o" 'Variant = "merge"'
		run ok StashSet "mergefix, W = $w: no live pair (Merge recalls, D26)" NoLivePair "W = $w" 'H = 2' 'Tmax = 6' "$o" 'Variant = "mergefix"'
	done
}

# StashScan (lab/tp S2, M2): a recall's pass over a stash set without its
# lock answers absent only for a set that held no live entry of the key at a
# moment inside the pass, whatever order a writer stores an entry's words in,
# while the key's own history arrives only under the key's claim stripe,
# which the recall holds. A put of it without the stripe (foreign) breaks
# that: into a free way the pass has read, then a spill of the old entry from
# one it has not; so does a writer moving entries between ways (move).
stashscan() {
	local o='Others = {"X"}' w
	for w in 2 3; do
		run ok StashScan "scan, W = $w: absent held" AbsentWasTrue "W = $w" 'H = 1' 'Tmax = 3' "$o" 'Variant = "scan"'
		run violation StashScan "foreign, W = $w: K put without its stripe" AbsentWasTrue "W = $w" 'H = 1' 'Tmax = 3' "$o" 'Variant = "foreign"'
		run violation StashScan "move, W = $w: a writer moving entries" AbsentWasTrue "W = $w" 'H = 1' 'Tmax = 3' "$o" 'Variant = "move"'
	done
}

# EarlyRelease (lab/tp S2, M5): a first touch that evicts a victim on
# another stripe releases its own stripe once its key is installed, before
# the victim's history reaches the stash; released before the install
# (ownfirst), a second first touch of the key installs it twice.
earlyrelease() {
	local inv="NoDup VKept ReadNotLow"
	run ok EarlyRelease "late (as before)" "$inv" 'Variant = "late"'
	run ok EarlyRelease "early (M5)" "$inv" 'Variant = "early"'
	run violation EarlyRelease "ownfirst: released before the install" "$inv" 'Variant = "ownfirst"'
}

models=("$@")
[ ${#models[@]} -gt 0 ] || models=(WaitRoom RegisterEpoch SlotUnit Relocate RoomWays SlotHold TagStripe BumpABA HotEntry StashSet StashScan EarlyRelease)
for m in "${models[@]}"; do
	case $m in
	WaitRoom) waitroom ;;
	RegisterEpoch) registerepoch ;;
	SlotUnit) slotunit ;;
	Relocate) relocate ;;
	RoomWays) roomways ;;
	SlotHold) slothold ;;
	TagStripe) tagstripe ;;
	BumpABA) bumpaba ;;
	HotEntry) hotentry ;;
	StashSet) stashset ;;
	StashScan) stashscan ;;
	EarlyRelease) earlyrelease ;;
	*) echo "unknown model $m"; bad=1 ;;
	esac
done
exit $bad
