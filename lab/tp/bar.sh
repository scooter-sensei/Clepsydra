#!/bin/bash
# lab/tp/bar.sh <bin> <flood> <n>: pair.sh against the pinned Rust map runner (DashMap): lines in
# lab/tp/readings/<bin>-map.txt, ratio=<bin/map>. TP_PASS=t1 for the one-thread report.
[ $# -eq 3 ] || { sed -n '2,3p' "$0"; exit 2; }
exec "$(cd "$(dirname "$0")" && pwd)/pair.sh" "$1" map "$2" "$3"
