#!/bin/bash
# lab/sw W15's reading (SW-RESULTS.md): outputs in lab/w15/ (cleared). The head is W15's commit: the mend of dead drip
# logs under the tag tfregrow, built only with tfdrip. e46c0d6 is its base, 073d7da the base of W12's three test files
# it reuses and b9dd783 that of swsplit_test.go. W13's commands for the head are copied into step 4; lab/w13.sh is not
# rerun. The per-query files go to $Q (~/lab-sw-out/w15-q), never under lab/. Every test run is -count=1, with -v unless
# named otherwise, and stdout and stderr in one file. Builds: default (no tag), tfdrip, tfregrow (-tags tfdrip,tfregrow).
#  0 the base and the compiled code: base.txt (the library's files that differ from e46c0d6's, W12's and swsplit's test
#    files, the commit); go vet in the tag sets and vet-tfregrow.txt (go vet -tags tfregrow . must fail with its one
#    message); the compiled code of four trees, each built with a fresh GOCACHE, GOTOOLCHAIN=local, CGO_ENABLED=0,
#    GOARCH=amd64 GOAMD64=v1 and again GOARCH=arm64: go build -gcflags=-m=2 and -gcflags=-S, kept in code/. The trees
#    are e46c0d6's (base), the head (head), e46c0d6's with a comment line inside touch and inside bump (shift) and the
#    head with touch.go's ref guard rewritten with !regrowOn last (guard). lab/w15-code.py compares them, one line in
#    code-<label>.txt and then exit=<n>: gate-<arch>-<default|tfdrip> (base against head), shift-amd64-<default|tfdrip>
#    (base against shift), mend-<arch> (the head's tfdrip against its tfregrow), guard-amd64-tfdrip (the head against
#    guard, under tfdrip);
#  1 the sights: sight-e46.txt (drip_regrow_test.go and its stub on a worktree of e46c0d6, tfdrip), sight-head-tfdrip.txt
#    and sight-head-tfregrow.txt, switch-<site>.txt (a worktree of the head with lab/w15-cut.patch, one TF_W15_OFF
#    switch at a time: bump, unpoint, promote, miss, snap), probe-sight-<build>.txt (three builds);
#  2 equality: exact-<build>.txt and digest-<build>.txt against the expected files, W4e's exact-drip.txt and tfdrip's
#    (progress.txt's 2a to 2e lines), robust-<tfdrip|tfregrow>.txt (periodic and sustained workloads) and
#    conf-<tfdrip|tfregrow>.txt (TestConformance);
#  3 correctness, tfdrip and tfdrip,tfregrow: unit-<build>-<mode>.txt (go test -short ./... in four modes); under
#    tfdrip,tfregrow: races.txt and races-race.txt, pushonce.txt (5000 rounds) and pushonce-race.txt (500), bgc.txt and
#    bgc-race.txt (TestBackgroundConcurrentCounts, 200 runs and 20 under -race; a failing run's output as
#    bgc-fail-<i>.txt or bgc-race-fail-<i>.txt), soak-race.txt (5m) and cfuzz-race.txt (5m);
#  4 W13's head runs, tags tfdrip,tfpush,tfregrow, in w13/: legs-head.txt, legs-head-race.txt, race-head.txt (200,000
#    rounds), race-head-race.txt (20,000), w11-head.txt, w7-head.txt (Background, spread, 20,000 rounds) and the
#    fuzzer's three head legs, 60 minutes each: cfuzz-head.txt, cfuzz-head-straggle.txt (TF_CFUZZ_STRAGGLE=1) and
#    cfuzz-head-tags.txt (TF_CFUZZ_TAGS=8);
#  5 the probe: leg A in three builds (a-<build>.txt), the join (join.txt), leg B in both drip builds (b-<build>.txt:
#    (9,9), nine delays, plain;bg;ct, three repeats), its -race run (brace-<build>.txt: shared keys, jitter:1000, plain,
#    one repeat) and its shared keys under TF_NOCAS2=1 (bnocas2-<build>.txt: nine delays, plain;bg, three repeats);
#  6 lab/w15.py on lab/w15 and lab/w12 (clauses.txt).
# progress.txt is the log: "[hh:mm:ss] <step>: <text>", the keyed lines 2a to 2e that lab/w15.py reads, a line
# "<n>: done" for every step that ran with all its lines, and last "W15: exit <n>". The reading judges the files, not
# exit codes. A run counts only with its expected lines (the step's "lines" calls): a step without them logs how many
# runs lack them instead of "<n>: done". Exits 0 if every step has its done line and the joiner exits 0; 1 if a step
# lacks it or the joiner exits other than 0 (clause 6's exit is folded in); 2 if the script cannot start (nothing has been
# cleared or run then). The timeouts, checked against the runs before the rule and W4e's, W12's and W13's times, of
# the capped runs none within a twentieth of its cap (the nearest a digest, 72 s against 60m): 30m for a sight, a
# conformance run or a W13 leg, 60m for a suite, a digest, a robust run, the join or a run under -race, 120m for leg A
# a build; -timeout 0 for leg B (go's 10 minutes is too short: one build's 117 runs took 1,179 s in W12), the soak, the
# fuzzers and W7's scenario.
# Never rerun after the reading: it clears lab/w15/ and the query directory.
# W15_LAB (the clone), W15_Q (the query directory), W15_STEPS (the steps to run, default "0 1 2 3 4 5 6"), W15_DELAYS
# (the probe's delays, space separated, default every delay) and the go test -run patterns W15_RUN_SIGHT, _SWITCH,
# _PSIGHT, _DIGEST, _ROBUST, _UNIT, _CONF, _RACES, _PUSHONCE, _BGC, _SOAK, _CFUZZ, _LEGS, _W13RACE, _W11, _W7, _FUZZER, _PROBE
# and _JOIN are for trying the script on a scratch clone with stand-in tests only: any of them but W15_LAB is refused
# unless W15_LAB names a clone other than ~/lab-sw, which then needs its own W15_Q: a direct child of ~/lab-sw-out named
# dry15*-q (scratch runs use dry15*-q; w15-q is the reading's and is refused there). The real run's Q is ~/lab-sw-out/w15-q.
# W15_RUN_UNIT is the -run pattern of step 3's eight suite runs (go test -short ./...): set, they pass -run with it; unset,
# they run whole. The stand-in trial uses it, so that a scratch trial that includes step 3 does not run the real suites
# before the rule. Steps 0 and 6 have no stand-in: their NOT DONE paths are read from the code.
set -u
[ -n "${HOME:-}" ] || { echo "HOME is not set: stop" >&2; exit 2; }
export LC_ALL=C
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin
export GOTOOLCHAIN=local CGO_ENABLED=0
unset TF_CT TF_BG TF_NOCAS2 TF_EXP TF_DRIP_RACE_ROUNDS TF_DRIP_FRESH_ROUNDS TF_DRIP_ROUNDS TF_DRIP_MODES TF_DRIP_SHAPES
unset TF_STRESS TF_CFUZZ TF_CFUZZ_TAGS TF_STRESS_TAGS TF_CFUZZ_STRAGGLE TF_CFUZZ_SEED TF_CFUZZ_CASE TF_CFUZZ_RUNS
unset TF_SW_WORKLOADS TF_SW_FILTER
for v in $(compgen -e | grep -E '^(TF_|GO(FLAGS|ARCH|OS|AMD64|ARM64|EXPERIMENT|CACHE|MAXPROCS|GC|DEBUG|ROOT|WORK)$)'); do unset "$v"; done

