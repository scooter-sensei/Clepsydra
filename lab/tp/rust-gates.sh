#!/bin/bash
# lab/tp/rust-gates.sh <tree> <name> <build> <step>...: R1's gates for the Rust port of a checkout (<tree>/rust) in one
# build: default (no features), drip (tfdrip) or regrow (tfdrip,tfregrow). Outputs go to ~/lab-tp-gates/<name>/<build>/,
# PASS/FAIL lines to its summary.txt and to stdout, as gates.sh's. Steps:
#   regression    the ten deterministic outputs of rust/test.sh regression, against the ported Go stack's
#                 (lab/tp/expected-ported/<build>/, from 26f6d86, real Bytes()); its conformance and TestRegress* runs are sanity's
#   tallies       the one-thread Upper fuzzer's cases 1-60, one at a time (TF_FUZZ_CASE), each case's line against
#                 lab/tp/expected-ported/<build>/tallies.txt (Go's, file:line prefix stripped; here TF_LOG's indent)
#   regrowdigest  TestRegrowDigest's lines (TF_EXP=1) against lab/tp/expected-ported/<build>/regrowdigest.txt
#   sanity        rust/test.sh sanity: its build, clippy, rustfmt, rustdoc, doctest and smoke must pass, and each mode's
#                 failing tests equal lab/tp/rust-expected-failures.list
#   modes         sanity's five runs of the suite alone, without rust/test.sh, which needs bash 4 (macOS has 3.2): the same
#                 list of failures, and the plain run must have used the 16-byte swap (TestCAS2 not skipped)
#   stress        rust/test.sh stress: its checks must pass, but for the four race runs, whose failing tests must equal the
#                 list's for their mode, with no ThreadSanitizer report; a run it skipped fails
#   perf          rust/test.sh perf $GATES_BASE (default 8b3ba44, the port's base), default build only
# Exits 1 if a check of this run failed, differed or had nothing to compare. CARGO_TARGET_DIR defaults to
# ~/lab-tp-rs-target. GATES_PATH=<dir> puts another cargo first (CI's).
set -u
export PATH=${GATES_PATH:+$GATES_PATH:}$HOME/.cargo/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin
export CARGO_TARGET_DIR=${CARGO_TARGET_DIR:-$HOME/lab-tp-rs-target}
unset ${!TF_*} # an inherited one changes what a check runs
LAB=$(cd "$(dirname "$0")" && pwd)
[ $# -ge 4 ] || { sed -n '2,16p' "$0"; exit 2; }
tree=$1 name=$2 build=$3
shift 3
case $build in
default) feats= ;;
drip) feats=tfdrip ;;
regrow) feats=tfdrip,tfregrow ;;
*) echo "rust-gates: unknown build $build"; exit 2 ;;
esac
R=$tree/rust
OUT=$HOME/lab-tp-gates/$name/$build
mkdir -p "$OUT"
SUM=$OUT/summary.txt
touch "$SUM"
before=$(wc -l <"$SUM") # the summary is appended to: the exit status is this run's lines'
say() { printf '%s\n' "$*" | tee -a "$SUM"; }
run_bad() { tail -n +"$((before + 1))" "$SUM" | grep -qE '^(FAIL|DIFF|EMPTY|MISSING|rust-gates: unknown) ?'; }
feat=()
[ -z "$feats" ] || feat=(--features "$feats")
BIN=
suite() { # the suite's test binary in this build
	[ -n "$BIN" ] && return 0
	BIN=$(cd "$R" && ./cg.sh test --lib --no-run ${feat[@]+"${feat[@]}"} --message-format=json-render-diagnostics 2>>"$OUT/build.stderr" |
		grep -o '"executable":"[^"]*"' | tail -1 | cut -d'"' -f4)
	[ -x "$BIN" ]
}
path() { "$BIN" --list --format=terse 2>/dev/null | sed -n 's/: test$//p' | awk -F'::' -v n="$1" '$NF == n'; }
cmp_out() { # cmp_out <check> <want-file> <got-file>
	if [ ! -f "$2" ]; then
		say "FAIL  $1 (no stored output $2)"
	elif [ "${1%failures}" = "$1" ] && { [ ! -s "$2" ] || [ ! -s "$3" ]; }; then
		say "FAIL  $1 (empty: nothing to compare in $2 or $3)" # only a list of failures may hold none
	elif diff -u "$2" "$3" >"$OUT/$1.diff"; then
		say "PASS  $1"
		rm -f "$OUT/$1.diff"
	else
		say "FAIL  $1 (differs from $2; see $1.diff)"
	fi
}
regression_line() { # regression_line <check> <stored> <got> <test.sh's line>
	if [ ! -f "$3" ]; then say "MISSING $1"
	elif [ ! -s "$2" ] || [ ! -s "$3" ]; then say "EMPTY $1 (nothing to compare)"
	elif cmp -s "$2" "$3"; then
		case $build:$1:${4%% *} in
		drip:velocity-bound:FAIL | drip:velocity-information:FAIL | regrow:velocity-bound:FAIL | regrow:velocity-information:FAIL) ;;
		*:FAIL) say "FAIL  $1: its test failed behind the expected output"; return ;;
		esac
		say "same $1${4:+ (test.sh: ${4%% *})}"
	else say "DIFF $1${4:+ (test.sh: ${4%% *})}"; fi
}
passed() { # passed <summary> <check>...: checks of test.sh's that no listed failure touches: each must have passed
	local s=$1 c
	shift
	for c in "$@"; do
		grep -q "^PASS  $c " "$s" 2>/dev/null || say "FAIL  $c (not passed in $s)"
	done
}
MODES='unit:unit-plain constant-time:unit-ct background:unit-bg no-cas2:unit-nocas2 conformance:conformance-list'
RACES='race-full:unit-plain race-constant-time:unit-ct race-background:unit-bg race-no-cas2:unit-nocas2'
failing() { # failing <check> <dir> <output>:<mode>...: the failing tests of those runs, whose output is in <dir>, against the list
	local c=$1 d=$2 m f
	shift 2
	: >"$OUT/$c.txt"
	for m in "$@"; do
		f=$d/${m%%:*}.txt
		# a run that ended before libtest's closing line named no failures: it counts as one
		grep -q "^test result:" "$f" 2>/dev/null || echo "$build ${m##*:}: no \"test result:\" line" >>"$OUT/$c.txt"
		[ -f "$f" ] || continue
		# libtest's closing list (under --nocapture a test's FAILED isn't on its "test" line): the names
		# after the last "failures:" line, up to the blank line
		awk '/^failures:$/ { n = 0; delete a; on = 1; next } on && /^    [^ ]+$/ { a[++n] = $1; next } on { on = 0 }
			END { for (i = 1; i <= n; i++) { k = split(a[i], p, "::"); print p[k] } }' "$f" | sort -u |
			sed "s/^/$build ${m##*:}: --- FAIL: /" >>"$OUT/$c.txt"
	done
	for m in "$@"; do
		sed -E 's/ *#.*$//' "$LAB/rust-expected-failures.list" 2>/dev/null | grep "^$build ${m##*:}: "
	done | sort >"$OUT/$c.want"
	sort -o "$OUT/$c.txt" "$OUT/$c.txt"
	cmp_out "$c" "$OUT/$c.want" "$OUT/$c.txt"
}
races() { # races <file>...: no ThreadSanitizer report in the race runs' outputs
	local f
	for f in "$@"; do
		if [ ! -s "$f" ]; then say "FAIL  races (no $f)"
		elif grep -q 'WARNING: ThreadSanitizer' "$f"; then say "FAIL  races (a report in $f)"
		else say "PASS  races $(basename "$f" .txt)"; fi
	done
}
swapped() { # swapped <file>: TestCAS2 ran in that run, so its counts used the 16-byte swap
	if ! grep -q 'TestCAS2 ' "$1" 2>/dev/null; then say "FAIL  cas2 (no TestCAS2 in $1)"
	elif grep -q -e '--- SKIP: TestCAS2 ' "$1"; then say "FAIL  cas2 (TestCAS2 skipped: no 16-byte swap here)"
	else say "PASS  cas2"; fi
}
for step in "$@"; do
	say "== $name $build $step ($(date +%T))"
	case $step in
	regression)
		rm -rf "$OUT/regression" # a run that dies must not leave an earlier run's files to judge
		(cd "$R" && CARGO=./cg.sh FEATURES=$feats EXPECTED=$LAB/expected-ported/$build OUT=$OUT/regression \
			./test.sh regression >/dev/null 2>&1)
		# Judged as Go's gates judge them: the output against the stored one, byte for byte (go/verify/lib/checks.sh's
		# pipelines end in sed, so a failing test with the expected output passes there; test.sh's expect also wants
		# exit 0, as the drip build's velocity tests, which fail as Go's do, never give). test.sh's own verdict beside.
		for c in exact placement register-experiment velocity-bound velocity-information attacks rates sketch-experiments flood-sizing answer-digest; do
			l=$(grep -E "^(PASS|FAIL)  $c " "$OUT/regression/summary.txt" | head -1)
			regression_line "$c" "$LAB/expected-ported/$build/$c.txt" "$OUT/regression/$c.txt" "$l"
		done
		;;
	tallies)
		suite || { say "FAIL  tallies (no build)"; continue; }
		p=$(path TestFuzzUpper)
		: >"$OUT/tallies.txt"
		for c in $(seq 1 60); do
			log=$(mktemp)
			TF_FUZZ_CASE=$c TF_LOG=$log "$BIN" --test-threads=1 --exact "$p" >/dev/null 2>"$log.err"
			grep -hE 'case [0-9]+:|FAIL|panic' "$log" "$log.err" | sed -E 's/^    //' >>"$OUT/tallies.txt"
			rm -f "$log" "$log.err"
		done
		cmp_out tallies "$LAB/expected-ported/$build/tallies.txt" "$OUT/tallies.txt"
		;;
	regrowdigest)
		suite || { say "FAIL  regrowdigest (no build)"; continue; }
		log=$(mktemp)
		TF_EXP=1 TF_LOG=$log "$BIN" --test-threads=1 --exact "$(path TestRegrowDigest)" >/dev/null 2>&1
		grep -h '^    regrowdigest ' "$log" | sed -E 's/^    //' >"$OUT/regrowdigest.txt"
		rm -f "$log"
		cmp_out regrowdigest "$LAB/expected-ported/$build/regrowdigest.txt" "$OUT/regrowdigest.txt"
		;;
	sanity)
		rm -rf "$OUT/sanity" # a run that dies must not leave an earlier run's files to judge
		(cd "$R" && CARGO=./cg.sh FEATURES=$feats OUT=$OUT/sanity ./test.sh sanity >/dev/null 2>&1)
		grep -E '^(PASS|FAIL|SKIP) ' "$OUT/sanity/summary.txt" | sed 's/^/    /' | tee -a "$SUM"
		passed "$OUT/sanity/summary.txt" build clippy rustfmt rustdoc doctest smoke
		failing failures "$OUT/sanity" $MODES
		;;
	modes)
		suite || { say "FAIL  modes (no build)"; continue; }
		d=$OUT/modes
		rm -rf "$d"
		mkdir -p "$d"
		(cd "$R" && TF_SHORT=1 "$BIN" --test-threads=1 --nocapture) >"$d/unit.txt" 2>&1
		(cd "$R" && TF_SHORT=1 TF_CT=1 "$BIN" --test-threads=1 --nocapture) >"$d/constant-time.txt" 2>&1
		(cd "$R" && TF_SHORT=1 TF_BG=1 "$BIN" --test-threads=1 --nocapture) >"$d/background.txt" 2>&1
		(cd "$R" && TF_SHORT=1 TF_NOCAS2=1 "$BIN" --test-threads=1 --nocapture) >"$d/no-cas2.txt" 2>&1
		(cd "$R" && "$BIN" --test-threads=1 --nocapture --exact "$(path TestConformance)") >"$d/conformance.txt" 2>&1
		grep -H '^test result:' "$d"/*.txt | sed "s|^$d/|    |" | tee -a "$SUM"
		failing failures "$d" $MODES
		swapped "$d/unit.txt"
		;;
	stress)
		rm -rf "$OUT/stress" # a run that dies must not leave an earlier run's files to judge
		(cd "$R" && CARGO=./cg.sh FEATURES=$feats OUT=$OUT/stress ./test.sh stress >/dev/null 2>&1)
		grep -E '^(PASS|FAIL|SKIP|ALL|SOME) ' "$OUT/stress/summary.txt" | sed 's/^/    /' | tee -a "$SUM"
		passed "$OUT/stress/summary.txt" build build-tsan racy-regressions soak soak-race soak-background \
			soak-background-tags fuzz fuzz-concurrent fuzz-concurrent-tags
		failing race-failures "$OUT/stress" $RACES
		races "$OUT"/stress/{race-full,race-constant-time,race-background,race-no-cas2,soak-race}.txt
		;;
	perf)
		[ "$build" = default ] || { say "SKIP  perf (bench/ab.sh builds without features)"; continue; }
		rm -rf "$OUT/perf"
		(cd "$R" && CARGO=./cg.sh OUT=$OUT/perf ./test.sh perf "${GATES_BASE:-8b3ba44}" >"$OUT/perf.txt" 2>&1)
		grep -E '^(PASS|FAIL) ' "$OUT/perf/summary.txt" | sed 's/^/    /' | tee -a "$SUM"
		passed "$OUT/perf/summary.txt" perf
		;;
	*) say "rust-gates: unknown step $step" ;;
	esac
done
if run_bad; then exit 1; fi
