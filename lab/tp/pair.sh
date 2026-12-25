#!/bin/bash
# lab/tp/pair.sh <a-bin> <b-bin> <flood> <n>: n alternating pairs of two cmd/h2h binaries on one flood's trace, a
# first on odd pairs and b first on even ones; <b-bin> "map" is the pinned Rust map runner (bar.sh), and either
# may be rs:<path>, a bench/h2h runner of the Rust port (its arm clepsydra), named by the path's basename. One line a
# pair is appended to lab/tp/readings/<a>-<b>.txt:
#   <a> <b> <flood> <pass> pair<i> a=<mops> b=<mops> ratio=<a/b>
# The pass is TP_PASS (t12 default, with 12 threads; t1 with 1). Before the set: lab/tp/quiet.sh and
# lab/tp/pinned.sh check (TP_PAIR_NOCHECK=1 skips both, for pair_test.sh). A run whose output has no "seconds"
# aborts the set: nothing of it is appended.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
[ $# -eq 4 ] || { sed -n '2,8p' "$0"; exit 2; }
a=$1 b=$2 fl=$3 n=$4
pass=${TP_PASS:-t12}
case $pass in t12) threads=12 ;; t1) threads=1 ;; *) echo "pair: unknown pass $pass"; exit 2 ;; esac
T=${TP_TRACES:-$HOME/h2h-work}
R=${TP_READINGS:-$LAB/readings}
MAP=$HOME/h2h-target/release/h2h
an=$(basename "${a#rs:}")
bn=$(basename "${b#rs:}")
mkdir -p "$R"
if [ "${TP_PAIR_NOCHECK:-0}" != 1 ]; then
	"$LAB/quiet.sh" || { echo "pair: not quiet: stopped"; exit 1; }
	"$LAB/pinned.sh" check >/dev/null || { echo "pair: pinned changed: stopped"; exit 1; }
fi
# one <bin> <round>: the run's mops, or "no seconds" and exit 1.
one() {
	local line
	if [ "$1" = map ]; then
		line=$("$MAP" --arm dashmap --trace "$T/$fl.trace" --pass "$pass" --threads "$threads" --round "$2" 2>&1)
	elif [ "${1#rs:}" != "$1" ]; then
		line=$("${1#rs:}" --arm clepsydra --trace "$T/$fl.trace" --pass "$pass" --threads "$threads" --round "$2" 2>&1)
	else
		line=$("$1" run -trace "$T/$fl.trace" -pass "$pass" -threads "$threads" -round "$2" 2>&1)
	fi
	case "$line" in
	*'"seconds":'*) echo "$line" | sed -E 's/.*"mops":([0-9.eE+-]+).*/\1/' ;;
	*) echo "no seconds: $(basename "${1#rs:}") $fl $pass round $2: $line" >&2; return 1 ;;
	esac
}
out=$(mktemp)
trap 'rm -f "$out"' EXIT
for i in $(seq 1 "$n"); do
	if [ $((i % 2)) = 1 ]; then
		ma=$(one "$a" "$i") || exit 1
		mb=$(one "$b" "$i") || exit 1
	else
		mb=$(one "$b" "$i") || exit 1
		ma=$(one "$a" "$i") || exit 1
	fi
	awk -v an="$an" -v bn="$bn" -v fl="$fl" -v p="$pass" -v i="$i" -v ma="$ma" -v mb="$mb" \
		'BEGIN { printf "%s %s %s %s pair%d a=%s b=%s ratio=%.4f\n", an, bn, fl, p, i, ma, mb, ma / mb }' >>"$out"
done
cat "$out" >>"$R/$an-$bn.txt"
cat "$out"