# --- the guards: all of them before anything is cleared or run ---------------------------------------------------
# An override other than W15_LAB, or a name that is none of them, is refused unless W15_LAB names a scratch clone.
for v in $(compgen -e | grep -E '^W15_'); do
	case $v in
	W15_LAB | W15_Q | W15_STEPS | W15_DELAYS | W15_RUN_SIGHT | W15_RUN_SWITCH | W15_RUN_PSIGHT | W15_RUN_DIGEST | W15_RUN_ROBUST | W15_RUN_UNIT) ;;
	W15_RUN_CONF | W15_RUN_RACES | W15_RUN_PUSHONCE | W15_RUN_BGC | W15_RUN_SOAK | W15_RUN_CFUZZ | W15_RUN_LEGS) ;;
	W15_RUN_W13RACE | W15_RUN_W11 | W15_RUN_W7 | W15_RUN_FUZZER | W15_RUN_PROBE | W15_RUN_JOIN) ;;
	*) echo "$v is not an override of this script: stop" >&2; exit 2 ;;
	esac
done
L=$(realpath -m "${W15_LAB:-$HOME/lab-sw}") && REALL=$(realpath -m "$HOME/lab-sw") && SO=$(realpath -m "$HOME/lab-sw-out") ||
	{ echo "cannot resolve the clone or lab-sw-out: stop" >&2; exit 2; }
scratch=
{ [ -n "${W15_LAB:-}" ] && [ "$L" != "$REALL" ]; } && scratch=1
if [ -z "$scratch" ] && [ -n "$(compgen -e | grep -E '^W15_' | grep -vx 'W15_LAB')" ]; then
	echo "an override (W15_Q, W15_STEPS, W15_DELAYS or W15_RUN_*) is set without W15_LAB naming a clone other than $REALL: stop" >&2
	exit 2
fi
if [ -n "$scratch" ] && [ -z "${W15_Q:-}" ]; then
	echo "W15_LAB is set without W15_Q: the default query directory is the real run's and would be cleared: stop" >&2
	exit 2
fi
Q=$(realpath -m "${W15_Q:-$HOME/lab-sw-out/w15-q}") ||
	{ echo "cannot resolve the query directory: stop" >&2; exit 2; }
# Q is cleared with rm -rf: a direct child of lab-sw-out, outside the clone (not the clone, not inside it, not a parent
# of it). The real run's is named w15*-q; a scratch clone's dry15*-q, and never the real run's own w15-q, which holds
# the reading's per-query files afterwards.
bad_q=
case "$Q" in "$SO"/?*) ;; *) bad_q="is not under $SO" ;; esac
[ "$(dirname "$Q")" = "$SO" ] || bad_q="is not a direct child of $SO"
if [ -n "$scratch" ]; then
	case "${Q##*/}" in dry15*-q) ;; *) bad_q="is not named dry15*-q (a scratch clone's)" ;; esac
	[ "$Q" != "$SO/w15-q" ] || bad_q="is the real run's query directory"
else
	case "${Q##*/}" in w15*-q) ;; *) bad_q="is not named w15*-q" ;; esac
fi
case "$Q/" in "$L/"*) bad_q="is the clone or inside it" ;; esac
case "$L/" in "$Q/"*) bad_q="is the clone or a parent of it" ;; esac
[ -z "$bad_q" ] || { echo "the query directory $Q $bad_q: stop" >&2; exit 2; }
# the clone is a git work tree's top
top=$(git -C "$L" rev-parse --show-toplevel 2>/dev/null) && [ "$(realpath -m "$top")" = "$L" ] ||
	{ echo "$L is not the top of a git work tree: stop" >&2; exit 2; }
O=$L/lab/w15
B=e46c0d6 # the library's base
R=073d7da # the reused test files' base
S=b9dd783 # swsplit_test.go's base
for r in $B $R $S; do
	git -C "$L" cat-file -e "$r^{commit}" 2>/dev/null || { echo "$r is not a commit here: stop" >&2; exit 2; }
