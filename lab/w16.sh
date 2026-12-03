#!/bin/bash
# lab/sw W16's runner (SW-RESULTS.md): lab/w16.sh <launch>. A launch runs one build of the library through every check
# of W15's reading (lab/w15.sh's steps 2 to 5, not rerun), its outputs in lab/w16/<launch>/, which must not exist: a
# launch is never rerun, and none clears another's outputs. W16 takes the drip log's guards out one at a time, each by a
# build tag of its own (w16<switch>), and the tag w16 counts how often each guard acted: every test binary of a w16
# build prints "W16 start: pid=<n> off=<switch|none> drip=<b> regrow=<b> push=<b>" first on stdout, appends "W16 reach:
# pid=<n> end=0 off=... w4c=<n> w4d=<n> placed=<n> forget=<n> kill=<n> bump=<n> unpoint=<n> promote=<n> misscut=<n>
# snap=<n>" every 30 s to the file TF_W16_REACH names, and at its end appends the same line with end=1 there and prints
# it. The head is the clone's commit; fe3dced is the library's base. The launches and their builds:
#   code                     go vet, the refused tag combinations and the compiled code: builds only, no test runs;
#   control-drip             tfdrip,w16: no guard out, every test run, own tests included;
#   control-regrow           tfdrip,tfregrow,w16: the same;
#   forget, kill             tfdrip,w16,w16<switch>;
#   w4c, w4d, placed, bump, unpoint, promote, misscut, snap
#                            tfdrip,tfregrow,w16,w16<switch>.
# W13's checks add tfpush (tfdrip,tfpush,w16,... and tfdrip,tfpush,tfregrow,w16,...). A switch's own tests are one
# pattern P (own() below): the sight passes it as -run and every counted run of the switch's launch as -skip
# (-test.skip for the bgc binary), so that the two are complements by go test's own matcher. A control's sight runs the
# patterns of every switch of its build, and its counted runs skip nothing.
# The steps (W16_STEPS; the code launch has the one step code) and their files, <check> being the file's name less .txt:
#   code     vet.txt: "W16 gofmt: <clean|files>"; "W16 vet: tags=[<tags>] exit=<n>" for go vet ./... in W15's six tag
#            sets and every set a launch builds (each launch's tags, and with tfpush); "W16 refusal: tags=[<tags>]
#            exit=<n> messages=[<m>; ...] want=[<m>] <as wanted|NOT AS WANTED>" for each refused combination's go vet .
#            Then fe3dced's go/ (git archive) and the head's, each built with -gcflags=-m=2 and with -gcflags=-S, a fresh
#            GOCACHE each, GOAMD64=v1, amd64 and arm64, under default, tfdrip and tfdrip,tfregrow, and the head also
#            under tfdrip,w16 and tfdrip,tfregrow,w16. The dumps go to ~/lab-sw-out/w16-code/code (refused if it exists;
#            a scratch clone's to ~/lab-sw-out/dry16-code, cleared). lab/w15-code.py's line and then exit=<n> are in
#            code-gate-<arch>-<default|tfdrip|tfregrow>.txt (fe3dced's build against the head's) and
#            code-control-<arch>-<tfdrip|tfregrow>.txt (the head's build against its w16 build), tfregrow naming
#            tfdrip,tfregrow;
#   sight    sight.txt: P alone, TF_EXP=1 (the probe sights skip without it), TF_DRIP_ROUNDS=20000, and W11's and
#            W11b's plain budgets TF_DRIP_RACE_ROUNDS=200000 and TF_DRIP_FRESH_ROUNDS=200000 (without them placed's
#            TestDripHotRestoreRace and TestDripHotFreshRace skip);
#   equal    exact.txt (go run ./cmd/tfbench -exact), digest.txt (TestAnswerDigest, TF_EXP=1: its "cell" lines alone),
#            robust.txt (TestShortWindowRobust, TF_EXP=1, periodic and sustained), conf.txt (TestConformance);
#   correct  unit-<plain|TF_CT=1|TF_BG=1|TF_NOCAS2=1>.txt (go test -short ./..., not -v); races.txt and races-race.txt
#            (TestSlotUnitRaces, TestDripRegrowRace, ...Moved, ...Recall and, under tfregrow, ...Read); pushonce.txt
#            (TestDripPushOnce, 5000 rounds) and pushonce-race.txt (500); bgc.txt and bgc-race.txt
#            (TestBackgroundConcurrentCounts over a test binary, 200 runs, 20 under -race: W15's line "W15 bgc:
#            runs=<n> fails=<k>", and where the loop stopped "W16 bgc: stopped at run <i>: reach <n>"; a failing run's
#            output in bgc-fail-<i>.txt or bgc-race-fail-<i>.txt); soak-race.txt (TestStressSoak, TF_STRESS=5m) and
#            cfuzz-race.txt (TestFuzzConcurrent, TF_CFUZZ=5m), both under -race;
#   w13      W13's checks, in w13/: legs.txt and legs-race.txt (TestDripHotRestoreFresh, TestPushPaths, TestPushNames);
#            race.txt (TestDripHotFreshRace, 200,000 rounds) and race-race.txt (20,000); w11.txt
#            (TestDripHotRestoreLegs, ...PushOnce); w7.txt (TestDripConcurrentCounts: Background, spread, 20,000
#            rounds); the fuzzer's three legs, 60 minutes each: cfuzz.txt, cfuzz-straggle.txt (TF_CFUZZ_STRAGGLE=1) and
#            cfuzz-tags.txt (TF_CFUZZ_TAGS=8);
#   probe    a.txt (leg A: five seeds, nine delays, its per-query files in $Q/<launch>, removed after the run); b.txt
#            (leg B: (9,9), nine delays, plain;bg;ct, three repeats); brace.txt (its shared keys under -race,
#            jitter:1000, plain, once); bnocas2.txt (its shared keys under TF_NOCAS2=1, plain;bg, three repeats).
# The probe's join and the step 1 sights of W15 are not checks here. Every run is -count=1, with -v but for the suites,
# stdout and stderr in its file, and TF_W16_REACH=<dir>/reach/<check>.txt, a / in <check> written - (reach/w13-cfuzz.txt);
# exact.txt has no reach file. A check whose tests are all its switch's own is not run: pushonce and pushonce-race
# under w4c and w4d; w13/race, w13/race-race and w13/w11 under placed.
# The caps are W15's go test -timeout, with W15's -timeout 0 replaced: 30m for the sight, conf, the races, pushonce, a
# bgc run, W13's legs, race and w11, and for the soak, cfuzz-race, W7 and brace; 60m for a suite, the digest, robust,
# races-race, pushonce-race and bnocas2; 90m for leg B and each fuzzer leg; 120m for leg A; and 30m for exact, which
# has no -timeout (18 s in W15). Every run is wrapped in a backstop, timeout -k 1m <cap + 10m>, in a process group of
# its own. A run the backstop ends, or one whose go test -timeout panicked, is cut: never read, never a catch.
# The stops, in switch launches only: the bgc loop ends at a failing run, not cut, whose own reach for the switch is
# above 0 (its end line in its output or, for a run that died, the last line its pid wrote to the reach file); the
# fuzzer runs with TF_CFUZZ_STOP=1, cfuzz-race and W13's three legs (the test ends at a failing case once the
# switch's reach is above 0), and after a leg that failed, not cut, with its reach above 0, the later legs are not
# run. Every other check runs whole.
# progress.txt is the log, every line "[hh:mm:ss] <step>: <text>", with the runs' short status lines between. Its keyed
# lines: first "W16 <launch>: head <40 hex>; build <tags>; <go version>; steps [<steps>]"; for each check one of
# "<check>: done", "<check>: own", "<check>: NO LINES (<pattern>)", "<check>: CUT (<cap>)", "<check>: skipped: caught by
# <check>", "<check>: A PACKAGE DID NOT BUILD"; for the bgc loop also "<check>: runs=<n> fails=<k>" and, where it
# stopped, "<check>: stopped at run <i>: reach <n>"; last "W16 <launch>: exit <n>". A step ends "<step>: step done" or
# "<step>: step NOT DONE: <n> checks without their lines". The reading judges the files, not exit codes: a run counts
# only with its expected lines (the pattern in its NO LINES line). Exit 0 if every check has its done, own or skipped
# line (and in the code launch gofmt is clean, every vet set exits 0, every refusal is as wanted and every gate's
# exit is 0); 1 if not; 2 if the script cannot start, nothing written then.
# Refused before anything is written: an unknown launch; an existing lab/w16/<launch>/; a tree that differs from its
# commit over go, lab/w16* (less lab/w16/), SW-RESULTS.md, lab/w15*, lab/w13, lab/w12 or lab/w4e; library files that
# differ from fe3dced's beyond LIB below, or test or verify files beyond TESTS; a launch directory present whose
# progress.txt names another head, or none; on the real clone, a switch launch whose build's control has no "exit 0"
# line; an override without W16_LAB naming a scratch clone. Never rerun a launch.
# W16_LAB (the clone), W16_Q (the query directory), W16_STEPS (the steps to run, default "sight equal correct w13
# probe"; the code launch's one step is code) and the go test -run patterns W16_RUN_SIGHT (in place of P), _EXACT (set,
# the exact check runs go test -run with it in place of go run ./cmd/tfbench -exact), _DIGEST, _ROBUST, _UNIT (set,
# the suites pass -run with it; unset, they run whole), _CONF, _RACES, _PUSHONCE, _BGC, _SOAK, _CFUZZ, _LEGS, _W13RACE,
# _W11, _W7, _FUZZER and _PROBE are for trying the script on a scratch clone with stand-in tests only: any of them but
# W16_LAB is refused unless W16_LAB names a clone other than ~/lab-sw, which then needs its own W16_Q, a direct child
# of ~/lab-sw-out named dry16*-q. The real reading's Q is ~/lab-sw-out/w16-q. No budget is an override.
set -u
[ -n "${HOME:-}" ] || { echo "HOME is not set: stop" >&2; exit 2; }
export LC_ALL=C
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin
export GOTOOLCHAIN=local CGO_ENABLED=0
unset TF_CT TF_BG TF_NOCAS2 TF_EXP TF_DRIP_RACE_ROUNDS TF_DRIP_FRESH_ROUNDS TF_DRIP_ROUNDS TF_DRIP_MODES TF_DRIP_SHAPES
unset TF_STRESS TF_CFUZZ TF_CFUZZ_TAGS TF_STRESS_TAGS TF_CFUZZ_STRAGGLE TF_CFUZZ_SEED TF_CFUZZ_CASE TF_CFUZZ_RUNS
unset TF_SW_WORKLOADS TF_SW_FILTER TF_W16_REACH TF_CFUZZ_STOP
for v in $(compgen -e | grep -E '^(TF_|GO(FLAGS|ARCH|OS|AMD64|ARM64|EXPERIMENT|CACHE|MAXPROCS|GC|DEBUG|ROOT|WORK)$)'); do unset "$v"; done

