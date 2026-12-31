#!/bin/bash
# lab/tp/rust-gates.sh <tree> <name> <build> <step>...: R1's gates for the Rust port of a checkout (<tree>/rust) in one
# build: default (no features), drip (tfdrip) or regrow (tfdrip,tfregrow). Outputs go to ~/lab-tp-gates/<name>/<build>/,
# PASS/FAIL lines to its summary.txt and to stdout, as gates.sh's. Steps:
#   regression    the ten deterministic outputs of rust/test.sh regression, against the ported Go stack's
#                 (lab/tp/expected-ported/<build>/, from 26f6d86, real Bytes()); its conformance and TestRegress* runs are sanity's
#   tallies       the one-thread Upper fuzzer's cases 1-60, one at a time (TF_FUZZ_CASE), each case's line against
#                 lab/tp/expected-ported/<build>/tallies.txt (Go's, file:line prefix stripped; here TF_LOG's indent)
#   regrowdigest  TestRegrowDigest's lines (TF_EXP=1) against lab/tp/expected-ported/<build>/regrowdigest.txt
#   sanity        rust/test.sh sanity; each mode's failing tests against lab/tp/rust-expected-failures.list
#   modes         sanity's five runs of the suite alone, without rust/test.sh, which needs bash 4 (macOS has 3.2): the same
#                 list of failures, and the plain run must have used the 16-byte swap (TestCAS2 not skipped)
#   stress        rust/test.sh stress: its verdicts are printed, not judged (the listed failures fail its race runs too)
#   perf          rust/test.sh perf $GATES_BASE (default 8b3ba44, the port's base), default build only
# Exits 1 if a check of this run failed, differed or had nothing to compare. CARGO_TARGET_DIR defaults to
# ~/lab-tp-rs-target. GATES_PATH=<dir> puts another cargo first (CI's).
set -u
export PATH=${GATES_PATH:+$GATES_PATH:}$HOME/.cargo/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin
export CARGO_TARGET_DIR=${CARGO_TARGET_DIR:-$HOME/lab-tp-rs-target}
unset TF_CT TF_BG TF_NOCAS2 TF_EXP TF_SHORT TF_STRESS TF_FUZZ TF_FUZZ_CASE TF_CFUZZ TF_CFUZZ_TAGS TF_LOG TF_TIMING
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
	elif [ "$1" != failures ] && { [ ! -s "$2" ] || [ ! -s "$3" ]; }; then
		say "FAIL  $1 (empty: nothing to compare in $2 or $3)" # failures alone may hold none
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
	elif cmp -s "$2" "$3"; then say "same $1${4:+ (test.sh: ${4%% *})}"
	else say "DIFF $1${4:+ (test.sh: ${4%% *})}"; fi
}
failing() { # failing <dir>: the failing tests of the five runs whose output is in <dir>, against the list
	: >"$OUT/failures.txt"
	for m in unit:unit-plain constant-time:unit-ct background:unit-bg no-cas2:unit-nocas2 conformance:conformance-list; do
		f=$1/${m%%:*}.txt
		# a run that ended before libtest's closing line named no failures: it counts as one
		grep -q "^test result:" "$f" 2>/dev/null || echo "$build ${m##*:}: no \"test result:\" line" >>"$OUT/failures.txt"
		[ -f "$f" ] || continue
		# libtest's closing list (under --nocapture a test's FAILED isn't on its "test" line): the names
		# after the last "failures:" line, up to the blank line
		awk '/^failures:$/ { n = 0; delete a; on = 1; next } on && /^    [^ ]+$/ { a[++n] = $1; next } on { on = 0 }
			END { for (i = 1; i <= n; i++) { k = split(a[i], p, "::"); print p[k] } }' "$f" | sort -u |
			sed "s/^/$build ${m##*:}: --- FAIL: /" >>"$OUT/failures.txt"
	done
	sed -E 's/ *#.*$//' "$LAB/rust-expected-failures.list" 2>/dev/null | grep "^$build " | sort >"$OUT/failures.want"
	sort -o "$OUT/failures.txt" "$OUT/failures.txt"
	cmp_out failures "$OUT/failures.want" "$OUT/failures.txt"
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
		(cd "$R" && CARGO=./cg.sh FEATURES=$feats OUT=$OUT/sanity ./test.sh sanity >/dev/null 2>&1)
		grep -E '^(PASS|FAIL|SKIP) ' "$OUT/sanity/summary.txt" | sed 's/^/    /' | tee -a "$SUM"
		failing "$OUT/sanity"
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
		failing "$d"
		swapped "$d/unit.txt"
		;;
	stress)
		(cd "$R" && CARGO=./cg.sh FEATURES=$feats OUT=$OUT/stress ./test.sh stress >/dev/null 2>&1)
		grep -E '^(PASS|FAIL|SKIP|ALL|SOME) ' "$OUT/stress/summary.txt" | sed 's/^/    /' | tee -a "$SUM"
		;;
	perf)
		[ "$build" = default ] || { say "SKIP  perf (bench/ab.sh builds without features)"; continue; }
		(cd "$R" && CARGO=./cg.sh OUT=$OUT/perf ./test.sh perf "${GATES_BASE:-8b3ba44}" >"$OUT/perf.txt" 2>&1)
		grep -E '^(PASS|FAIL) ' "$OUT/perf/summary.txt" | tee -a "$SUM"
		;;
	*) say "rust-gates: unknown step $step" ;;
	esac
done
if run_bad; then exit 1; fi