done
# the tree is clean over every W15 file, and each one is committed
git -C "$L" ls-files --error-unmatch lab/w15.sh lab/w15.py lab/w15-code.py lab/w15-cut.patch lab/w15-stub_test.go.txt \
	go/regrow_on.go go/regrow_off.go go/regrow_needs_drip.go go/drip_regrow_test.go go/drip_regrow_cut_test.go \
	go/swregrow_test.go go/swregrow_drip_test.go go/swregrow_nodrip_test.go \
	lab/w12/a-default.txt lab/w12/a-drip.txt lab/w12/b-drip.txt lab/w4e/exact-drip.txt \
	go/verify/expected/exact.txt go/verify/expected/answer-digest.txt >/dev/null 2>&1 ||
	{ echo "a W15 file or one it reads is not committed: commit it first"; exit 2; }
[ -z "$(git -C "$L" status --porcelain -- go 'lab/w15*' SW-RESULTS.md lab/w12 lab/w4e ':(exclude)lab/w15/')" ] ||
	{ echo "the tree differs from the commit over go, lab/w15*, SW-RESULTS.md, lab/w12 or lab/w4e: commit it first"; exit 2; }
committed=yes
H40=$(git -C "$L" rev-parse HEAD) && [[ $H40 =~ ^[0-9a-f]{40}$ ]] || { echo "git rev-parse HEAD failed: stop" >&2; exit 2; }
[ -d "$L/go" ] || { echo "$L/go is not there: stop" >&2; exit 2; }
command -v python3 >/dev/null && command -v go >/dev/null && [ -x "$HOME/bin/zcc" ] ||
	{ echo "python3, go or ~/bin/zcc is missing: stop" >&2; exit 2; }
case "$(go version)" in *" go1.24.7 "*) ;; *) echo "go is not 1.24.7 (GOTOOLCHAIN=local): stop" >&2; exit 2 ;; esac
STEPS=$(echo ${W15_STEPS:-0 1 2 3 4 5 6})
for s in $STEPS; do
	case $s in [0-6]) ;; *) echo "W15_STEPS names $s, not a step from 0 to 6: stop" >&2; exit 2 ;; esac
done
[ -n "$STEPS" ] || { echo "W15_STEPS names no step: stop" >&2; exit 2; }
DELAYS=$(echo ${W15_DELAYS:-} | tr ' ' ';')
RUN_SIGHT=${W15_RUN_SIGHT:-'^TestDripRegrow'} RUN_SWITCH=${W15_RUN_SWITCH:-'^(TestDripRegrow.*|TestSlotUnitRaces)$'}
RUN_PSIGHT=${W15_RUN_PSIGHT:-'^TestShortWindowRegrowSight$'} RUN_DIGEST=${W15_RUN_DIGEST:-'^TestAnswerDigest$'}
RUN_ROBUST=${W15_RUN_ROBUST:-'^TestShortWindowRobust$'} RUN_UNIT=${W15_RUN_UNIT:-} RUN_CONF=${W15_RUN_CONF:-'^TestConformance$'}
RUN_RACES=${W15_RUN_RACES:-'^(TestSlotUnitRaces|TestDripRegrowRace|TestDripRegrowMoved|TestDripRegrowRecall|TestDripRegrowRead)$'}
RUN_PUSHONCE=${W15_RUN_PUSHONCE:-'^TestDripPushOnce$'} RUN_BGC=${W15_RUN_BGC:-'^TestBackgroundConcurrentCounts$'}
RUN_SOAK=${W15_RUN_SOAK:-'^TestStressSoak$'} RUN_CFUZZ=${W15_RUN_CFUZZ:-'^TestFuzzConcurrent$'}
RUN_LEGS=${W15_RUN_LEGS:-'^(TestDripHotRestoreFresh|TestPushPaths|TestPushNames)$'} RUN_W13RACE=${W15_RUN_W13RACE:-'^TestDripHotFreshRace$'}
RUN_W11=${W15_RUN_W11:-'^TestDripHotRestore(Legs|PushOnce)$'} RUN_W7=${W15_RUN_W7:-'^TestDripConcurrentCounts$'}
RUN_FUZZER=${W15_RUN_FUZZER:-'^TestFuzzConcurrent$'} RUN_PROBE=${W15_RUN_PROBE:-'^TestShortWindowRegrow$'}
RUN_JOIN=${W15_RUN_JOIN:-'^TestShortWindowRegrowJoin$'}
UNIT_RUN=()
[ -n "$RUN_UNIT" ] && UNIT_RUN=(-run "$RUN_UNIT") # step 3's suites take no -run unless the stand-in trial sets one

# --- nothing is cleared before this line --------------------------------------------------------------------------
W=$(mktemp -d) || { echo "cannot make a scratch directory: stop" >&2; exit 2; }
trap 'for t in "$W"/*; do git -C "$L" worktree remove --force "$t" >/dev/null 2>&1; done; git -C "$L" worktree prune; rm -rf "$W"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
rm -rf "$Q" && mkdir -p "$Q" && rm -rf "$O" && mkdir -p "$O/code" "$O/w13" || { echo "cannot make $Q or $O: stop" >&2; exit 2; }
log() { echo "[$(date +%T)] $*" | tee -a "$O/progress.txt"; }
race() { CGO_ENABLED=1 CC=$HOME/bin/zcc GOFLAGS=-ldflags=-linkmode=external "$@"; }
want() { case " $STEPS " in *" $1 "*) return 0 ;; esac; return 1; }
tagsof() { case $1 in default) echo ;; tfdrip) echo tfdrip ;; tfregrow) echo tfdrip,tfregrow ;; esac; }
# a trial says so in its progress.txt
for v in $(compgen -e | grep -E '^W15_'); do log "0: override $v=${!v}"; done
log "W15: head ${H40:0:7}; $(go version | cut -d' ' -f3); steps [$STEPS]"
bad=0 sb=0 # bad: a step lacked its lines or the joiner failed; sb: the running step's runs without their lines