B=fe3dced # the library's base
DRIPSW="forget kill"
REGROWSW="w4c w4d placed bump unpoint promote misscut snap"
SWITCHES="w4c w4d placed forget kill bump unpoint promote misscut snap"
LAUNCHES="code control-drip control-regrow $SWITCHES"
# the files that may differ from fe3dced's: the library's, and the tests'
LIB="go/touch.go go/cuckoo.go go/drip.go go/register.go go/hot.go go/slots.go go/w16.go go/w16_on.go go/w16_off.go"
LIB="$LIB go/w16_needs_w16.go go/w16_needs_drip.go go/w16_needs_regrow.go go/w16_drip_alone.go go/w16off_none.go"
for s in $SWITCHES; do LIB="$LIB go/w16off_$s.go"; done
TESTS="go/fuzzconc_test.go go/w16_main_test.go"
# own <switch>: the switch's own tests, one go test pattern, split by go test at its top-level | and then at /
own() {
	case $1 in
	w4c | w4d) echo '^TestDripPushOnce$' ;;
	placed) echo '^(TestDripHotRestorePushOnce|TestDripHotRestoreLegs|TestDripHotRestoreRace|TestDripHotRestoreFresh|TestDripHotFreshRace)$' ;;
	forget) echo '^TestDripRegrowRace$|^TestSlotUnitRaces$/^(stamp|unpoint)$' ;;
	kill) echo '^(TestDripRegrowNext|TestDripRegrowSight|TestShortWindowLagClassify|TestShortWindowLagSplitSight|TestShortWindowRegrowSight)$|^TestSlotUnitRaces$/^(stamp|unpoint)$' ;;
	bump | unpoint) echo '^(TestDripRegrow(Next|Sight|Race|Moved|Recall|Cut|HoldLoop|Read|ReadBound|ReadAbsent)|TestShortWindowRegrowSight)$|^TestSlotUnitRaces$/^(stamp|unpoint)$' ;;
	promote | misscut | snap) echo '^(TestDripRegrow(Next|Sight|Race|Moved|Recall|Cut|HoldLoop|Read|ReadBound|ReadAbsent)|TestShortWindowRegrowSight)$' ;;
	esac
}
# ctlexit <progress.txt> <control>: the control's progress.txt has its line "W16 <control>: exit 0" (written last, when
# every check had its lines)
ctlexit() { grep -qxE "\[[0-9]{2}:[0-9]{2}:[0-9]{2}\] W16 $2: exit 0" "$1" 2>/dev/null; }

# --- the guards: all of them before anything is written or run ------------------------------------------------------
# A W16_ name that is not an override is refused, and so is an empty one (a stand-in pattern left empty would run the
# real test); an override other than W16_LAB is refused unless W16_LAB names a scratch clone.
for v in $(compgen -e | grep -E '^W16_'); do
	case $v in
	W16_LAB | W16_Q | W16_STEPS | W16_RUN_SIGHT | W16_RUN_EXACT | W16_RUN_DIGEST | W16_RUN_ROBUST | W16_RUN_UNIT) ;;
	W16_RUN_CONF | W16_RUN_RACES | W16_RUN_PUSHONCE | W16_RUN_BGC | W16_RUN_SOAK | W16_RUN_CFUZZ | W16_RUN_LEGS) ;;
	W16_RUN_W13RACE | W16_RUN_W11 | W16_RUN_W7 | W16_RUN_FUZZER | W16_RUN_PROBE) ;;
	*) echo "$v is not an override of this script: stop" >&2; exit 2 ;;
	esac
	[ -n "${!v}" ] || { echo "$v is set but empty: an override names its value: stop" >&2; exit 2; }
