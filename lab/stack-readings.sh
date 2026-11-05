#!/bin/bash
# stack-readings.sh: the stack against the base by the notebook's stack rule.
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local CGO_ENABLED=0
W=$HOME/h2h-work; B=$HOME/lab-h2h-bin; R=$HOME/lab-h2h-read-stack; mkdir -p $R
OUT=$R/readings.txt; ACC=$R/acc.txt
(cd ~/lab-h2h-wt/S/go && go build -o $B/h2h-S ./cmd/h2h) || exit 1
secs() { sed 's/.*"seconds":\([0-9.]*\).*/\1/'; }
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
splitpair() {
  local a=$1 fl=$2 n=$3 i
  for i in $(seq 1 $n); do
    for b in $([ $((i % 2)) = 1 ] && echo "base $a" || echo "$a base"); do
      $B/h2h-$b split -trace $W/$fl.trace | sed "s/^[0-9a-f]* /$a $fl split pair$i $b /" | tee -a $OUT
    done
  done
}
echo "== start $(date -u +%FT%TZ) load $(cut -d' ' -f1-3 /proc/loadavg)" | tee -a $OUT
for fl in heavy1x heavy2x heavy4x heavy8x heavy16x light16x; do pair S $fl t1 3; pair S $fl t12 3; done
splitpair S heavy16x 2; splitpair S light16x 2
pair H6v4 heavy16x t1 3
for r in 1 2 3; do for fl in heavy1x heavy2x heavy4x heavy8x heavy16x light16x; do
  $B/h2h-S run -trace $W/$fl.trace -pass acc -round $r -answers $R/ans-S-$fl-r$r.bin >/dev/null
  echo "S r$r $($B/h2h-base accsum -trace $W/$fl.trace -answers $R/ans-S-$fl-r$r.bin)" | tee -a $ACC
done; done
echo "== end $(date -u +%FT%TZ)" | tee -a $OUT
