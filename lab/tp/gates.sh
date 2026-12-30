#!/bin/bash
# lab/tp/gates.sh <tree-go-dir> <name> <build> <step>...: the throughput lab's gates (TP-RESULTS.md, G0-G8) on one tree
# (a go/ directory: this clone's, an arm's worktree, or an export) in one build: default (no tags), drip (tfdrip) or
# regrow (tfdrip,tfregrow). Each check's output goes to ~/lab-tp-gates/<name>/<build>/<check>.txt through
# verify/lib/checks.sh's check, which prints PASS or FAIL; with GATES_EXPECT=1 an output must also equal
# lab/tp/expected-ported/<build>/<check>.txt (this script's clone), byte for byte; GATES_REF=base compares with
# lab/tp/expected-<build>/, the outputs from before main's fixes were ported. Steps:
#   equal   tfbench -exact and the regression tier's deterministic outputs; TestRegress*, TestConformance as pass/fail lists.
#           A test that fails behind the expected output is named, and fails its check unless the build's log is known to
#           fail it (the velocity tests, in drip and regrow)
#   digest  TestRegrowDigest's lines, which tell the regrow build from the drip build
#   snap    the snapshot check's tpsnap lines (TF_TP_SNAP=1) and TestTPMaxTick's tpmaxtick line
#   tallies the one-thread Upper fuzzer's cases 1-60, one at a time (TF_FUZZ_CASE), each case's summary line
#   suites  build, vet (and vet under lab/sw's tag sets), gofmt; the unit suite -short plain, TF_CT, TF_BG, TF_NOCAS2,
#           each as its normalized failure output (exit status not judged: the diff is)
#   short   G5 per arm: soak and concurrent fuzzer under -race 5 min, the fuzzer with tags shared 8 ways 5 min,
#           the Upper fuzzer 1e8, the racy regressions 300x
#   shortd  G5 per arm in the default build: soak and concurrent fuzzer, 5 min each
#   full    test.sh stress's commands with its defaults; fulld: its soak and both concurrent fuzzers
#   w13     W13's checks in the tfpush build (drip: tfdrip,tfpush; regrow: tfdrip,tfpush,tfregrow), fuzzer legs 5 min
#   perf    verify/ab.sh $GATES_BASE . (hit, batch, miss-insert) 6 rounds
#   tail    TestInsertTail default and TF_BG=1, interleaved, 3 each
#   ct      TestCTPads and TestCTParallel (checks.sh's ct_pads), 3 runs
# GATES_PATH=<dir> puts another Go first (CI's). GATES_TAGS=<tags> adds tags to the build's own (and to its tfpush build's): S5's tpnolinebytes.
set -u
export PATH=${GATES_PATH:+$GATES_PATH:}$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local CGO_ENABLED=0
unset TF_CT TF_BG TF_NOCAS2 TF_EXP TF_TP_SNAP TF_STRESS TF_STRESS_TAGS TF_FUZZ TF_CFUZZ TF_CFUZZ_TAGS TF_CFUZZ_STRAGGLE \
	TF_DRIP_RACE_ROUNDS TF_DRIP_FRESH_ROUNDS TF_DRIP_ROUNDS TF_DRIP_MODES TF_DRIP_SHAPES TF_TABLES TF_CTEXP TF_TIMING
LAB=$(cd "$(dirname "$0")" && pwd)
[ $# -ge 4 ] || { sed -n '2,28p' "$0"; exit 2; }
tree=$1 name=$2 build=$3
shift 3
case $build in
default) tags= push= ;;
drip) tags=tfdrip push=tfdrip,tfpush ;;
regrow) tags=tfdrip,tfregrow push=tfdrip,tfpush,tfregrow ;;
*) echo "gates: unknown build $build"; exit 2 ;;
esac
if [ -n "${GATES_TAGS:-}" ]; then
	tags=${tags:+$tags,}$GATES_TAGS
	push=${push:+$push,$GATES_TAGS}
