#!/bin/bash
# lab/tp/pair_test.sh: pair.sh's self-check, with stub binaries in place of the runners (TP_PAIR_NOCHECK skips
# the quiet and pinned checks, TP_TRACES and TP_READINGS point at a scratch directory). Prints ok or FAIL.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
printf '#!/bin/sh\necho "{}"\n' >"$d/empty"
printf '#!/bin/sh\necho "{\\"seconds\\":1,\\"mops\\":2}"\n' >"$d/good"
# rsgood answers only as a Rust runner is called (--arm clepsydra first), else as the empty stub
printf '#!/bin/sh\n[ "$1 $2" = "--arm clepsydra" ] && echo "{\\"seconds\\":1,\\"mops\\":2}" || echo "{}"\n' >"$d/rsgood"
chmod +x "$d/empty" "$d/good" "$d/rsgood"
: >"$d/heavy1x.trace"
export TP_PAIR_NOCHECK=1 TP_READINGS=$d/readings TP_TRACES=$d
out=$("$LAB/pair.sh" "$d/empty" "$d/good" heavy1x 2 2>&1)
st=$?
if [ $st -eq 0 ] || ! echo "$out" | grep -q 'no seconds'; then
	echo "FAIL: the empty stub: status $st: $out"
	exit 1
fi
if ! "$LAB/pair.sh" "$d/good" "$d/good" heavy1x 2 >/dev/null 2>&1; then
	echo "FAIL: the good stub exited non-zero"
	exit 1
fi
n=$(grep -c ' ratio=1.0000$' "$d/readings/good-good.txt")
if [ "$n" != 2 ]; then
	echo "FAIL: the good stub: $n lines with ratio=1.0000"
	cat "$d/readings/good-good.txt"
	exit 1
fi
if ! "$LAB/pair.sh" "rs:$d/rsgood" "$d/good" heavy1x 2 >/dev/null 2>&1; then
	echo "FAIL: a Rust runner (rs:) paired with the good stub exited non-zero"
	exit 1
fi
n=$(grep -c '^rsgood good heavy1x t12 pair[12] a=2 b=2 ratio=1.0000$' "$d/readings/rsgood-good.txt")
if [ "$n" != 2 ]; then
	echo "FAIL: the Rust runner: $n well-formed lines"
	cat "$d/readings/rsgood-good.txt"
	exit 1
fi
if "$LAB/pair.sh" "$d/rsgood" "$d/good" heavy1x 1 >/dev/null 2>&1; then
	echo "FAIL: a Rust runner without rs: was run as a Go one and passed"
	exit 1
fi
echo ok
