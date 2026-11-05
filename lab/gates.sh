#!/bin/bash
# gates.sh ARM...: the lab's gates per arm worktree; logs in ~/lab-h2h-gates/<arm>
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local CGO_ENABLED=0
for a in "$@"; do
  L=~/lab-h2h-gates/$a; mkdir -p $L
  cd ~/lab-h2h-wt/$a/go || continue
  t0=$(date +%s)
  OUT=$L/sanity ./test.sh sanity >$L/sanity.log 2>&1; s=$?
  TF_EXP=1 go test -count=1 -run '^TestAnswerDigest$' -v . 2>&1 | grep '^cell ' >$L/digest.txt
  diff verify/expected/answer-digest.txt $L/digest.txt >$L/digest.diff; dd=$(grep -c '^>' $L/digest.diff)
  go run ./cmd/tfbench -exact >$L/exact.txt 2>&1
  diff verify/expected/exact.txt $L/exact.txt >$L/exact.diff; de=$(grep -c '^>' $L/exact.diff)
  echo "$a sanity=$s digest_cells_moved=$dd exact_lines_moved=$de $(( $(date +%s) - t0 ))s"
done
