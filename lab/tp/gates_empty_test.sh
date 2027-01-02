#!/bin/bash
# lab/tp/gates_empty_test.sh: an empty output, or a failing test behind the expected one, must not pass a comparison gate.
# A gate whose check printed nothing on both sides (the regrow digest on a tree without TestRegrowDigest) read as "same".
# Tries rust-gates.sh's cmp_out and regression lines, gates.sh's check against a stored output, and gates-diff.sh, each with
# empty files; and that rust-gates.sh's sanity and stress steps fail for a check of test.sh's that failed, was skipped or raced.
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
	build=regrow
	want "regression_line passes equal outputs" '^same' "$(regression_line exact "$T/full" "$T/full2" "")"
	want "regression_line fails a failing test behind the expected output" '^FAIL' "$(regression_line exact "$T/full" "$T/full2" "FAIL  exact (exit 1)")"
	want "regression_line passes the velocity tests in a lab build" '^same' "$(regression_line velocity-bound "$T/full" "$T/full2" "FAIL  velocity-bound (exit 1)")"
	build=default
	want "regression_line fails a velocity test in the default build" '^FAIL' "$(regression_line velocity-bound "$T/full" "$T/full2" "FAIL  velocity-bound (exit 1)")"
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

# gates.sh's verdict on a test whose failure the pipeline hides, by build
eval "$(sed -n '/^judged() {/p; /^verdict() {/,/^}/p' "$LAB/gates.sh")"
hides() { false | cat; }
judged exact hides; judged velocity-bound hides
build=default
want "verdict fails a failing test behind the expected output" '^FAIL' "$(verdict exact)"
want "verdict fails a velocity test in the default build" '^FAIL' "$(verdict velocity-bound)"
build=regrow
want "verdict fails an unlisted test in a lab build" '^FAIL' "$(verdict exact)"
want "verdict notes the velocity tests in a lab build" '^NOTE' "$(verdict velocity-bound)"
judged exact true
want "verdict says nothing of a passing test" '^$' "$(verdict exact)"
want "verdict fails a check that left no status" '^FAIL' "$(verdict none)"

# rust-gates.sh's modes step: the runs' failures against the list, and the 16-byte swap used
eval "$(sed -n '/^MODES=/p; /^RACES=/p; /^passed() {/,/^}/p; /^failing() {/,/^}/p; /^races() {/,/^}/p; /^swapped() {/,/^}/p' "$LAB/rust-gates.sh")"
if declare -F failing >/dev/null && declare -F swapped >/dev/null && declare -F passed >/dev/null && declare -F races >/dev/null; then
	(
		LAB=$T/list OUT=$T/modes build=drip
		mkdir -p "$LAB" "$OUT"
		echo 'drip unit-plain: --- FAIL: TestListed  # why' >"$LAB/rust-expected-failures.list"
		for m in unit constant-time background no-cas2 conformance; do echo 'test result: ok. 1 passed' >"$OUT/$m.txt"; done
		printf 'failures:\n    tests::a::TestListed\n\ntest result: FAILED.\n' >"$OUT/unit.txt"
		echo "listed: $(failing failures "$OUT" $MODES)"
		printf 'failures:\n    tests::a::TestOther\n\ntest result: FAILED.\n' >"$OUT/background.txt"
		echo "unlisted: $(failing failures "$OUT" $MODES)"
		echo 'test result: ok. 1 passed' >"$OUT/background.txt"
		echo 'test result: ok. 1 passed' >"$OUT/unit.txt"
		echo "gone: $(failing failures "$OUT" $MODES)"
		printf 'failures:\n    tests::a::TestListed\n\ntest result: FAILED.\n' >"$OUT/unit.txt"
		echo 'signal: 11' >"$OUT/no-cas2.txt"
		echo "crashed: $(failing failures "$OUT" $MODES)"
		cp "$OUT/unit.txt" "$OUT/race-full.txt"
		for m in race-constant-time race-background race-no-cas2; do echo 'test result: ok. 1 passed' >"$OUT/$m.txt"; done
		echo "raced: $(failing race-failures "$OUT" $RACES)"
		cp "$OUT/unit.txt" "$OUT/race-background.txt"
		echo "race-unlisted: $(failing race-failures "$OUT" $RACES)"
	) >"$T/failing.txt" 2>&1
	want "failing passes the listed failures" '^listed: PASS' "$(cat "$T/failing.txt")"
	want "failing fails an unlisted failure" '^unlisted: FAIL' "$(cat "$T/failing.txt")"
	want "failing fails a listed test that passes" '^gone: FAIL' "$(cat "$T/failing.txt")"
	want "failing fails a run that never ended" '^crashed: FAIL' "$(cat "$T/failing.txt")"
	want "failing passes the race runs' listed failures" '^raced: PASS' "$(cat "$T/failing.txt")"
	want "failing fails a race run's unlisted failure" '^race-unlisted: FAIL' "$(cat "$T/failing.txt")"
	printf 'PASS  build (1s)\nFAIL  clippy (exit 101, 2s; see clippy.txt)\nSKIP  race-full (no ThreadSanitizer build)\n' >"$T/tier"
	want "passed says nothing of a check that passed" '^$' "$(passed "$T/tier" build)"
	want "passed fails a check that failed" '^FAIL  clippy' "$(passed "$T/tier" clippy)"
	want "passed fails a check that was skipped" '^FAIL  race-full' "$(passed "$T/tier" race-full)"
	want "passed fails a check that never ran" '^FAIL  smoke' "$(passed "$T/tier" smoke)"
	echo 'WARNING: ThreadSanitizer: data race (pid=1)' >"$T/raced.txt"
	want "races passes a run with no report" '^PASS' "$(races "$T/full")"
	want "races fails a report" '^FAIL' "$(races "$T/raced.txt")"
	want "races fails a run with no output" '^FAIL' "$(races "$T/none")"
	echo 'test tests::cas2_test::TestCAS2 ... ok' >"$T/ran"
	echo 'test tests::cas2_test::TestCAS2 ... --- SKIP: TestCAS2 (no 16-byte CAS, or TF_NOCAS2)' >"$T/skipped"
	echo 'test tests::cas2_test::TestCAS2Atomic ... ok' >"$T/other"
	want "swapped passes a run of TestCAS2" '^PASS' "$(swapped "$T/ran")"
	want "swapped fails a skipped TestCAS2" '^FAIL' "$(swapped "$T/skipped")"
	want "swapped fails a run without TestCAS2" '^FAIL' "$(swapped "$T/other")"