# lines <file> <name> <pattern>: a run's short status lines into progress.txt (not the probe's long lines), and whether
# the run has its pattern: a run counts only with its expected lines
lines() {
	grep -E '^--- |^(ok|FAIL|panic)|WARNING: DATA RACE|W15 (sight done|done|join done|bgc):' "$1" |
		grep -vE 'W1[25] run:|W15 audit:|W15 split:|W15 win:|W15 case |W15 sight [a-z]|W15 code:' | sed 's/^ *//' | cut -c1-300 | head -300 >>"$O/progress.txt"
	grep -qE -- "$3" "$1" || { log "$2: NO LINES ($3)"; sb=$((sb + 1)); }
	# a package that did not build or set up its tests matches ^FAIL too, and is no run
	if grep -qE '^FAIL[[:space:]].*\[(build|setup) failed\]' "$1"; then log "$2: A PACKAGE DID NOT BUILD"; sb=$((sb + 1)); fi
}
# stepdone <n>: the step's done line, or what it lacked
stepdone() {
	if [ $sb -eq 0 ]; then
		log "$1: done"
	else
		log "$1: NOT DONE: $sb runs or files without their lines"
		bad=1
	fi
	sb=0
}
# wt_add <dir> <rev>, wt_rm <dir>: a detached worktree of the clone, and its removal
wt_add() { git -C "$L" worktree add --detach -q "$1" "$2" >/dev/null 2>&1; }
wt_rm() { git -C "$L" worktree remove --force "$1" >/dev/null 2>&1; git -C "$L" worktree prune; }

cd "$L/go" || exit 2

# --- 0 the base and the compiled code ------------------------------------------------------------------------------
if want 0; then
	log "0: the base and the compiled code"
	lib=$(git -C "$L" diff --name-only $B HEAD -- go ':!go/*_test.go' ':!go/verify') || { log "0: git diff against $B failed"; sb=$((sb + 1)); }
	lib=$(printf '%s\n' "$lib" | sort | paste -sd, -)
	git -C "$L" diff --quiet $R -- go/swlag_test.go go/swinfo_test.go go/velinfo_test.go && w12=equal || w12=differ
	git -C "$L" diff --quiet $S -- go/swsplit_test.go && sw=equal || sw=differ
	echo "W15 base: files=[$lib] w12=$w12 swsplit=$sw committed=$committed head=$H40" >"$O/base.txt"
	log "0: $(cat "$O/base.txt")"
	go vet -tags tfregrow . >"$O/vet-tfregrow.txt" 2>&1
	echo "exit=$?" >>"$O/vet-tfregrow.txt"
	log "0: go vet -tags tfregrow .: $(tail -1 "$O/vet-tfregrow.txt") (a failure with one message is wanted)"
	for tags in "" tfpush tfdrip tfdrip,tfregrow tfdrip,tfpush tfdrip,tfpush,tfregrow; do
		go vet ${tags:+-tags=$tags} ./... >"$W/vet.txt" 2>&1
		rc=$?
		log "0: go vet, tags [$tags]: exit $rc ($(wc -l <"$W/vet.txt") lines)"
		[ $rc -eq 0 ] || { sed 's/^/    /' "$W/vet.txt" | head -20 >>"$O/progress.txt"; sb=$((sb + 1)); }
	done

	# the four trees: base (a worktree of e46c0d6), head (the clone's go/), shift (base with a comment line inside touch
	# and inside bump) and guard (the head with touch.go's ref guard written with !regrowOn last)
	MARK='// a comment line added for the compiled-code sight'
	built=
	if wt_add "$W/base" $B; then
		built="base head"
		mkdir -p "$W/shift" && cp -r "$W/base/go" "$W/shift/go" &&
			awk -v mark="$MARK" '
				/^func \(f \*Filter\) touch\(/ { inf = 1 }
				inf && /^}/ { inf = 0 }
				{ print }
				inf && !done && /^\t\tlast := w0 & tsMask$/ { print "\t\t" mark; done = 1 }' "$W/shift/go/touch.go" >"$W/shift/touch.new" &&
			mv "$W/shift/touch.new" "$W/shift/go/touch.go" &&
			awk -v mark="$MARK" '
				/^func \(f \*Filter\) bump\(/ { inf = 1 }
				inf && /^}/ { inf = 0 }
				{ print }
				inf && !done && /^\t\tref = w0 & tsMask$/ { print "\t\t" mark; done = 1 }' "$W/shift/go/register.go" >"$W/shift/register.new" &&
			mv "$W/shift/register.new" "$W/shift/go/register.go"
		# both lines landed, once each, inside touch's and bump's bodies (touch.go:319 to :358 for touch)
		if [ "$(grep -cF "$MARK" "$W/shift/go/touch.go")" = 1 ] && [ "$(grep -cF "$MARK" "$W/shift/go/register.go")" = 1 ] &&
			awk -v mark="$MARK" '/^func \(f \*Filter\) touch\(/ { inf = 1 } inf && index($0, mark) { ok = 1 } inf && /^}/ { inf = 0 } END { exit !ok }' "$W/shift/go/touch.go" &&
			awk -v mark="$MARK" '/^func \(f \*Filter\) bump\(/ { inf = 1 } inf && index($0, mark) { ok = 1 } inf && /^}/ { inf = 0 } END { exit !ok }' "$W/shift/go/register.go" &&
			n=$(grep -nF "$MARK" "$W/shift/go/touch.go" | cut -d: -f1) && [ "$n" -ge 319 ] && [ "$n" -le 358 ]; then
			built="$built shift"
			log "0: the shifted tree: a comment line at touch.go:$n and at register.go:$(grep -nF "$MARK" "$W/shift/go/register.go" | cut -d: -f1)"
		else
			log "0: the shifted tree: the comment lines did not land in touch and bump"
			sb=$((sb + 1))
		fi
	else
		log "0: no worktree of $B"
		sb=$((sb + 1))
	fi
	OLDG='if dripOn && !regrowOn && ref > now && f.unitOf(ref) > nu {'
	NEWG='if dripOn && ref > now && f.unitOf(ref) > nu && !regrowOn {'
	if mkdir -p "$W/guard" && cp -r "$L/go" "$W/guard/go" &&
		sed -i 's/if dripOn && !regrowOn && ref > now && f.unitOf(ref) > nu {/if dripOn \&\& ref > now \&\& f.unitOf(ref) > nu \&\& !regrowOn {/' "$W/guard/go/touch.go" &&
		[ "$(grep -cF "$NEWG" "$W/guard/go/touch.go")" = 1 ] && [ "$(grep -cF "$OLDG" "$W/guard/go/touch.go")" = 0 ]; then
		built="$built guard"
		log "0: the guard tree: touch.go:$(grep -nF "$NEWG" "$W/guard/go/touch.go" | cut -d: -f1) reads: $NEWG"
	else
		log "0: the guard tree: touch.go's condition was not rewritten"
		sb=$((sb + 1))
	fi
	dirof() { case $1 in base) echo "$W/base/go" ;; head) echo "$L/go" ;; shift) echo "$W/shift/go" ;; guard) echo "$W/guard/go" ;; esac; }
	# cbuild <tree> <arch> <build>: -m=2 and -S outputs in code/, from a fresh GOCACHE
	cbuild() {
		local tree=$1 arch=$2 b=$3 tg gc rc1 rc2
		tg=$(tagsof "$b")
		gc=$(mktemp -d) || { log "0: no scratch cache"; sb=$((sb + 1)); return; }
		(cd "$(dirof "$tree")" && GOCACHE=$gc GOARCH=$arch GOAMD64=v1 go build -gcflags=-m=2 ${tg:+-tags=$tg} . 2>"$O/code/m2-$tree-$arch-$b.txt" >/dev/null)
		rc1=$?
		(cd "$(dirof "$tree")" && GOCACHE=$gc GOARCH=$arch GOAMD64=v1 go build -gcflags=-S ${tg:+-tags=$tg} . 2>"$O/code/s-$tree-$arch-$b.txt" >/dev/null)
		rc2=$?
		rm -rf "$gc"
		log "0: go build $tree $arch $b: -m=2 exit $rc1, -S exit $rc2"
		{ [ $rc1 -eq 0 ] && [ $rc2 -eq 0 ]; } || sb=$((sb + 1))
	}
	# code <label> <base tree> <base build> <head tree> <head build> <arch>: lab/w15-code.py's line and its exit
	code() {
		local label=$1 bt=$2 bb=$3 ht=$4 hb=$5 arch=$6
		python3 -I "$L/lab/w15-code.py" --base-src "$(dirof "$bt")" --base-m2 "$O/code/m2-$bt-$arch-$bb.txt" --base-s "$O/code/s-$bt-$arch-$bb.txt" \
			--head-src "$(dirof "$ht")" --head-m2 "$O/code/m2-$ht-$arch-$hb.txt" --head-s "$O/code/s-$ht-$arch-$hb.txt" --label "$label" >"$O/code-$label.txt" 2>&1
		echo "exit=$?" >>"$O/code-$label.txt"
		log "0: $(grep -h 'W15 code:' "$O/code-$label.txt" | cut -c1-200) $(tail -1 "$O/code-$label.txt")"
		grep -q '^W15 code: ' "$O/code-$label.txt" || { log "0: code-$label.txt: NO CODE LINE"; sb=$((sb + 1)); }
	}
	for arch in amd64 arm64; do
		for b in default tfdrip; do
			case "$built" in *base*) cbuild base $arch $b ;; esac
			cbuild head $arch $b
		done
		cbuild head $arch tfregrow
	done
	case "$built" in *shift*) for b in default tfdrip; do cbuild shift amd64 $b; done ;; esac
	case "$built" in *guard*) cbuild guard amd64 tfdrip ;; esac
	for arch in amd64 arm64; do
		for b in default tfdrip; do
			case "$built" in *base*) code "gate-$arch-$b" base $b head $b $arch ;; *) sb=$((sb + 1)) ;; esac
		done
		code "mend-$arch" head tfdrip head tfregrow $arch
	done
	for b in default tfdrip; do
		case "$built" in *shift*) code "shift-amd64-$b" base $b shift $b amd64 ;; *) sb=$((sb + 1)) ;; esac
	done
	case "$built" in *guard*) code guard-amd64-tfdrip head tfdrip guard tfdrip amd64 ;; *) sb=$((sb + 1)) ;; esac
	wt_rm "$W/base"
	rm -rf "$W/shift" "$W/guard"
	stepdone 0
