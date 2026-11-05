#!/bin/bash
# sym.sh BIN DATA: per-function self time from a perf record of a Go binary perf can't symbolize
export PATH=$HOME/sdk/go1.24.7/bin:$PATH
BIN=$1; D=$2
perf report -i $D --no-children --sort sym -g none --stdio 2>/dev/null | grep -E '^ +[0-9]' | awk '{gsub("%","",$1); print $1, $3}' > /tmp/sym.$$
awk '{printf "0x%x\n", strtonum($2)+0x400000}' /tmp/sym.$$ | go tool addr2line $BIN | awk 'NR%2==1' > /tmp/fn.$$
paste -d' ' /tmp/sym.$$ /tmp/fn.$$ | awk '{s[$3]+=$1} END {for (f in s) printf "%6.2f%% %s\n", s[f], f}' | sort -rn | head -${TOP:-25}
rm -f /tmp/sym.$$ /tmp/fn.$$
