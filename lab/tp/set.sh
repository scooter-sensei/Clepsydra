#!/bin/bash
# lab/tp/set.sh <a-bin> <b-bin|map> <n> [flood...]: one reading set: lab/tp/quiet.sh and lab/tp/pinned.sh check
# once, then pair.sh's n pairs on each flood (all six by default) back to back, then median.awk over the set's
# lines. pair.sh's own checks are skipped inside the set: its runs would hold the load average up between floods.
# TP_WARM=1 is pair.sh's: an uncounted run of the same arm before each timed one.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
[ $# -ge 3 ] || { sed -n '2,5p' "$0"; exit 2; }
a=$1 b=$2 n=$3
shift 3
floods=${*:-heavy1x heavy2x heavy4x heavy8x heavy16x light16x}
"$LAB/quiet.sh" || { echo "set: not quiet: stopped"; exit 1; }
"$LAB/pinned.sh" check || { echo "set: pinned changed: stopped"; exit 1; }
uptime
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
for fl in $floods; do
	TP_PAIR_NOCHECK=1 "$LAB/pair.sh" "$a" "$b" "$fl" "$n" >>"$tmp" || { echo "set: $fl stopped"; exit 1; }
done
uptime
awk -f "$LAB/median.awk" "$tmp"