else
	log "0: skipped (W15_STEPS)"
fi

# --- 1 the sights -------------------------------------------------------------------------------------------------
if want 1; then
	log "1: the sights"
	# e46c0d6's library with the mend's tests and the stub regrowOn = true: it must fail where the mend differs
	if wt_add "$W/sight" $B && cp "$L/go/drip_regrow_test.go" "$W/sight/go/drip_regrow_test.go" &&
		cp "$L/lab/w15-stub_test.go.txt" "$W/sight/go/regrow_stub_test.go"; then
		(cd "$W/sight/go" && go test -tags tfdrip -count=1 -run "$RUN_SIGHT" -v -timeout 30m .) >"$O/sight-e46.txt" 2>&1
		log "1 sight on $B: go test exit $? (a failure on the cases where the mend differs is wanted)"
		lines "$O/sight-e46.txt" "1 sight on $B" 'W15 case '
	else
		log "1: no worktree of $B with the tests and the stub"
		sb=$((sb + 1))
	fi
	wt_rm "$W/sight"
	for b in tfdrip tfregrow; do
		go test -tags "$(tagsof $b)" -count=1 -run "$RUN_SIGHT" -v -timeout 30m . >"$O/sight-head-$b.txt" 2>&1
		log "1 sight on the head, $b: go test exit $?"
		lines "$O/sight-head-$b.txt" "1 sight on the head, $b" 'W15 case '
	done
	# the head with the mutation patch: one switch at a time
	if wt_add "$W/cut" HEAD && (cd "$W/cut" && git apply "$L/lab/w15-cut.patch") >/dev/null 2>&1; then
		for site in bump unpoint promote miss snap; do
			(cd "$W/cut/go" && TF_W15_OFF=$site go test -tags tfdrip,tfregrow -count=1 -run "$RUN_SWITCH" -v -timeout 30m .) >"$O/switch-$site.txt" 2>&1
			log "1 switch $site off: go test exit $? (a failure of the checks named for it is wanted)"
			lines "$O/switch-$site.txt" "1 switch $site" 'W15 case '
		done
	else
		log "1: no worktree of the head with lab/w15-cut.patch applied"
		sb=$((sb + 1))
	fi
	wt_rm "$W/cut"
	for b in default tfdrip tfregrow; do
		tg=$(tagsof $b)
		TF_EXP=1 go test ${tg:+-tags=$tg} -count=1 -run "$RUN_PSIGHT" -v -timeout 30m . >"$O/probe-sight-$b.txt" 2>&1
		log "1 probe sight, $b: go test exit $?"
		lines "$O/probe-sight-$b.txt" "1 probe sight, $b" 'W15 sight done:'
	done
	stepdone 1
