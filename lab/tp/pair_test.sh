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
# TP_WARM=1: each timed run right after an untimed one of the same arm. The stubs log their name and answer their
# run's number in the log as mops, so a line's figures say which runs were timed.
for s in wa wb; do
	printf '#!/bin/sh\necho %s >>"%s/log"\necho "{\\"seconds\\":1,\\"mops\\":$(wc -l <"%s/log" | tr -d " ")}"\n' $s "$d" "$d" >"$d/$s"
	chmod +x "$d/$s"
done
if ! TP_WARM=1 "$LAB/pair.sh" "$d/wa" "$d/wb" heavy1x 2 >/dev/null 2>&1; then
	echo "FAIL: TP_WARM=1 exited non-zero"
	exit 1
fi
got=$(tr '\n' ' ' <"$d/log")
if [ "$got" != "wa wa wb wb wb wb wa wa " ]; then
	echo "FAIL: TP_WARM=1 ran: $got"
	exit 1
fi
want='wa wb heavy1x t12 pair1 a=2 b=4 warm-a=1 warm-b=3 ratio=0.5000
wa wb heavy1x t12 pair2 a=8 b=6 warm-a=7 warm-b=5 ratio=1.3333'
if [ "$(cat "$d/readings/wa-wb-warm.txt")" != "$want" ] || [ -e "$d/readings/wa-wb.txt" ]; then
	echo "FAIL: TP_WARM=1 wrote:"
	head "$d"/readings/wa-wb*.txt
	exit 1
fi
# an untimed run that fails stops the set, as a timed one does
if TP_WARM=1 "$LAB/pair.sh" "$d/good" "$d/empty" heavy1x 1 >/dev/null 2>&1 || [ -e "$d/readings/good-empty-warm.txt" ]; then
	echo "FAIL: TP_WARM=1 with a runner that answers nothing passed or wrote a line"
	exit 1
fi
echo ok
