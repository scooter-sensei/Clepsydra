#!/bin/bash
# lab/tp/gates_empty_test.sh: an empty output must not pass a comparison gate. A gate whose check printed nothing on
# both sides (the regrow digest on a tree without TestRegrowDigest) read as "same". Tries rust-gates.sh's cmp_out and
# regression lines, gates.sh's check against a stored output, and gates-diff.sh, each with empty files.
set -u
LAB=$(cd "$(dirname "$0")" && pwd)
T=$(mktemp -d); bad=0
trap 'rm -rf "$T"' EXIT
want() { # want <what> <pattern> <output>
	if grep -q "$2" <<<"$3"; then echo "ok    $1"; else echo "WRONG $1: $3"; bad=1; fi
}
: >"$T/empty"; : >"$T/empty2"; echo line >"$T/full"; echo line >"$T/full2"

# rust-gates.sh's cmp_out
eval "$(sed -n '/^cmp_out() {/,/^}/p' "$LAB/rust-gates.sh")"
say() { echo "$*"; }
OUT=$T
want "cmp_out fails two empty outputs" '^FAIL' "$(cmp_out regrowdigest "$T/empty" "$T/empty2")"
want "cmp_out fails an empty stored output" '^FAIL' "$(cmp_out tallies "$T/empty" "$T/full")"
want "cmp_out passes equal outputs" '^PASS' "$(cmp_out tallies "$T/full" "$T/full2")"
want "cmp_out passes no expected and no actual failures" '^PASS' "$(cmp_out failures "$T/empty" "$T/empty2")"

# rust-gates.sh's verdict on one regression output
eval "$(sed -n '/^regression_line() {/,/^}/p' "$LAB/rust-gates.sh")"
if declare -F regression_line >/dev/null; then
	want "regression_line fails two empty outputs" '^EMPTY' "$(regression_line exact "$T/empty" "$T/empty2" "")"
	want "regression_line passes equal outputs" '^same' "$(regression_line exact "$T/full" "$T/full2" "")"
else
	echo "WRONG rust-gates.sh has no regression_line"; bad=1
fi

# gates.sh's check against a stored output (checks.sh's check, wrapped)
say() { echo "$*"; }
check() { shift 2; "$@" >/dev/null 2>&1 && say "PASS  x" || say "FAIL  x"; }
failed=0
eval "$(sed -n '/^# an empty stored output compares/,/^}/p' "$LAB/gates.sh")"
want "gates.sh fails a check against an empty stored output" '^FAIL' "$(check maxtick "$T/empty" true)"
want "gates.sh fails a check against a missing stored output" '^FAIL' "$(check maxtick "$T/none" true)"
want "gates.sh runs a check with no stored output" '^PASS' "$(check build - true)"

# gates-diff.sh
mkdir -p "$T/lab/expected-default" "$T/home/lab-tp-gates/n/default"
cp "$LAB/gates-diff.sh" "$T/lab/"
: >"$T/lab/expected-default/tpsnap.txt"; : >"$T/home/lab-tp-gates/n/default/tpsnap.txt"
: >"$T/lab/expected-default/vet.txt"; : >"$T/home/lab-tp-gates/n/default/vet.txt"
o=$(HOME=$T/home bash "$T/lab/gates-diff.sh" n default); r=$?
want "gates-diff.sh fails an empty data output" '^EMPTY tpsnap' "$o"
want "gates-diff.sh keeps vet's empty output" '^same vet' "$o"
want "gates-diff.sh exits 1 for it" '^1$' "$r"
exit $bad