else
	log "1: skipped (W15_STEPS)"
fi

# --- 2 equality ----------------------------------------------------------------------------------------------------
if want 2; then
	log "2: equality"
	# cmpkey <key> <file> <expected> <same> <different>: the keyed line lab/w15.py reads
	cmpkey() {
		[ -s "$2" ] || { log "$1: EMPTY OUTPUT ($2)"; sb=$((sb + 1)); }
		if cmp -s "$2" "$3"; then log "$1: $4"; else log "$1: $5"; fi
	}
	go run ./cmd/tfbench -exact >"$O/exact-default.txt" 2>&1
	cmpkey "2a default exact" "$O/exact-default.txt" verify/expected/exact.txt IDENTICAL DIFFER
	TF_EXP=1 go test -count=1 -run "$RUN_DIGEST" -v -timeout 60m . | grep '^cell ' >"$O/digest-default.txt"
	cmpkey "2b default digest" "$O/digest-default.txt" verify/expected/answer-digest.txt IDENTICAL DIFFER
	go run -tags tfdrip ./cmd/tfbench -exact >"$O/exact-tfdrip.txt" 2>&1
	cmpkey "2c tfdrip exact" "$O/exact-tfdrip.txt" ../lab/w4e/exact-drip.txt "IDENTICAL to W4e's" "DIFFER from W4e's"
	go run -tags tfdrip,tfregrow ./cmd/tfbench -exact >"$O/exact-tfregrow.txt" 2>&1
	cmpkey "2d tfregrow exact" "$O/exact-tfregrow.txt" "$O/exact-tfdrip.txt" "IDENTICAL to tfdrip's" "DIFFER from tfdrip's"
	for b in tfdrip tfregrow; do
		TF_EXP=1 go test -tags "$(tagsof $b)" -count=1 -run "$RUN_DIGEST" -v -timeout 60m . | grep '^cell ' >"$O/digest-$b.txt"
	done
	cmpkey "2e tfregrow digest" "$O/digest-tfregrow.txt" "$O/digest-tfdrip.txt" "IDENTICAL to tfdrip's" "DIFFER from tfdrip's"
	[ -s "$O/digest-tfdrip.txt" ] || { log "2: digest-tfdrip.txt EMPTY"; sb=$((sb + 1)); }
	for b in tfdrip tfregrow; do
		TF_EXP=1 TF_SW_WORKLOADS=periodic,sustained go test -tags "$(tagsof $b)" -count=1 -run "$RUN_ROBUST" -v -timeout 60m . >"$O/robust-$b.txt" 2>&1
		log "2 robust, $b: go test exit $?"
		lines "$O/robust-$b.txt" "2 robust, $b" 'workload (periodic|sustained): '
	done
	for b in tfdrip tfregrow; do
		go test -tags "$(tagsof $b)" -count=1 -run "$RUN_CONF" -v -timeout 30m . >"$O/conf-$b.txt" 2>&1
		log "2 TestConformance, $b: go test exit $?"
		lines "$O/conf-$b.txt" "2 TestConformance, $b" '--- (PASS|FAIL): TestConformance'
	done
	stepdone 2
else
	log "2: skipped (W15_STEPS)"
fi