done
L=$(realpath -m "${W16_LAB:-$HOME/lab-sw}") && REALL=$(realpath -m "$HOME/lab-sw") && SO=$(realpath -m "$HOME/lab-sw-out") ||
	{ echo "cannot resolve the clone or lab-sw-out: stop" >&2; exit 2; }
scratch=
{ [ -n "${W16_LAB:-}" ] && [ "$L" != "$REALL" ]; } && scratch=1
if [ -z "$scratch" ] && [ -n "$(compgen -e | grep -E '^W16_' | grep -vx 'W16_LAB')" ]; then
	echo "an override (W16_Q, W16_STEPS or W16_RUN_*) is set without W16_LAB naming a clone other than $REALL: stop" >&2
	exit 2
fi
if [ -n "$scratch" ] && [ -z "${W16_Q:-}" ]; then
	echo "W16_LAB is set without W16_Q: the default query directory is the real reading's: stop" >&2
	exit 2
fi
Q=$(realpath -m "${W16_Q:-$HOME/lab-sw-out/w16-q}") || { echo "cannot resolve the query directory: stop" >&2; exit 2; }
# Q holds leg A's per-query files in Q/<launch>, which the test makes and the runner removes with rm -rf: Q is a direct
# child of lab-sw-out, outside the clone (not the clone, not inside it, not a parent of it). The real clone's is named
# w16*-q; a scratch clone's dry16*-q, never the real reading's own w16-q.
bad_q=
case "$Q" in "$SO"/?*) ;; *) bad_q="is not under $SO" ;; esac
[ "$(dirname "$Q")" = "$SO" ] || bad_q="is not a direct child of $SO"
if [ -n "$scratch" ]; then
	case "${Q##*/}" in dry16*-q) ;; *) bad_q="is not named dry16*-q (a scratch clone's)" ;; esac
	[ "$Q" != "$SO/w16-q" ] || bad_q="is the real reading's query directory"
else
	case "${Q##*/}" in w16*-q) ;; *) bad_q="is not named w16*-q" ;; esac
fi
case "$Q/" in "$L/"*) bad_q="is the clone or inside it" ;; esac
case "$L/" in "$Q/"*) bad_q="is the clone or a parent of it" ;; esac
[ -z "$bad_q" ] || { echo "the query directory $Q $bad_q: stop" >&2; exit 2; }
# the launch: its build (T, with BT the tags of its runs), its switch and its control
[ $# -eq 1 ] || { echo "usage: lab/w16.sh <launch>, one of: $LAUNCHES: stop" >&2; exit 2; }
LAUNCH=$1 SW= CTL= T=
case $LAUNCH in
code) ;;
control-drip) T=tfdrip ;;
control-regrow) T=tfdrip,tfregrow ;;
forget | kill) T=tfdrip SW=$LAUNCH CTL=control-drip ;;
w4c | w4d | placed | bump | unpoint | promote | misscut | snap) T=tfdrip,tfregrow SW=$LAUNCH CTL=control-regrow ;;
*) echo "$LAUNCH is not a launch of this script (one of: $LAUNCHES): stop" >&2; exit 2 ;;
esac
# the clone is a git work tree's top
top=$(git -C "$L" rev-parse --show-toplevel 2>/dev/null) && [ "$(realpath -m "$top")" = "$L" ] ||
	{ echo "$L is not the top of a git work tree: stop" >&2; exit 2; }
git -C "$L" cat-file -e "$B^{commit}" 2>/dev/null || { echo "$B is not a commit here: stop" >&2; exit 2; }
[ -d "$L/go" ] || { echo "$L/go is not there: stop" >&2; exit 2; }
if [ "$LAUNCH" = code ]; then ALL=code; else ALL="sight equal correct w13 probe"; fi
STEPS=$(echo ${W16_STEPS:-$ALL})
[ -n "$STEPS" ] || { echo "W16_STEPS names no step: stop" >&2; exit 2; }
for s in $STEPS; do
	case " $ALL " in *" $s "*) ;; *) echo "W16_STEPS names $s, not a step of the $LAUNCH launch ($ALL): stop" >&2; exit 2 ;; esac
done
# the tree is clean over every W16 file and every file the reading reads, and each one is committed; lab/w16/, the
# launches' outputs, is not part of it
git -C "$L" ls-files --error-unmatch lab/w16.sh lab/w15-code.py go/w16.go go/w16_on.go go/w16_off.go go/w16off_none.go \
	go/w16_main_test.go go/fuzzconc_test.go go/swregrow_test.go lab/w15 lab/w13 lab/w12/a-drip.txt lab/w4e/exact-drip.txt \
	>/dev/null 2>&1 || { echo "a W16 file or one the reading reads is not committed: commit it first" >&2; exit 2; }
st=$(git -C "$L" status --porcelain -- go 'lab/w16*' SW-RESULTS.md 'lab/w15*' lab/w13 lab/w12 lab/w4e ':(exclude)lab/w16/') ||
	{ echo "git status failed: stop" >&2; exit 2; }
[ -z "$st" ] || {
	echo "the tree differs from its commit over go, lab/w16*, SW-RESULTS.md, lab/w15*, lab/w13, lab/w12 or lab/w4e: commit it first" >&2
	exit 2
}
H40=$(git -C "$L" rev-parse HEAD) && [[ $H40 =~ ^[0-9a-f]{40}$ ]] || { echo "git rev-parse HEAD failed: stop" >&2; exit 2; }
# the files under go that differ from fe3dced's are LIB's and TESTS' alone (the tree is its commit, so HEAD's diff is
# the tree's)
d=$(git -C "$L" diff --name-only $B HEAD -- go) || { echo "git diff against $B failed: stop" >&2; exit 2; }
extra_lib= extra_go=
for f in $d; do
	case " $LIB $TESTS " in *" $f "*) continue ;; esac
	case $f in go/*_test.go | go/verify/*) extra_go="$extra_go $f" ;; *) extra_lib="$extra_lib $f" ;; esac
done
[ -z "$extra_lib" ] || { echo "library files differ from $B's beyond W16's list:$extra_lib: stop" >&2; exit 2; }
[ -z "$extra_go" ] || { echo "test or verify files differ from $B's beyond $TESTS:$extra_go: stop" >&2; exit 2; }
# the launch's directory is new, and every launch directory present names this head
W16D=$L/lab/w16
O=$W16D/$LAUNCH
[ ! -e "$O" ] && [ ! -L "$O" ] || { echo "$O exists: a launch is never rerun: stop" >&2; exit 2; }
for x in $LAUNCHES; do
	[ -e "$W16D/$x" ] || continue
	h=$(head -1 "$W16D/$x/progress.txt" 2>/dev/null | sed -nE "s/^\[[0-9:]{8}\] W16 $x: head ([0-9a-f]{40});.*/\1/p")
	[ "$h" = "$H40" ] || { echo "lab/w16/$x/progress.txt names head ${h:-none}, not $H40: one head across launches: stop" >&2; exit 2; }
