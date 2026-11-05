#!/bin/bash
# readings.sh: every arm's speed and accuracy readings by H2H-RESULTS.md's rules.
# Output: ~/lab-h2h-read/readings.txt (one line per run) and acc.txt.
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local CGO_ENABLED=0
S=$(cd "$(dirname "$0")" && pwd)
W=$HOME/h2h-work; B=$HOME/lab-h2h-bin; R=${R:-$HOME/lab-h2h-read}; mkdir -p $R
OUT=$R/readings.txt; ACC=$R/acc.txt
# instruments: the lab branch's split pass plus accsum, built into the base
cd ~/lab-h2h/go && cp $S/split.go cmd/h2h/split.go
grep -q '"accsum"' cmd/h2h/main.go || sed -i 's|\tcase "falsedeny":|\tcase "accsum":\n\t\terr = cmdAccSum(*tracePath, *answers)\n\tcase "falsedeny":|' cmd/h2h/main.go
go build -o $B/h2h-base ./cmd/h2h || exit 1
for a in ${ARMS:-H0 H1 H2 H3 H4 H5 H6}; do (cd ~/lab-h2h-wt/$a/go && go build -o $B/h2h-$a ./cmd/h2h) || exit 1; done
secs() { sed 's/.*"seconds":\([0-9.]*\).*/\1/'; }
# pair ARM FLOOD PASS N: N alternated pairs of a run pass, order reversed on even pairs
pair() {
  local a=$1 fl=$2 p=$3 n=$4 i x y th=""
  [ $p = t12 ] && th="-threads 12"
  for i in $(seq 1 $n); do
    if [ $((i % 2)) = 1 ]; then
      x=$($B/h2h-base run -trace $W/$fl.trace -pass $p $th | secs); y=$($B/h2h-$a run -trace $W/$fl.trace -pass $p $th | secs)
    else
      y=$($B/h2h-$a run -trace $W/$fl.trace -pass $p $th | secs); x=$($B/h2h-base run -trace $W/$fl.trace -pass $p $th | secs)
    fi
    echo "$a $fl $p pair$i base=$x arm=$y ratio=$(echo "$y / $x" | bc -l | cut -c1-6)" | tee -a $OUT
  done
}
# splitpair ARM FLOOD N: N alternated pairs of the split pass
splitpair() {
  local a=$1 fl=$2 n=$3 i
  for i in $(seq 1 $n); do
    for b in $([ $((i % 2)) = 1 ] && echo "base $a" || echo "$a base"); do
      $B/h2h-$b split -trace $W/$fl.trace | sed "s/^[0-9a-f]* /$a $fl split pair$i $b /" | tee -a $OUT
    done
  done
}
# acc ARM ROUNDS: acc passes on every flood, scored
acc() {
  local a=$1 n=$2 r fl
  for r in $(seq 1 $n); do for fl in heavy1x heavy2x heavy4x heavy8x heavy16x light16x; do
    $B/h2h-$a run -trace $W/$fl.trace -pass acc -round $r -answers $R/ans-$a-$fl-r$r.bin >/dev/null
    echo "$a r$r $($B/h2h-base accsum -trace $W/$fl.trace -answers $R/ans-$a-$fl-r$r.bin)" | tee -a $ACC
  done; done
}
echo "== start $(date -u +%FT%TZ) load $(cut -d' ' -f1-3 /proc/loadavg)" | tee -a $OUT
for a in ${ARMS:-H0 H1 H2 H3 H4 H5 H6}; do
  case $a in
  H0) pair H0 light16x t1 6; pair H0 heavy16x t1 6 ;;
  H1) pair H1 heavy16x t1 6; pair H1 heavy4x t1 6; pair H1 heavy1x t1 6; pair H1 light16x t1 6; splitpair H1 heavy16x 3 ;;
  H2) pair H2 heavy16x t1 6; pair H2 heavy1x t1 6; pair H2 heavy4x t1 6; pair H2 light16x t1 6 ;;
  H3) splitpair H3 heavy16x 3; pair H3 light16x t1 6 ;;
  H4) pair H4 light16x t1 6; pair H4 heavy16x t1 6 ;;
  H5) pair H5 light16x t12 6; pair H5 heavy16x t12 6; pair H5 light16x t1 6; pair H5 heavy16x t1 6 ;;
  H6) pair H6 heavy16x t1 3 ;;
  esac
done
[ -n "${NOACC:-}" ] || { acc base 3; for a in ${ACCARMS:-H1 H4 H6}; do acc $a 3; done; }
echo "== end $(date -u +%FT%TZ)" | tee -a $OUT