# --- 3 correctness -------------------------------------------------------------------------------------------------
if want 3; then
	log "3: correctness"
	TR=tfdrip,tfregrow
	for b in tfdrip tfregrow; do
		for m in plain TF_CT=1 TF_BG=1 TF_NOCAS2=1; do
			e=
			[ $m = plain ] || e=$m
			env $e go test -tags "$(tagsof $b)" -short -count=1 "${UNIT_RUN[@]}" -timeout 60m ./... >"$O/unit-$b-$m.txt" 2>&1
			log "3 unit $b $m: go test exit $?; $(grep -cE '^--- FAIL' "$O/unit-$b-$m.txt") failing: $(grep -E '^--- FAIL' "$O/unit-$b-$m.txt" | awk '{print $3}' | tr '\n' ' ')"
			lines "$O/unit-$b-$m.txt" "3 unit $b $m" '^(ok|FAIL)[[:space:]]'
		done
	done
	go test -tags $TR -count=1 -run "$RUN_RACES" -v -timeout 30m . >"$O/races.txt" 2>&1
	log "3 races: go test exit $?"
	lines "$O/races.txt" "3 races" '^(ok|FAIL)[[:space:]]'
	race go test -race -tags $TR -count=1 -run "$RUN_RACES" -v -timeout 60m . >"$O/races-race.txt" 2>&1
	log "3 races under -race: go test exit $?"
	lines "$O/races-race.txt" "3 races under -race" '^(ok|FAIL)[[:space:]]'
	TF_DRIP_ROUNDS=5000 go test -tags $TR -count=1 -run "$RUN_PUSHONCE" -v -timeout 30m . >"$O/pushonce.txt" 2>&1
	log "3 TestDripPushOnce, 5000 rounds: go test exit $?; $(grep -E 'logs hold' "$O/pushonce.txt")"
	lines "$O/pushonce.txt" "3 TestDripPushOnce" 'logs hold'
	race env TF_DRIP_ROUNDS=500 go test -race -tags $TR -count=1 -run "$RUN_PUSHONCE" -v -timeout 60m . >"$O/pushonce-race.txt" 2>&1
	log "3 TestDripPushOnce under -race, 500 rounds: go test exit $?; $(grep -E 'logs hold' "$O/pushonce-race.txt")"
	lines "$O/pushonce-race.txt" "3 TestDripPushOnce under -race" 'logs hold'
	# bgcrun <file> <runs> <failure file prefix> <race 0|1>: TestBackgroundConcurrentCounts over a test binary, one run
	# at a time, as lab/w4e.sh does; the file holds the line W15 bgc: runs=<n> fails=<k> (a build that failed leaves its output)
	bgcrun() {
		local f=$1 n=$2 fp=$3 rc=0 fails=0 i
		if [ "$4" = 1 ]; then
			race go test -race -tags $TR -c -o "$W/bgc.test" . >"$W/bgc-build.txt" 2>&1 || rc=$?
		else
			go test -tags $TR -c -o "$W/bgc.test" . >"$W/bgc-build.txt" 2>&1 || rc=$?
		fi
		if [ $rc -ne 0 ]; then
			cp "$W/bgc-build.txt" "$O/$f"
			log "3 $f: the test binary did not build (exit $rc)"
			sb=$((sb + 1))
			return
		fi
		for i in $(seq 1 "$n"); do
			"$W/bgc.test" -test.run "$RUN_BGC" -test.count=1 -test.timeout 30m >"$W/bgc.out" 2>&1 && grep -q '^PASS' "$W/bgc.out" ||
				{ fails=$((fails + 1)); cp "$W/bgc.out" "$O/$fp-$i.txt"; }
		done
		echo "W15 bgc: runs=$n fails=$fails" >"$O/$f"
		log "3 TestBackgroundConcurrentCounts ($f): runs=$n fails=$fails"
		rm -f "$W/bgc.test" "$W/bgc.out"
	}
	bgcrun bgc.txt 200 bgc-fail 0
	bgcrun bgc-race.txt 20 bgc-race-fail 1
	race env TF_STRESS=5m go test -race -tags $TR -count=1 -run "$RUN_SOAK" -v -timeout 0 . >"$O/soak-race.txt" 2>&1
	log "3 soak under -race: go test exit $?; $(tail -1 "$O/soak-race.txt")"
	lines "$O/soak-race.txt" "3 soak under -race" '^(ok|FAIL)[[:space:]]'
	race env TF_CFUZZ=5m go test -race -tags $TR -count=1 -run "$RUN_CFUZZ" -v -timeout 0 . >"$O/cfuzz-race.txt" 2>&1
	log "3 concurrent fuzzer under -race: go test exit $?; $(tail -1 "$O/cfuzz-race.txt")"
	lines "$O/cfuzz-race.txt" "3 concurrent fuzzer under -race" '^(ok|FAIL)[[:space:]]'
	stepdone 3
else
	log "3: skipped (W15_STEPS)"
fi

# --- 4 W13's head runs, tfdrip,tfpush,tfregrow (lab/w13.sh's steps 2 to 4, copied) ---------------------------------
if want 4; then
	T=tfdrip,tfpush,tfregrow
	ROUNDS=200000 RACE_ROUNDS=20000 W7_ROUNDS=20000 FUZZ=60m
	log "4: W13's head runs, tags $T"
	go test -tags $T -count=1 -run "$RUN_LEGS" -v -timeout 30m . >"$O/w13/legs-head.txt" 2>&1
	log "4 legs and paths: go test exit $?"
	lines "$O/w13/legs-head.txt" "4 legs and paths" 'W13 (leg|path) '
	race go test -race -tags $T -count=1 -run "$RUN_LEGS" -v -timeout 30m . >"$O/w13/legs-head-race.txt" 2>&1
	log "4 legs and paths under -race: go test exit $?"
	lines "$O/w13/legs-head-race.txt" "4 legs and paths under -race" 'W13 (leg|path) '
	TF_DRIP_FRESH_ROUNDS=$ROUNDS go test -tags $T -count=1 -run "$RUN_W13RACE" -v -timeout 30m . >"$O/w13/race-head.txt" 2>&1
	log "4 race, $ROUNDS rounds: go test exit $?"
	lines "$O/w13/race-head.txt" "4 race" 'W13 race: '
	race env TF_DRIP_FRESH_ROUNDS=$RACE_ROUNDS go test -race -tags $T -count=1 -run "$RUN_W13RACE" -v -timeout 30m . >"$O/w13/race-head-race.txt" 2>&1
	log "4 race under -race, $RACE_ROUNDS rounds: go test exit $?"
	lines "$O/w13/race-head-race.txt" "4 race under -race" 'W13 race: '
	go test -tags $T -count=1 -run "$RUN_W11" -v -timeout 30m . >"$O/w13/w11-head.txt" 2>&1
	log "4 W11's legs and W4e's test: go test exit $?"
	lines "$O/w13/w11-head.txt" "4 W11's legs and W4e's test" 'W11 '
	log "4: W7's scenario, Background, spread, $W7_ROUNDS rounds"
	TF_EXP=1 TF_DRIP_MODES=bg TF_DRIP_SHAPES=spread TF_DRIP_ROUNDS=$W7_ROUNDS go test -tags $T -count=1 -run "$RUN_W7" -v -timeout 0 . >"$O/w13/w7-head.txt" 2>&1
	log "4 W7: go test exit $?"
	lines "$O/w13/w7-head.txt" "4 W7" 'W13 .*push counts: '
	# fuzz <name> [env...]: the fuzzer for FUZZ on the head
	fuzz() {
		local n=$1
		shift
		env TF_CFUZZ=$FUZZ "$@" go test -tags $T -count=1 -run "$RUN_FUZZER" -v -timeout 0 . >"$O/w13/$n.txt" 2>&1
		log "4 $n: go test exit $?"
		grep -E 'cases from seed|^(ok|FAIL|panic)|WARNING: DATA RACE|--- (PASS|FAIL|SKIP)' "$O/w13/$n.txt" | sed 's/^ *//' | cut -c1-300 | head -100 >>"$O/progress.txt"
		grep -q 'W13: push counts: ' "$O/w13/$n.txt" || { log "4 $n: NO SUMMARY WITH PUSH COUNTS"; sb=$((sb + 1)); }
	}
	log "4: the fuzzer, $FUZZ each"
	fuzz cfuzz-head
	fuzz cfuzz-head-straggle TF_CFUZZ_STRAGGLE=1
	fuzz cfuzz-head-tags TF_CFUZZ_TAGS=8
	stepdone 4