done
# on the real clone a switch runs only after its build's control has run whole
if [ -z "$scratch" ] && [ -n "$SW" ]; then
	ctlexit "$W16D/$CTL/progress.txt" "$CTL" ||
		{ echo "lab/w16/$CTL/progress.txt has no line \"W16 $CTL: exit 0\": $SW's control runs whole first: stop" >&2; exit 2; }
fi
command -v python3 >/dev/null && command -v go >/dev/null && command -v timeout >/dev/null && [ -x "$HOME/bin/zcc" ] ||
	{ echo "python3, go, timeout or ~/bin/zcc is missing: stop" >&2; exit 2; }
case "$(go version)" in *" go1.24.7 "*) ;; *) echo "go is not 1.24.7 (GOTOOLCHAIN=local): stop" >&2; exit 2 ;; esac
# the code launch's dumps: a real reading's are never overwritten; a scratch clone's are cleared
D=
if [ "$LAUNCH" = code ]; then
	if [ -n "$scratch" ]; then D=$SO/dry16-code; else D=$SO/w16-code/code; fi
	[ -n "$scratch" ] || [ ! -e "$D" ] || { echo "$D exists: the code launch's dumps are never overwritten: stop" >&2; exit 2; }
fi
# the tags, the own pattern, the -run patterns and the stops
BT=$T,w16${SW:+,w16$SW}
T13=${T/tfdrip/tfdrip,tfpush},w16${SW:+,w16$SW}
case $LAUNCH in control-drip) CS=$DRIPSW ;; control-regrow) CS=$REGROWSW ;; *) CS= ;; esac
P= SKIP=() TSKIP=() STOPENV=()
if [ -n "$SW" ]; then
	P=$(own "$SW")
	SKIP=(-skip "$P") TSKIP=(-test.skip "$P") STOPENV=(TF_CFUZZ_STOP=1)
else
	P=$(for s in $CS; do own "$s"; done | sort -u | paste -sd'|' -)
fi
RUN_SIGHT=${W16_RUN_SIGHT:-$P} RUN_DIGEST=${W16_RUN_DIGEST:-'^TestAnswerDigest$'} RUN_ROBUST=${W16_RUN_ROBUST:-'^TestShortWindowRobust$'}
RUN_UNIT=${W16_RUN_UNIT:-} RUN_CONF=${W16_RUN_CONF:-'^TestConformance$'}
if [ "$T" = tfdrip ]; then
	RUN_RACES=${W16_RUN_RACES:-'^(TestSlotUnitRaces|TestDripRegrowRace|TestDripRegrowMoved|TestDripRegrowRecall)$'}
else
	RUN_RACES=${W16_RUN_RACES:-'^(TestSlotUnitRaces|TestDripRegrowRace|TestDripRegrowMoved|TestDripRegrowRecall|TestDripRegrowRead)$'}
fi
RUN_PUSHONCE=${W16_RUN_PUSHONCE:-'^TestDripPushOnce$'} RUN_BGC=${W16_RUN_BGC:-'^TestBackgroundConcurrentCounts$'}
RUN_SOAK=${W16_RUN_SOAK:-'^TestStressSoak$'} RUN_CFUZZ=${W16_RUN_CFUZZ:-'^TestFuzzConcurrent$'}
RUN_LEGS=${W16_RUN_LEGS:-'^(TestDripHotRestoreFresh|TestPushPaths|TestPushNames)$'} RUN_W13RACE=${W16_RUN_W13RACE:-'^TestDripHotFreshRace$'}
RUN_W11=${W16_RUN_W11:-'^TestDripHotRestore(Legs|PushOnce)$'} RUN_W7=${W16_RUN_W7:-'^TestDripConcurrentCounts$'}
RUN_FUZZER=${W16_RUN_FUZZER:-'^TestFuzzConcurrent$'} RUN_PROBE=${W16_RUN_PROBE:-'^TestShortWindowRegrow$'}
UNIT_RUN=()
[ -n "$RUN_UNIT" ] && UNIT_RUN=(-run "$RUN_UNIT") # the suites take no -run unless a stand-in trial sets one

# --- nothing is written before this line ----------------------------------------------------------------------------
W=$(mktemp -d) || { echo "cannot make a scratch directory: stop" >&2; exit 2; }
KID= QL=
# on exit: the running backstop (timeout forwards the signal to its process group), a leg A's per-query files, the
# scratch directory
trap '[ -z "$KID" ] || kill -TERM "$KID" 2>/dev/null; [ -z "$QL" ] || rm -rf "$QL"; rm -rf "$W"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
mkdir -p "$W16D" && mkdir "$O" || { echo "cannot make $O: stop" >&2; exit 2; }
if [ "$LAUNCH" != code ]; then
	mkdir "$O/reach" || { echo "cannot make $O/reach: stop" >&2; exit 2; }
	case " $STEPS " in *" w13 "*) mkdir "$O/w13" || { echo "cannot make $O/w13: stop" >&2; exit 2; } ;; esac
fi
log() { echo "[$(date +%T)] $*" | tee -a "$O/progress.txt"; }
race() { CGO_ENABLED=1 CC=$HOME/bin/zcc GOFLAGS=-ldflags=-linkmode=external "$@"; }
want() { case " $STEPS " in *" $1 "*) return 0 ;; esac; return 1; }
if [ "$LAUNCH" = code ]; then
	log "W16 $LAUNCH: head $H40; build default tfdrip tfdrip,tfregrow tfdrip,w16 tfdrip,tfregrow,w16; $(go version | cut -d' ' -f3); steps [$STEPS]"
else
	log "W16 $LAUNCH: head $H40; build $BT; $(go version | cut -d' ' -f3); steps [$STEPS]"
fi
# a trial says so in its progress.txt
for v in $(compgen -e | grep -E '^W16_' | sort); do log "override: $v=${!v}"; done
if [ "$LAUNCH" != code ]; then
	log "launch: W13's tags $T13; the sight's -run $RUN_SIGHT"
	[ -z "$SW" ] || log "launch: every counted run's -skip $P"
fi
bad=0 sb=0 STEP= CAP=0 RC=0 CUT=0 # bad: a check lacked its lines; sb: the running step's checks without their lines