fi
cd "$tree" || exit 2
export GOFLAGS=-tags=$tags
export OUT=$HOME/lab-tp-gates/$name/$build
mkdir -p "$OUT"
. verify/lib/checks.sh
# an empty stored output compares equal to a check that printed nothing: it fails the check instead
eval "checks_$(declare -f check)"
check() {
	if [ "$2" != - ] && [ ! -s "$2" ]; then say "FAIL  $1 (stored output $2 is missing or empty)"; failed=1; return; fi
	checks_check "$@"
}
case ${GATES_REF:-ported} in
ported) E=$LAB/expected-ported/$build ;;
base) E=$LAB/expected-$build ;;
*) echo "gates: unknown GATES_REF $GATES_REF"; exit 2 ;;
esac
want() { if [ "${GATES_EXPECT:-0}" = 1 ]; then echo "$E/$1.txt"; else echo -; fi; }
race() { env CGO_ENABLED=1 CC=$HOME/bin/zcc GOFLAGS="-tags=$tags -ldflags=-linkmode=external" "$@"; }
strip() { sed -E 's/\t[0-9.]+s$//; s/ \([0-9.]+s\)//g; s/^(ok|FAIL)(\s+\S+)\s+[0-9.]+s$/\1\2/'; }
passfail() { go test -count=1 -run "$1" -v . 2>&1 | grep -E '^\s*--- (PASS|FAIL|SKIP):' | strip | sort; }
suite() { env "$@" go test -short -count=1 ./... 2>&1 | strip; return 0; }
fmtcheck() { local f; f=$(gofmt -l .); [ -z "$f" ] || { echo "not gofmt-ed: $f"; return 1; }; }
tpsnap() { TF_TP_SNAP=1 TF_EXP=1 go test -count=1 -run '^TestAnswerDigest$' -v . | grep '^tpsnap '; }
maxtick() { go test -count=1 -run '^TestTPMaxTick$' -v . | grep -o 'tpmaxtick [0-9]*'; }
regrowdigest() { TF_EXP=1 go test -count=1 -run '^TestRegrowDigest$' -v . | sed -nE 's/^ *[a-z_]+\.go:[0-9]+: (regrowdigest )/\1/p'; }
# checks.sh's pipelines end in sed or grep, whose exit status hides the test's. judged runs one with pipefail, keeps that
# status in $OUT/<check>.rc and leaves the output to check; verdict then reads the status.
judged() { local n=$1; shift; (set -o pipefail; "$@"); echo $? >"$OUT/$n.rc"; }
verdict() { # verdict <check>
	local rc
	rc=$(cat "$OUT/$1.rc" 2>/dev/null)
	[ "$rc" = 0 ] && return
	case $build:$1 in
	drip:velocity-bound | drip:velocity-information | regrow:velocity-bound | regrow:velocity-information)
		say "NOTE  $1: its test fails, as the drip log's builds do (exit $rc); the output alone is judged" ;;
	*) say "FAIL  $1: its test failed (exit ${rc:-unknown}) behind the output above"; failed=1 ;;
	esac
}
w13only() { "$@" 2>&1 | grep -E 'W13|^(--- |ok|FAIL|PASS)' | strip; }
tallies() {
	local b c
	b=$(mktemp)
	go test -c -o "$b" . || return 1
	for c in $(seq 1 60); do
		TF_FUZZ_CASE=$c "$b" -test.run '^TestFuzzUpper$' -test.v 2>&1 | grep -E 'case [0-9]+:|FAIL|panic' | sed -E 's/^\s*[a-z_]+\.go:[0-9]+: //'
	done
	rm -f "$b"
}
twice0() { local n=$1; shift; "$@" >"$OUT/$n.raw" 2>&1; grep -q 'cases with a touch twice 0$' "$OUT/$n.raw"; }
for step in "$@"; do
	say "== $name $build $step ($(date +%T))"
	case $step in
	equal)
		check exact "$(want exact)" go run ./cmd/tfbench -exact
		for c in placement register_experiment velocity_bound velocity_information attacks rates sketch_experiments \
			flood_sizing answer_digest; do
			check "${c//_/-}" "$(want "${c//_/-}")" judged "${c//_/-}" "$c"
			verdict "${c//_/-}"
		done
		check regress-list "$(want regress-list)" passfail '^TestRegress'
		check conformance-list "$(want conformance-list)" passfail '^TestConformance$'
		;;
	digest)
		check regrowdigest "$(want regrowdigest)" judged regrowdigest regrowdigest
		verdict regrowdigest
		;;
	tallies)
		check tallies "$(want tallies)" tallies
		;;
	snap)
		check tpsnap "$(want tpsnap)" tpsnap
		check maxtick "$(want maxtick)" maxtick
		;;
	suites)
		check build - go build ./...
		check vet - go vet ./...
		for ts in tfdrip,tfpush tfdrip,tfpush,tfregrow tfdrip,w16 tfdrip,tfregrow,w16; do
			check "vet-${ts//,/-}" - env GOFLAGS=-tags=$ts go vet ./...
		done
		check gofmt - fmtcheck
		check unit-plain "$(want unit-plain)" suite
		check unit-ct "$(want unit-ct)" suite TF_CT=1
		check unit-bg "$(want unit-bg)" suite TF_BG=1
		check unit-nocas2 "$(want unit-nocas2)" suite TF_NOCAS2=1
		;;
	short)
		check soak-race - race env TF_STRESS=5m go test -race -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check cfuzz-race - race env TF_CFUZZ=5m go test -race -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check cfuzz-race-tags - race env TF_CFUZZ=5m TF_CFUZZ_TAGS=8 go test -race -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check fuzz - env TF_FUZZ=1e8 go test -count=1 -run '^TestFuzzUpper$' -v -timeout 0 .
		check racy-regressions - verify/replay.sh stress 300
		;;
	shortd)
		check soak - env TF_STRESS=5m go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check cfuzz - env TF_CFUZZ=5m go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		;;
	full)
		check race-full - race go test -race -count=1 -timeout 30m ./...
		check racy-regressions - verify/replay.sh stress 300
		check soak - env TF_STRESS=60s go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check soak-race - race env TF_STRESS=20s go test -race -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check soak-background - env TF_BG=1 TF_STRESS=60s go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check soak-background-tags - env TF_BG=1 TF_STRESS=60s TF_STRESS_TAGS=8 go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check fuzz - env TF_FUZZ=1e9 go test -count=1 -run '^TestFuzzUpper$' -v -timeout 0 .
		check fuzz-concurrent - env TF_CFUZZ=5m go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check fuzz-concurrent-tags - env TF_CFUZZ=5m TF_CFUZZ_TAGS=8 go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		;;
	fulld)
		check soak - env TF_STRESS=60s go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
		check fuzz-concurrent - env TF_CFUZZ=5m go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check fuzz-concurrent-tags - env TF_CFUZZ=5m TF_CFUZZ_TAGS=8 go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		;;
	w13)
		[ -n "$push" ] || { say "SKIP  w13 (no tfpush build of default)"; continue; }
		export GOFLAGS=-tags=$push
		check w13-legs "$(want w13-legs)" w13only go test -count=1 -run '^(TestDripHotRestoreFresh|TestPushPaths|TestPushNames)$' -v -timeout 2m .
		check w13-legs-race - race env GOFLAGS="-tags=$push -ldflags=-linkmode=external" go test -race -count=1 -run '^(TestDripHotRestoreFresh|TestPushPaths|TestPushNames)$' -v -timeout 2m .
		check w13-race - env TF_DRIP_FRESH_ROUNDS=200000 go test -count=1 -run '^TestDripHotFreshRace$' -v -timeout 30m .
		check w13-race-race - race env GOFLAGS="-tags=$push -ldflags=-linkmode=external" TF_DRIP_FRESH_ROUNDS=20000 go test -race -count=1 -run '^TestDripHotFreshRace$' -v -timeout 30m .
		check w13-w11 - go test -count=1 -run '^TestDripHotRestore(Legs|PushOnce)$' -v -timeout 2m .
		check w13-w7 - env TF_EXP=1 TF_DRIP_MODES=bg TF_DRIP_SHAPES=spread TF_DRIP_ROUNDS=20000 go test -count=1 -run '^TestDripConcurrentCounts$' -v -timeout 30m .
		check w13-cfuzz - twice0 w13-cfuzz env TF_CFUZZ=5m go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check w13-cfuzz-straggle - twice0 w13-cfuzz-straggle env TF_CFUZZ=5m TF_CFUZZ_STRAGGLE=1 go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		check w13-cfuzz-tags - twice0 w13-cfuzz-tags env TF_CFUZZ=5m TF_CFUZZ_TAGS=8 go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
		export GOFLAGS=-tags=$tags
		;;
	perf)
		check perf - verify/ab.sh "${GATES_BASE:?set GATES_BASE}" . '^Benchmark(CheckAndTouchHit|CheckAndTouchBatch|CheckAndTouchMissInsert)$' 6
		;;
	tail)
		for i in 1 2 3; do
			check "tail-plain-$i" - env TF_EXP=1 TF_TABLES=3 go test -count=1 -run '^TestInsertTail$' -v .
			check "tail-bg-$i" - env TF_EXP=1 TF_TABLES=3 TF_BG=1 go test -count=1 -run '^TestInsertTail$' -v .
		done
		;;
	ct)
		for i in 1 2 3; do check "ct-$i" - ct_pads; done
		;;
	*) say "FAIL  unknown step $step"; failed=1 ;;
	esac
	cat "$SUM" >>"$OUT/gates.log"
	: >"$SUM"
done
exit $failed
