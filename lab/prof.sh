#!/bin/bash
# prof.sh BIN FLOOD...: t1 pass then perf record of a t1 pass, top symbols
set -uo pipefail
BIN=$1; shift
W=$HOME/h2h-work; O=$HOME/lab-h2h-prof; mkdir -p $O
for fl in "$@"; do
  $BIN run -trace $W/$fl.trace -pass t1 -round 1
  perf record -q -g -o $O/$fl.data $BIN run -trace $W/$fl.trace -pass t1 -round 2 >/dev/null 2>&1
  perf report -i $O/$fl.data --no-children --percent-limit 1.5 --stdio 2>/dev/null | grep -E '^ +[0-9]' | head -25
  echo ----
done