# backstop <cap minutes> <out file> <command...>: the command under timeout at the cap plus 10 minutes, in timeout's
# own process group, its stdout and stderr in the file; RC is its exit, CUT 1 if the backstop ended it. It is waited
# for in the background, so that a signal to the runner is taken at once and the EXIT trap ends the group.
backstop() {
	local m=$(($1 + 10)) out=$2 t0
	shift 2
	t0=$(date +%s)
	timeout -k 1m "${m}m" "$@" >"$out" 2>&1 </dev/null &
	KID=$!
	wait "$KID"
	RC=$?
	KID=
	CUT=0
	if [ $RC -eq 124 ] || { [ $RC -eq 137 ] && [ $(($(date +%s) - t0)) -ge $((m * 60)) ]; }; then CUT=1; fi
}
# grun <check> <cap minutes> <command...>: one run of a check, its output in <check>.txt, its reach file
# reach/<check>.txt with / written -
grun() {
	local c=$1
	CAP=$2
	shift 2
	backstop "$CAP" "$O/$c.txt" env TF_W16_REACH="$O/reach/${c//\//-}.txt" "$@"
}
# keyed <check> <output> <pattern>: the check's one keyed line, the first that holds of CUT (the backstop ended the run,
# or go test's -timeout panicked), A PACKAGE DID NOT BUILD, NO LINES (the run lacks its pattern) and done
keyed() {
	if [ "$CUT" = 1 ]; then
		log "$STEP: $1: the backstop ended the run at $((CAP + 10))m"
		log "$1: CUT (${CAP}m)"
		sb=$((sb + 1))
	elif grep -q 'panic: test timed out after' "$2"; then
		log "$STEP: $1: go test's -timeout panicked"
		log "$1: CUT (${CAP}m)"
		sb=$((sb + 1))
	elif grep -qE '^FAIL[[:space:]].*\[(build|setup) failed\]' "$2"; then
		log "$1: A PACKAGE DID NOT BUILD"
		sb=$((sb + 1))
	elif ! grep -qE -- "$3" "$2"; then
		log "$1: NO LINES ($3)"
		sb=$((sb + 1))
	else
		log "$1: done"
	fi
}
# lines <check> <pattern> [<output>]: the run's short status lines into progress.txt (not the probe's long lines), then
# the check's keyed line: a run counts only with its expected lines
lines() {
	local f=${3:-$O/$1.txt}
	grep -E '^--- |^(ok|FAIL|panic)|^fatal error: |^signal: |^\*\*\* Test killed|WARNING: DATA RACE|W15 done:|^W16 reach: .* end=1 ' "$f" |
		grep -vE 'W1[25] run:|W15 audit:|W15 split:|W15 win:|W15 case |W15 sight [a-z]|W15 code:' | sed 's/^ *//' | cut -c1-300 | head -300 >>"$O/progress.txt"
	keyed "$1" "$f" "$2"
}
# stepdone <step>: the step's line, and whether every check of it had its lines
stepdone() {
	if [ $sb -eq 0 ]; then
		log "$1: step done"
	else
		log "$1: step NOT DONE: $sb checks without their lines"
		bad=1
	fi
	sb=0
}
# isown <check>: every test of the check is the switch's own: it is not run
isown() {
	case "$SW:$1" in
	w4c:pushonce | w4c:pushonce-race | w4d:pushonce | w4d:pushonce-race) return 0 ;;
	placed:w13/race | placed:w13/race-race | placed:w13/w11) return 0 ;;
	esac
	return 1
}
# reachof <run output> <reach file> <lines before the run>: the switch's count in the run's own reach: its end line in
# its output or, for a run that died, the last line its pid (from its W16 start line) appended to the reach file
# after the lines that were there before it began (other processes share the file, and pids recur); 0 if none
reachof() {
	local l pid
	l=$(grep -E '^W16 reach: pid=[0-9]+ end=1 ' "$1" | tail -1)
	if [ -z "$l" ]; then
		pid=$(grep -m1 -oE '^W16 start: pid=[0-9]+' "$1" | cut -d= -f2)
		[ -z "$pid" ] || l=$(tail -n "+$(($3 + 1))" "$2" 2>/dev/null | grep -E "^W16 reach: pid=$pid " | tail -1)
	fi
	l=$(printf '%s\n' "$l" | grep -oE " $SW=[0-9]+" | cut -d= -f2)
	echo "${l:-0}"
}

cd "$L/go" || exit 2

# --- code: vet, the refused combinations and the compiled code ------------------------------------------------------
if want code; then
	STEP=code
	log "code: vet, the refused tag combinations and the compiled code; the dumps in $D"
	V=$O/vet.txt vbad=0 gbad=0
	f=$(gofmt -l . 2>&1 | paste -sd' ' -)
	if [ -z "$f" ]; then echo "W16 gofmt: clean" >"$V"; else echo "W16 gofmt: $f" >"$V"; vbad=1; fi
	sets="tfpush tfdrip tfdrip,tfregrow tfdrip,tfpush tfdrip,tfpush,tfregrow"
	for t in tfdrip tfdrip,tfregrow; do sets="$sets $t,w16 $t,tfpush,w16"; done
	for s in $REGROWSW; do sets="$sets tfdrip,tfregrow,w16,w16$s tfdrip,tfpush,tfregrow,w16,w16$s"; done
	for s in $DRIPSW; do sets="$sets tfdrip,w16,w16$s tfdrip,tfpush,w16,w16$s"; done
	nv=0 nc=0
	for t in "" $sets; do
		go vet ${t:+-tags=$t} ./... >"$W/vet.out" 2>&1
		rc=$?
		nv=$((nv + 1))
		echo "W16 vet: tags=[$t] exit=$rc" >>"$V"
		if [ $rc -eq 0 ]; then nc=$((nc + 1)); else sed 's/^/    /' "$W/vet.out" | head -20 >>"$V"; vbad=1; fi
	done
	# refused <tags> <the one message>: go vet . fails with that message alone (continuation lines, which begin with
	# white space, are not messages)
	nr=0 na=0
	refused() {
		local out rc errs ok
		out=$(go vet -tags="$1" . 2>&1)
		rc=$?
		errs=$(printf '%s\n' "$out" | grep -E '^[^[:space:]].*\.go:[0-9]+:[0-9]+: ' | sed -E 's/^.*\.go:[0-9]+:[0-9]+: //' | sort -u | paste -sd';' - | sed 's/;/; /g')
		nr=$((nr + 1))
		if [ $rc -ne 0 ] && [ "$errs" = "$2" ]; then
			ok="as wanted"
			na=$((na + 1))
		else
			ok="NOT AS WANTED"
			vbad=1
		fi
		echo "W16 refusal: tags=[$1] exit=$rc messages=[$errs] want=[$2] $ok" >>"$V"
	}
	refused tfregrow "undefined: tfregrow_needs_tfdrip"
	refused tfdrip,tfregrow,w16,w16bump,w16snap "w16Off redeclared in this block"
	refused tfdrip,tfregrow,w16bump "undefined: w16_switch_needs_w16"
	refused w16,w16w4c "undefined: w16_switch_needs_tfdrip"
	refused tfdrip,w16,w16bump "undefined: w16_switch_needs_tfregrow"
	refused tfdrip,tfregrow,w16,w16kill "undefined: w16_switch_runs_under_tfdrip_alone"
	log "code: $(head -1 "$V"); go vet: $nc of $nv tag sets exit 0; $na of $nr refused combinations as wanted"
	log "vet: done"
	# the trees: fe3dced's go/ (git archive into the dumps' directory, a scratch clone's cleared first) and the head's
	# (the clone's go/, its commit)
	FAILED=
	{ { [ -z "$scratch" ] || rm -rf "$D"; } && mkdir -p "$D/base" && git -C "$L" archive $B go | tar -x -C "$D/base"; } ||
		log "code: no tree of $B in $D/base: its builds fail"
	dirof() { case $1 in base) echo "$D/base/go" ;; head) echo "$L/go" ;; esac; }
	tagsof() {
		case $1 in
		default) echo ;; tfdrip) echo tfdrip ;; tfregrow) echo tfdrip,tfregrow ;;
		tfdrip-w16) echo tfdrip,w16 ;; tfregrow-w16) echo tfdrip,tfregrow,w16 ;;
		esac
	}
	# cbuild <tree> <arch> <build>: -m=2 and -S outputs in the dumps, from a fresh GOCACHE; FAILED names the builds that
	# failed
	cbuild() {
		local tree=$1 arch=$2 b=$3 tg gc rc1 rc2
		tg=$(tagsof "$b")
		gc=$(mktemp -d) || { log "code: no scratch cache for $tree $arch $b"; FAILED="$FAILED $tree-$arch-$b"; return; }
		(cd "$(dirof "$tree")" && GOCACHE=$gc GOARCH=$arch GOAMD64=v1 go build -gcflags=-m=2 ${tg:+-tags=$tg} . 2>"$D/m2-$tree-$arch-$b.txt" >/dev/null)
		rc1=$?
		(cd "$(dirof "$tree")" && GOCACHE=$gc GOARCH=$arch GOAMD64=v1 go build -gcflags=-S ${tg:+-tags=$tg} . 2>"$D/s-$tree-$arch-$b.txt" >/dev/null)
		rc2=$?
		rm -rf "$gc"
		log "code: go build $tree $arch $b: -m=2 exit $rc1, -S exit $rc2"
		{ [ $rc1 -eq 0 ] && [ $rc2 -eq 0 ]; } || FAILED="$FAILED $tree-$arch-$b"
	}
	# compare <label> <base tree> <base build> <head tree> <head build> <arch>: lab/w15-code.py's line and its exit in
	# code-<label>.txt
	compare() {
		local label=$1 bt=$2 bb=$3 ht=$4 hb=$5 arch=$6 c=code-$1 rc
		case " $FAILED " in
		*" $bt-$arch-$bb "* | *" $ht-$arch-$hb "*)
			log "$c: A PACKAGE DID NOT BUILD"
			sb=$((sb + 1))
			return
			;;
		esac
		python3 -I "$L/lab/w15-code.py" --base-src "$(dirof "$bt")" --base-m2 "$D/m2-$bt-$arch-$bb.txt" --base-s "$D/s-$bt-$arch-$bb.txt" \
			--head-src "$(dirof "$ht")" --head-m2 "$D/m2-$ht-$arch-$hb.txt" --head-s "$D/s-$ht-$arch-$hb.txt" --label "$label" >"$O/$c.txt" 2>&1
		rc=$?
		echo "exit=$rc" >>"$O/$c.txt"
		log "code: $(grep -h '^W15 code:' "$O/$c.txt" | cut -c1-200) exit=$rc"
		if grep -q '^W15 code: ' "$O/$c.txt"; then log "$c: done"; else log "$c: NO LINES (^W15 code: )"; sb=$((sb + 1)); fi
		case $label in gate-*) [ $rc -eq 0 ] || { log "code: $c: the gate's exit is $rc, not 0"; gbad=1; } ;; esac
	}
	for arch in amd64 arm64; do
		for b in default tfdrip tfregrow; do
			cbuild base $arch $b
			cbuild head $arch $b
			compare "gate-$arch-$b" base $b head $b $arch
		done
		for b in tfdrip tfregrow; do
			cbuild head $arch "$b-w16"
			compare "control-$arch-$b" head $b head "$b-w16" $arch
		done
	done
	stepdone code
	[ $vbad -eq 0 ] || { log "code: gofmt, a vet set or a refusal is not as it must be (vet.txt)"; bad=1; }
	[ $gbad -eq 0 ] || { log "code: a gate's exit is not 0"; bad=1; }
