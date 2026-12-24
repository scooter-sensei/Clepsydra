#!/bin/bash
# The overflow table's race lab (cpp/README.md, The overflow table's race
# tests): copies of src/ghost.cpp and go/ghost.go whose epoch guards count
# each rejection, and mutants that drop guards:
#   MUT 0 none; 1 the epoch read once before the retry loop, no guards (the
#   defect 42cc598 fixed); 2 the free-entry write's guard; 3 raiseFloor's
#   guard; 4 the victim path's two guards.
# Five C++ test binaries (the suite's ghost tests and tests/ghost_lab_test.cpp,
# TestGhostEpochRace with its arrangement from the environment) and five Go
# test binaries (the package's tests; TestGhostEpochRace on LAB_PROCS
# processors, GOMAXPROCS's argument: 0 or unset leaves the test's own, every
# core), in LAB. run.sh runs the matrix.
#
# The guards are found by their text, each inside its function and after a
# landmark of its own, so edits elsewhere in the files don't move them:
#   0 add's merge into the entry that matches (after "if ghFP(e) == fp");
#   1 add's write to a free entry (in the "if bi >= 0" block);
#   2 add's check before the full-bucket path (the one "!= ep");
#   3 add's swap with the victim (after "raiseFloor(bases[vb]");
#   4 raiseFloor's write.
# The numbers are labMiss's indices and labDrop's sites. The checks after each
# patch stop the lab if a guard or MUT 1's edit is not found exactly once, or
# if an epoch guard of that form is left unpatched.
# Needs CXX (C++20; zig's: a zcxx wrapper) and go on PATH.
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
SRC="$(cd "$HERE/../../.." && pwd)"
LAB=${LAB:-${TMPDIR:-/tmp}/clepsydra-ghost-race}
if [ -e "$LAB" ] && [ ! -f "$LAB/.ghost-race" ]; then echo "$LAB exists and is not a ghost-race lab"; exit 1; fi
rm -rf "$LAB"; mkdir -p "$LAB/cpp/tests"; touch "$LAB/.ghost-race"
# labcheck FILE TEXT=N...: each TEXT (fixed) is on N lines of FILE.
labcheck() {
  local f=$1 bad=0 p c n; shift
  for pc in "$@"; do
    p=${pc%=*}; c=${pc##*=}; n=$(grep -cF -- "$p" "$f" || true)
    [ "$n" = "$c" ] || { echo "$f: \"$p\" on $n lines, not $c"; bad=1; }
  done
  return $bad
}
# unguarded FILE GUARD MARK: lines with GUARD and without MARK.
unguarded() { grep -F -- "$2" "$1" | grep -cvF -- "$3" || true; }
cp -r "$SRC/cpp/src" "$SRC/cpp/include" $LAB/cpp/
cp "$SRC/cpp/tests/"*.hpp "$SRC/cpp/tests/main.cpp" "$SRC/cpp/tests/ghost_test.cpp" $LAB/cpp/tests/
cp "$HERE/ghost_lab_test.cpp" $LAB/cpp/tests/
cd $LAB/cpp
# Guard 1's range ends at guard 2's line, so it comes before guard 2's edit.
sed -i -e '/^#include "core.hpp"/a\
#include <atomic>\
namespace clepsydra::detail { std::atomic<long long> labMiss[5]; }\
#ifndef MUT\
#define MUT 0\
#endif\
static inline bool labDrop(int s) { return MUT == 1 || (MUT == 2 \&\& s == 1) || (MUT == 3 \&\& s == 4) || (MUT == 4 \&\& (s == 2 || s == 3)); }\
static inline bool labOk(int s, bool ok) { if (!ok) clepsydra::detail::labMiss[s]++; return ok; }\
#define LABG(s, c) (labDrop(s) || labOk(s, (c)))' \
 -e '/^void Ghost::add(/,/^}/{
/\/\/ Go: outer/,/if (sl + 3 < ep) return;/{
s|^\( *\)for (;;) {  // Go: outer|#if MUT == 1\n\1u64 ep = epoch.load();\n\1if (sl + 3 < ep) return;\n#endif\n\1for (;;) {|
s|^ *u64 ep = epoch.load();|#if MUT != 1\n&|
s|^\( *if (sl + 3 < ep) return;\).*|\1\n#endif|
}
/if (ghFP(e) == fp) {/,/restart = true/s|epoch.load() == ep && cas|LABG(0, epoch.load() == ep) \&\& cas|
/if (bi >= 0) {/,/epoch.load() != ep/s|epoch.load() == ep && cas|LABG(1, epoch.load() == ep) \&\& cas|
s|if (epoch.load() != ep) continue;|if (!LABG(2, epoch.load() == ep)) continue;|
/raiseFloor(bases\[vb\]/,/^}/s|epoch.load() == ep && cas|LABG(3, epoch.load() == ep) \&\& cas|
}' \
 -e '/^void Ghost::raiseFloor(/,/^}/s|epoch.load() == ep && cas|LABG(4, epoch.load() == ep) \&\& cas|' src/ghost.cpp
labcheck src/ghost.cpp "LABG(0, epoch=1" "LABG(1, epoch=1" "LABG(2, epoch=1" "LABG(3, epoch=1" "LABG(4, epoch=1" \
  "#if MUT == 1=1" "#if MUT != 1=1" &&
  [ "$(unguarded src/ghost.cpp 'epoch.load() == ep && cas' 'LABG(')$(unguarded src/ghost.cpp 'epoch.load() != ep' 'LABG(')" = 00 ] ||
  { echo "C++ patch failed"; grep -n "LABG\|MUT\|epoch.load() [!=]= ep" src/ghost.cpp; exit 1; }
FL=(-std=c++20 -pthread -O2 -g0 -ffp-contract=off -Isrc -Iinclude -Itests '-DCLEPSYDRA_VECTOR_DIR="/x"' '-DCLEPSYDRA_GO_DIR="/x"')
for m in 0 1 2 3 4; do
  ${CXX:-c++} "${FL[@]}" -DMUT=$m src/*.cpp tests/main.cpp tests/ghost_test.cpp tests/ghost_lab_test.cpp -o ghost-$m > build-$m.log 2>&1 &
done
wait
for m in 0 1 2 3 4; do
  [ -x ghost-$m ] || { echo "C++ build $m failed"; head -40 build-$m.log; exit 1; }
done
ls -la ghost-?
# Go
export GOTOOLCHAIN=local CGO_ENABLED=0 GOFLAGS=-mod=mod
for m in 0 1 2 3 4; do
  d=$LAB/go-$m; mkdir -p $d
  cp "$SRC/go/"*.go "$SRC/go/go.mod" $d/; cp -r "$SRC/go/internal" $d/
  [ -f "$SRC/go/go.sum" ] && cp "$SRC/go/go.sum" $d/
  sed -i -e 's|^import (|import (\n\t"os"\n\t"strconv"|' \
   -e '/^func (g \*ghost) add(/,/^}/{
/^outer:/,/ep := g.epoch.Load()/{
s|^outer:|\tep0 := g.epoch.Load()\n\tif labMut == 1 \&\& sl+3 < ep0 {\n\t\treturn\n\t}\nouter:|
s|^\(\t*\)ep := g.epoch.Load()|&\n\1if labMut == 1 {\n\1\tep = ep0\n\1}|
}
/if ghFP(e) == fp {/,/continue outer/s|g.epoch.Load() == ep && |labG(0, g.epoch.Load() == ep) \&\& |
/if bi >= 0 {/,/g.epoch.Load() != ep/s|g.epoch.Load() == ep && |labG(1, g.epoch.Load() == ep) \&\& |
s|if g.epoch.Load() != ep {|if !labG(2, g.epoch.Load() == ep) {|
/g.raiseFloor(bases\[vb\]/,/^}/s|g.epoch.Load() == ep && |labG(3, g.epoch.Load() == ep) \&\& |
}' \
   -e '/^func (g \*ghost) raiseFloor(/,/^}/s|g.epoch.Load() == ep && |labG(4, g.epoch.Load() == ep) \&\& |' $d/ghost.go
  cat >> $d/ghost.go <<GO

var labMiss [5]atomic.Int64

const labMut = $m

func labG(s int, ok bool) bool {
	if labMut == 1 || labMut == 2 && s == 1 || labMut == 3 && s == 4 || labMut == 4 && (s == 2 || s == 3) {
		return true
	}
	if !ok {
		labMiss[s].Add(1)
	}
	return ok
}

func labProcs() int {
	if v, err := strconv.Atoi(os.Getenv("LAB_PROCS")); err == nil {
		return v
	}
	return 0
}
GO
  labcheck $d/ghost.go "labG(0, g.epoch=1" "labG(1, g.epoch=1" "labG(2, g.epoch=1" "labG(3, g.epoch=1" "labG(4, g.epoch=1" \
    "if labMut == 1 && sl+3 < ep0 {=1" "ep = ep0=1" &&
    [ "$(unguarded $d/ghost.go 'g.epoch.Load() == ep && ' 'labG(')$(unguarded $d/ghost.go 'g.epoch.Load() != ep' 'labG(')" = 00 ] ||
    { echo "Go patch failed"; grep -n "labG\|labMut\|epoch.Load() [!=]= ep" $d/ghost.go; exit 1; }
  sed -i -e 's|^func TestGhostEpochRace(.*|&\n\tdefer runtime.GOMAXPROCS(runtime.GOMAXPROCS(labProcs()))|' \
   -e 's|^\tif lost.Load() > 0 {|\tt.Logf("LAB lost=%d miss=%d/%d/%d/%d/%d", lost.Load(), labMiss[0].Load(), labMiss[1].Load(), labMiss[2].Load(), labMiss[3].Load(), labMiss[4].Load())\n&|' $d/ghost_test.go
  labcheck $d/ghost_test.go "GOMAXPROCS(labProcs())=1" "runtime.GOMAXPROCS(runtime.GOMAXPROCS(=1" '"LAB lost=1' ||
    { echo "Go test patch failed"; exit 1; }
  (cd $d && go test -c -o ghost.test . > build.log 2>&1 || { echo "go build $m failed"; head -20 build.log; }) &
done
wait
for m in 0 1 2 3 4; do
  [ -x $LAB/go-$m/ghost.test ] || { echo "Go build $m failed"; head -20 $LAB/go-$m/build.log; exit 1; }
done
ls -la $LAB/go-?/ghost.test