else
	echo "WRONG rust-gates.sh has no failing, swapped, passed or races"; bad=1
fi

# rust-gates.sh's exit status
eval "$(sed -n '/^run_bad() {/p' "$LAB/rust-gates.sh")"
SUM=$T/sum before=1
printf 'DIFF exact\nsame exact\n    FAIL  unit (listed)\n' >"$SUM"
want "run_bad passes over an earlier run's lines and the tiers' own" '^good$' "$(run_bad && echo bad || echo good)"
before=0
want "run_bad sees this run's difference" '^bad$' "$(run_bad && echo bad || echo good)"

# neither gate script keeps an inherited TF_ variable: one changes what a check runs (TF_FUZZ_CASE: one case of the fuzzer)
for s in gates.sh rust-gates.sh; do
	left=$(
		export TF_FUZZ_CASE=1 TF_CFUZZ_CASE=1 TF_SHORT=1 TF_STRESS_RACE=1 TF_NEW_ONE=1
		eval "$(awk '/^unset / { on = 1 } on { print } on && !/\\$/ { exit }' "$LAB/$s")"
		compgen -v TF_ | tr '\n' ' '
	)
	want "$s drops every inherited TF_ variable" '^$' "$left"
done

# rust-gates.sh judges this run's outputs only: a rust/test.sh that dies before its suite runs must not be judged by
# an earlier run's files
mkdir -p "$T/tree/rust" "$T/home2"
cat >"$T/tree/rust/test.sh" <<'EOF'
#!/bin/bash
mkdir -p "$OUT" # the verdicts of the checks before the runs, as if it died after them
printf 'PASS  %s (1s)\n' build clippy rustfmt rustdoc doctest smoke >"$OUT/summary.txt"
exit 1
EOF
chmod +x "$T/tree/rust/test.sh"
d=$T/home2/lab-tp-gates/n/default/sanity
mkdir -p "$d"
for m in unit constant-time background no-cas2 conformance; do echo 'test result: ok. 1 passed' >"$d/$m.txt"; done
HOME=$T/home2 bash "$LAB/rust-gates.sh" "$T/tree" n default sanity >"$T/stale.txt" 2>&1
r=$?
want "rust-gates.sh does not judge an earlier run's outputs" '^1$' "$r"

# nor does its perf step pass when rust/test.sh dies with no verdict at all
printf '#!/bin/bash\nexit 1\n' >"$T/tree/rust/test.sh"
HOME=$T/home2 bash "$LAB/rust-gates.sh" "$T/tree" p default perf >"$T/perf.txt" 2>&1
r=$?
want "rust-gates.sh fails a perf step that gave no verdict" '^1$' "$r"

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