fi

# --- sight: the switch's own tests alone, with the switch; a control's, every switch's of its build ----------------
if want sight; then
	STEP=sight
	log "sight: -run $RUN_SIGHT, tags $BT, TF_EXP=1 TF_DRIP_ROUNDS=20000 TF_DRIP_RACE_ROUNDS=200000 TF_DRIP_FRESH_ROUNDS=200000"
	grun sight 30 TF_EXP=1 TF_DRIP_ROUNDS=20000 TF_DRIP_RACE_ROUNDS=200000 TF_DRIP_FRESH_ROUNDS=200000 go test -tags "$BT" -count=1 -run "$RUN_SIGHT" -v -timeout 30m .
	if [ -n "$SW" ]; then wn="the switch's own tests are wanted to fail"; else wn="the own tests of the build are wanted to pass"; fi
	log "sight: go test exit $RC ($wn)"
	lines sight '^(ok|FAIL)[[:space:]]'
	stepdone sight
elif [ "$LAUNCH" != code ]; then
	log "sight: step not run (W16_STEPS)"
fi

# --- equal: exact, the digest, robust and conformance ---------------------------------------------------------------
if want equal; then
	STEP=equal
	log "equal: tags $BT"
	if [ -n "${W16_RUN_EXACT:-}" ]; then
		CAP=30
		backstop 30 "$O/exact.txt" go test -tags "$BT" -count=1 -run "$W16_RUN_EXACT" "${SKIP[@]}" -v -timeout 30m .
		log "equal: exact (go test -run $W16_RUN_EXACT in place of tfbench): exit $RC"
		keyed exact "$O/exact.txt" '^(ok|FAIL)[[:space:]]'
	else
		CAP=30
		backstop 30 "$O/exact.txt" go run -tags "$BT" ./cmd/tfbench -exact
		log "equal: exact: go run exit $RC; $(wc -l <"$O/exact.txt") lines"
		keyed exact "$O/exact.txt" '^memory capacity='
	fi
	# the digest's file keeps its cell lines alone, as W15's; its whole output is read for its keyed line
	grun digest 60 TF_EXP=1 go test -tags "$BT" -count=1 -run "$RUN_DIGEST" "${SKIP[@]}" -v -timeout 60m .
	mv "$O/digest.txt" "$W/digest.txt"
	grep '^cell ' "$W/digest.txt" >"$O/digest.txt"
	log "equal: digest: go test exit $RC; $(wc -l <"$O/digest.txt") cell lines"
	lines digest '^cell ' "$W/digest.txt"
	grun robust 60 TF_EXP=1 TF_SW_WORKLOADS=periodic,sustained go test -tags "$BT" -count=1 -run "$RUN_ROBUST" "${SKIP[@]}" -v -timeout 60m .
	log "equal: robust: go test exit $RC"
	lines robust 'workload (periodic|sustained): '
	grun conf 30 go test -tags "$BT" -count=1 -run "$RUN_CONF" "${SKIP[@]}" -v -timeout 30m .
	log "equal: conf: go test exit $RC"
	lines conf '--- (PASS|FAIL): TestConformance'
	stepdone equal
elif [ "$LAUNCH" != code ]; then
	log "equal: step not run (W16_STEPS)"
fi

