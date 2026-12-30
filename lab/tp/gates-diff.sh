#!/bin/bash
# lab/tp/gates-diff.sh <name> <build>: each stored output of lab/tp/expected-<build>/ (from before main's fixes were
# ported; gates.sh with GATES_EXPECT=1 compares with the later ones, lab/tp/expected-ported/<build>/) against the same check's output
# in ~/lab-tp-gates/<name>/<build>/: "same <check>", or "DIFF <check>" and the diff's first 20 lines, or
# "MISSING <check>". Exits 1 if any differs or is missing.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
E=$LAB/expected-$2 G=$HOME/lab-tp-gates/$1/$2 bad=0
[ -d "$E" ] || { echo "no stored outputs: $E"; exit 2; }
for f in "$E"/*.txt; do
	c=$(basename "$f" .txt)
	if [ ! -f "$G/$c.txt" ]; then
		echo "MISSING $c"; bad=1
	elif [ ! -s "$f" ] && [[ $c != build && $c != gofmt && $c != vet* ]]; then
		echo "EMPTY $c (the stored output holds nothing)"; bad=1
	elif diff -q "$f" "$G/$c.txt" >/dev/null; then
		echo "same $c"
	else
		echo "DIFF $c"; diff "$f" "$G/$c.txt" | head -20; bad=1
	fi
done
exit $bad
