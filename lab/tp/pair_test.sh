#!/bin/bash
# lab/tp/pair_test.sh: pair.sh's self-check, with stub binaries in place of the runners (TP_PAIR_NOCHECK skips
# the quiet and pinned checks, TP_TRACES and TP_READINGS point at a scratch directory). Prints ok or FAIL.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
printf '#!/bin/sh\necho "{}"\n' >"$d/empty"
printf '#!/bin/sh\necho "{\\"seconds\\":1,\\"mops\\":2}"\n' >"$d/good"
chmod +x "$d/empty" "$d/good"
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
echo ok