# --- correct: the suites, the races, TestDripPushOnce, TestBackgroundConcurrentCounts, the soak and the fuzzer ----
if want correct; then
	STEP=correct
	log "correct: tags $BT"
	for m in plain TF_CT=1 TF_BG=1 TF_NOCAS2=1; do
		e=()
		[ $m = plain ] || e=("$m")
		grun "unit-$m" 60 "${e[@]}" go test -tags "$BT" -short -count=1 "${UNIT_RUN[@]}" "${SKIP[@]}" -timeout 60m ./...
		log "correct: unit-$m: go test exit $RC; $(grep -cE '^--- FAIL' "$O/unit-$m.txt") failing: $(grep -E '^--- FAIL' "$O/unit-$m.txt" | awk '{print $3}' | tr '\n' ' ')"
		lines "unit-$m" '^(ok|FAIL)[[:space:]]'
	done
	grun races 30 go test -tags "$BT" -count=1 -run "$RUN_RACES" "${SKIP[@]}" -v -timeout 30m .
	log "correct: races: go test exit $RC"
	lines races '^(ok|FAIL)[[:space:]]'
	race grun races-race 60 go test -race -tags "$BT" -count=1 -run "$RUN_RACES" "${SKIP[@]}" -v -timeout 60m .
	log "correct: races-race: go test exit $RC"
	lines races-race '^(ok|FAIL)[[:space:]]'
	if isown pushonce; then
		log "pushonce: own"
	else
		grun pushonce 30 TF_DRIP_ROUNDS=5000 go test -tags "$BT" -count=1 -run "$RUN_PUSHONCE" "${SKIP[@]}" -v -timeout 30m .
		log "correct: pushonce, 5000 rounds: go test exit $RC; $(grep -m1 -E 'logs hold' "$O/pushonce.txt" | sed 's/^ *//')"
		lines pushonce 'logs hold'
	fi
	if isown pushonce-race; then
		log "pushonce-race: own"
	else
		race grun pushonce-race 60 TF_DRIP_ROUNDS=500 go test -race -tags "$BT" -count=1 -run "$RUN_PUSHONCE" "${SKIP[@]}" -v -timeout 60m .
		log "correct: pushonce-race, 500 rounds: go test exit $RC; $(grep -m1 -E 'logs hold' "$O/pushonce-race.txt" | sed 's/^ *//')"
		lines pushonce-race 'logs hold'
	fi
	# bgcrun <check> <runs> <race 0|1>: TestBackgroundConcurrentCounts over a test binary, one run at a time, as
	# lab/w4e.sh does, each under the backstop at its cap of 30m; <check>.txt holds W15's line "W15 bgc: runs=<n>
	# fails=<k>" (a build that failed leaves its output), and where the loop stopped "W16 bgc: stopped at run <i>: reach
	# <n>"; a failing run's output is kept as <check>-fail-<i>.txt. In a switch launch the loop stops at a failing run
	# that is not cut and whose own reach for the switch is above 0. A cut run never stops it alone; three cut runs in a
	# row do, in any launch, the check keyed CUT (a run cut or hung is the probe's fault and is not read, so further runs,
	# 30 minutes each, would buy nothing judged). <check>.txt also holds "W16 bgc: cuts=<c> runs=[<i> ...]".
	bgcrun() {
		local c=$1 n=$2 rc=0 fails=0 cuts=0 crow=0 cutruns= i=0 k r=0 stop= rf=$O/reach/$1.txt
		if [ "$3" = 1 ]; then
			race go test -race -tags "$BT" -c -o "$W/bgc.test" . >"$W/bgc-build.txt" 2>&1 || rc=$?
		else
			go test -tags "$BT" -c -o "$W/bgc.test" . >"$W/bgc-build.txt" 2>&1 || rc=$?
		fi
		if [ $rc -ne 0 ]; then
			cp "$W/bgc-build.txt" "$O/$c.txt"
			log "correct: $c: the test binary did not build (exit $rc)"
			log "$c: A PACKAGE DID NOT BUILD"
			sb=$((sb + 1))
			return
		fi
		CAP=30
		while [ $i -lt "$n" ]; do
			i=$((i + 1))
			k=0
			[ ! -f "$rf" ] || k=$(wc -l <"$rf")
			TF_W16_REACH=$rf backstop 30 "$W/bgc.out" "$W/bgc.test" -test.run "$RUN_BGC" "${TSKIP[@]}" -test.count=1 -test.timeout 30m
			[ $RC -eq 0 ] && grep -q '^PASS' "$W/bgc.out" && { crow=0; continue; }
			fails=$((fails + 1))
			cp "$W/bgc.out" "$O/$c-fail-$i.txt"
			if [ $CUT = 1 ] || grep -q 'panic: test timed out after' "$W/bgc.out"; then
				cuts=$((cuts + 1))
				crow=$((crow + 1))
				cutruns="$cutruns${cutruns:+ }$i"
				if [ $CUT = 1 ]; then
					log "correct: $c: run $i: the backstop ended it at 40m"
				else
					log "correct: $c: run $i: its -test.timeout panicked"
				fi
				if [ $crow -ge 3 ]; then
					log "correct: $c: three runs cut in a row: the loop stops"
					break
				fi
				continue
			fi
			crow=0
			[ -n "$SW" ] || continue
			r=$(reachof "$W/bgc.out" "$rf" "$k")
			if [ "$r" -gt 0 ]; then
				stop=$i
				break
			fi
			log "correct: $c: run $i failed with reach 0"
		done
		echo "W15 bgc: runs=$i fails=$fails" >"$O/$c.txt"
		echo "W16 bgc: cuts=$cuts runs=[$cutruns]" >>"$O/$c.txt"
		log "$c: runs=$i fails=$fails"
		if [ -n "$stop" ]; then
			echo "W16 bgc: stopped at run $stop: reach $r" >>"$O/$c.txt"
			log "$c: stopped at run $stop: reach $r"
		fi
		if [ $cuts -gt 0 ]; then
			log "$c: CUT (30m)"
			sb=$((sb + 1))
		else
			log "$c: done"
		fi
		rm -f "$W/bgc.test" "$W/bgc.out"
	}
	bgcrun bgc 200 0
	bgcrun bgc-race 20 1
	race grun soak-race 30 TF_STRESS=5m go test -race -tags "$BT" -count=1 -run "$RUN_SOAK" "${SKIP[@]}" -v -timeout 30m .
	log "correct: soak-race: go test exit $RC; $(tail -1 "$O/soak-race.txt")"
	lines soak-race '^(ok|FAIL)[[:space:]]'
	race grun cfuzz-race 30 TF_CFUZZ=5m "${STOPENV[@]}" go test -race -tags "$BT" -count=1 -run "$RUN_CFUZZ" "${SKIP[@]}" -v -timeout 30m .
	log "correct: cfuzz-race${SW:+ (TF_CFUZZ_STOP=1)}: go test exit $RC; $(tail -1 "$O/cfuzz-race.txt")"
	lines cfuzz-race '^(ok|FAIL)[[:space:]]'
	stepdone correct
elif [ "$LAUNCH" != code ]; then
	log "correct: step not run (W16_STEPS)"
fi

