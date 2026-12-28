#!/bin/bash
# lab/tp/verdict_test.sh: verdict.sh's self-check on the A/A reading (readings/aa.txt, 48 pairs a flood) and on
# altered copies of it: the A/A as read (G short, floors held: dropped); the A/A held to 12 pairs a flood
# (incomplete, exit 1); every ratio x1.03 (kept); that, with heavy16x x0.95 (a floor breached: dropped); that,
# with heavy2x removed (incomplete, exit 1). Prints ok or FAIL.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
A=$LAB/readings/aa.txt
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
scale() { awk -v s="$1" -v only="$2" '{ r = $NF; sub(/ratio=/, "", r); if (only == "" || $3 == only) r *= s; $NF = "ratio=" sprintf("%.4f", r); print }'; }
cp "$A" "$d/aa.txt"
scale 1.03 "" <"$A" >"$d/up.txt"
scale 0.95 heavy16x <"$d/up.txt" >"$d/harm.txt"
grep -v ' heavy2x ' "$d/up.txt" >"$d/short.txt"
fail=0
# check <case> <pairs> <status> <line the output must hold>...
check() {
	c=$1 n=$2 want=$3
	shift 3
	out=$("$LAB/verdict.sh" "$d/$c.txt" "$n" 2>&1)
	st=$?
	[ $st -eq "$want" ] || { echo "FAIL: $c, $n pairs: exit $st, want $want"; fail=1; }
	for l in "$@"; do
		printf '%s\n' "$out" | grep -qxF "$l" || { echo "FAIL: $c, $n pairs: no line '$l' in: $out"; fail=1; }
	done
}
check aa 48 0 'G=0.9950 (keep needs >= 1.0095), floors held' 'VERDICT: dropped'
check aa 12 1 '  heavy1x: 48 pairs, want 12' 'VERDICT: incomplete reading (no verdict)'
check up 48 0 'VERDICT: kept (if its gates pass)'
check harm 48 0 '  heavy16x: median 0.9719 below its floor 0.9856' 'G=1.0161 (keep needs >= 1.0095), floors breached' 'VERDICT: dropped'
check short 48 1 '  missing flood heavy2x' 'VERDICT: incomplete reading (no verdict)'
[ $fail -eq 0 ] && echo ok
exit $fail