else
	log "4: skipped (W15_STEPS)"
fi

# --- 5 the probe ---------------------------------------------------------------------------------------------------
if want 5; then
	log "5: the probe"
	dl=()
	[ -z "$DELAYS" ] || dl=(TF_W15_DELAYS="$DELAYS")
	for b in default tfdrip tfregrow; do
		tg=$(tagsof $b)
		env TF_EXP=1 TF_W15_LEG=a TF_W15_Q="$Q" TF_W15_HEAD="$H40" ${dl[@]+"${dl[@]}"} go test ${tg:+-tags=$tg} -count=1 -run "$RUN_PROBE" -v -timeout 120m . >"$O/a-$b.txt" 2>&1
		log "5 leg A, $b: go test exit $?; $(grep -c 'W12 run:' "$O/a-$b.txt") W12 lines, $(grep -c 'W15 run:' "$O/a-$b.txt") W15 lines"
		lines "$O/a-$b.txt" "5 leg A, $b" 'W15 done: '
	done
	env TF_EXP=1 TF_W15_Q="$Q" ${dl[@]+"${dl[@]}"} go test -count=1 -run "$RUN_JOIN" -v -timeout 60m . >"$O/join.txt" 2>&1
	log "5 join: go test exit $?; $(grep -c 'W15 split:' "$O/join.txt") split lines, $(grep -c 'W15 win:' "$O/join.txt") win lines"
	lines "$O/join.txt" "5 join" 'W15 join done:'
	# leg B: (9,9), the delays, three modes, three repeats (the default seed for every leg but a)
	for b in tfdrip tfregrow; do
		env TF_EXP=1 TF_W15_LEG=b TF_W15_SEEDS=9,9 'TF_W15_MODES=plain;bg;ct' TF_W15_REPEATS=3 ${dl[@]+"${dl[@]}"} go test -tags "$(tagsof $b)" -count=1 -run "$RUN_PROBE" -v -timeout 0 . >"$O/b-$b.txt" 2>&1
		log "5 leg B, $b: go test exit $?; $(grep -c 'W12 run:' "$O/b-$b.txt") W12 lines, $(grep -c 'W15 audit:' "$O/b-$b.txt") audits"
		lines "$O/b-$b.txt" "5 leg B, $b" 'W15 done: '
	done
	# the same runs under -race: the shared keys at jitter:1000 (or the delays named), plain, once
	for b in tfdrip tfregrow; do
		race env TF_EXP=1 TF_W15_LEG=bshared TF_W15_SEEDS=9,9 "TF_W15_DELAYS=${DELAYS:-jitter:1000}" TF_W15_MODES=plain TF_W15_REPEATS=1 go test -race -tags "$(tagsof $b)" -count=1 -run "$RUN_PROBE" -v -timeout 0 . >"$O/brace-$b.txt" 2>&1
		log "5 leg B under -race, $b: go test exit $?; $(grep -c 'W12 run:' "$O/brace-$b.txt") W12 lines, $(grep -c 'W15 audit:' "$O/brace-$b.txt") audits"
		lines "$O/brace-$b.txt" "5 leg B under -race, $b" 'W15 done: '
	done
	# the shared keys under TF_NOCAS2=1: the delays, plain and bg, three repeats
	for b in tfdrip tfregrow; do
		env TF_EXP=1 TF_NOCAS2=1 TF_W15_LEG=bshared TF_W15_SEEDS=9,9 'TF_W15_MODES=plain;bg' TF_W15_REPEATS=3 ${dl[@]+"${dl[@]}"} go test -tags "$(tagsof $b)" -count=1 -run "$RUN_PROBE" -v -timeout 0 . >"$O/bnocas2-$b.txt" 2>&1
		log "5 leg B shared keys under TF_NOCAS2, $b: go test exit $?; $(grep -c 'W12 run:' "$O/bnocas2-$b.txt") W12 lines, $(grep -c 'W15 audit:' "$O/bnocas2-$b.txt") audits"
		lines "$O/bnocas2-$b.txt" "5 leg B under TF_NOCAS2, $b" 'W15 done: '
	done
	stepdone 5
else
	log "5: skipped (W15_STEPS)"
fi

# --- 6 the joiner --------------------------------------------------------------------------------------------------
if want 6; then
	log "6: lab/w15.py"
	python3 -I "$L/lab/w15.py" "$O" "$L/lab/w12" >"$O/clauses.txt" 2>&1
	rc=$?
	log "6: lab/w15.py exit $rc (clauses.txt)"
	grep -E '^W15 clause [0-9]+ \(' "$O/clauses.txt" | cut -c1-300 >>"$O/progress.txt"
	[ "$(grep -cE '^W15 clause [1-6] \(.*\): (holds|FAILS|NOTHING READ|NOT READ)' "$O/clauses.txt")" = 6 ] || { log "6: NO LINES (six clause lines)"; sb=$((sb + 1)); }
	stepdone 6
	[ $rc -eq 0 ] || { log "6: the joiner's exit $rc is folded in"; bad=1; }
else
	log "6: skipped (W15_STEPS)"
fi
log "W15: exit $bad"
exit $bad