# --- w13: W13's checks, with tfpush (lab/w13.sh's steps 2 to 4, as lab/w15.sh's step 4 has them) ------------------
if want w13; then
	STEP=w13
	ROUNDS=200000 RACE_ROUNDS=20000 W7_ROUNDS=20000 FUZZ=60m CAUGHT=
	log "w13: tags $T13"
	grun w13/legs 30 go test -tags "$T13" -count=1 -run "$RUN_LEGS" "${SKIP[@]}" -v -timeout 30m .
	log "w13: w13/legs: go test exit $RC"
	lines w13/legs 'W13 (leg|path) '
	race grun w13/legs-race 30 go test -race -tags "$T13" -count=1 -run "$RUN_LEGS" "${SKIP[@]}" -v -timeout 30m .
	log "w13: w13/legs-race: go test exit $RC"
	lines w13/legs-race 'W13 (leg|path) '
	if isown w13/race; then
		log "w13/race: own"
	else
		grun w13/race 30 TF_DRIP_FRESH_ROUNDS=$ROUNDS go test -tags "$T13" -count=1 -run "$RUN_W13RACE" "${SKIP[@]}" -v -timeout 30m .
		log "w13: w13/race, $ROUNDS rounds: go test exit $RC"
		lines w13/race 'W13 race: '
	fi
	if isown w13/race-race; then
		log "w13/race-race: own"
	else
		race grun w13/race-race 30 TF_DRIP_FRESH_ROUNDS=$RACE_ROUNDS go test -race -tags "$T13" -count=1 -run "$RUN_W13RACE" "${SKIP[@]}" -v -timeout 30m .
		log "w13: w13/race-race, $RACE_ROUNDS rounds: go test exit $RC"
		lines w13/race-race 'W13 race: '
	fi
	if isown w13/w11; then
		log "w13/w11: own"
	else
		grun w13/w11 30 go test -tags "$T13" -count=1 -run "$RUN_W11" "${SKIP[@]}" -v -timeout 30m .
		log "w13: w13/w11: go test exit $RC"
		lines w13/w11 'W11 '
	fi
	log "w13: W7's scenario, Background, spread, $W7_ROUNDS rounds"
	grun w13/w7 30 TF_EXP=1 TF_DRIP_MODES=bg TF_DRIP_SHAPES=spread TF_DRIP_ROUNDS=$W7_ROUNDS go test -tags "$T13" -count=1 -run "$RUN_W7" "${SKIP[@]}" -v -timeout 30m .
	log "w13: w13/w7: go test exit $RC"
	lines w13/w7 'W13 .*push counts: '
	# fuzz <leg> [env...]: the fuzzer for FUZZ, one leg; in a switch launch with TF_CFUZZ_STOP=1, and not run after an
	# earlier leg failed, not cut, with its reach above 0
	fuzz() {
		local c=w13/$1 r
		shift
		if [ -n "$CAUGHT" ]; then
			log "$c: skipped: caught by $CAUGHT"
			return
		fi
		grun "$c" 90 TF_CFUZZ=$FUZZ "${STOPENV[@]}" "$@" go test -tags "$T13" -count=1 -run "$RUN_FUZZER" "${SKIP[@]}" -v -timeout 90m .
		log "w13: $c: go test exit $RC"
		grep -E 'cases from seed|^(ok|FAIL|panic)|WARNING: DATA RACE|--- (PASS|FAIL|SKIP)|^W16 reach: .* end=1 ' "$O/$c.txt" | sed 's/^ *//' | cut -c1-300 | head -100 >>"$O/progress.txt"
		keyed "$c" "$O/$c.txt" 'W13: push counts: '
		if [ -n "$SW" ] && [ $RC -ne 0 ] && [ $CUT = 0 ] &&
			! grep -qE 'panic: test timed out after|^FAIL[[:space:]].*\[(build|setup) failed\]' "$O/$c.txt"; then
			r=$(reachof "$O/$c.txt" "$O/reach/${c//\//-}.txt" 0)
			if [ "$r" -gt 0 ]; then
				CAUGHT=$c
				log "w13: $c failed with reach $r: the later legs are not run"
			else
				log "w13: $c failed with reach 0"
			fi
		fi
	}
	log "w13: the fuzzer, $FUZZ each${SW:+, TF_CFUZZ_STOP=1}"
	fuzz cfuzz
	fuzz cfuzz-straggle TF_CFUZZ_STRAGGLE=1
	fuzz cfuzz-tags TF_CFUZZ_TAGS=8
	stepdone w13
elif [ "$LAUNCH" != code ]; then
	log "w13: step not run (W16_STEPS)"
fi

# --- probe: leg A, leg B, its -race run and its shared keys under TF_NOCAS2=1 ---------------------------------------
if want probe; then
	STEP=probe
	log "probe: tags $BT"
	# leg A: its per-query files in Q/<launch> (the test needs the directory and the head), removed after the run
	QL=$Q/$LAUNCH
	rm -rf "$QL"
	grun a 120 TF_EXP=1 TF_W15_LEG=a TF_W15_Q="$QL" TF_W15_HEAD="$H40" go test -tags "$BT" -count=1 -run "$RUN_PROBE" "${SKIP[@]}" -v -timeout 120m .
	log "probe: a: go test exit $RC; $(grep -c 'W12 run:' "$O/a.txt") W12 lines, $(grep -c 'W15 run:' "$O/a.txt") W15 lines"
	rm -rf "$QL"
	QL=
	lines a 'W15 done: '
	# leg B: (9,9), the nine delays, three modes, three repeats
	grun b 90 TF_EXP=1 TF_W15_LEG=b TF_W15_SEEDS=9,9 'TF_W15_MODES=plain;bg;ct' TF_W15_REPEATS=3 go test -tags "$BT" -count=1 -run "$RUN_PROBE" "${SKIP[@]}" -v -timeout 90m .
	log "probe: b: go test exit $RC; $(grep -c 'W12 run:' "$O/b.txt") W12 lines, $(grep -c 'W15 audit:' "$O/b.txt") audits"
	lines b 'W15 done: '
	# its shared keys under -race at jitter:1000, plain, once
	race grun brace 30 TF_EXP=1 TF_W15_LEG=bshared TF_W15_SEEDS=9,9 TF_W15_DELAYS=jitter:1000 TF_W15_MODES=plain TF_W15_REPEATS=1 go test -race -tags "$BT" -count=1 -run "$RUN_PROBE" "${SKIP[@]}" -v -timeout 30m .
	log "probe: brace: go test exit $RC; $(grep -c 'W12 run:' "$O/brace.txt") W12 lines, $(grep -c 'W15 audit:' "$O/brace.txt") audits"
	lines brace 'W15 done: '
	# its shared keys under TF_NOCAS2=1: the nine delays, plain and bg, three repeats
	grun bnocas2 60 TF_EXP=1 TF_NOCAS2=1 TF_W15_LEG=bshared TF_W15_SEEDS=9,9 'TF_W15_MODES=plain;bg' TF_W15_REPEATS=3 go test -tags "$BT" -count=1 -run "$RUN_PROBE" "${SKIP[@]}" -v -timeout 60m .
	log "probe: bnocas2: go test exit $RC; $(grep -c 'W12 run:' "$O/bnocas2.txt") W12 lines, $(grep -c 'W15 audit:' "$O/bnocas2.txt") audits"
	lines bnocas2 'W15 done: '
	stepdone probe
elif [ "$LAUNCH" != code ]; then
	log "probe: step not run (W16_STEPS)"
fi
log "W16 $LAUNCH: exit $bad"
exit $bad
