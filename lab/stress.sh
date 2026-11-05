#!/bin/bash
# H1's rule 1: the race detector (short), soaks and fuzzers on the arm.
export PATH=$HOME/sdk/go1.24.7/bin:$HOME/go/bin:$HOME/bin:/usr/local/bin:/usr/bin:/bin GOTOOLCHAIN=local CGO_ENABLED=0
A=${A:-H1}; L=~/lab-h2h-gates/$A-stress; mkdir -p $L
cd ~/lab-h2h-wt/$A/go
run() { local n=$1; shift; local t0=$(date +%s); "$@" >$L/$n.log 2>&1; local s=$?; echo "$A $n exit=$s $(( $(date +%s) - t0 ))s $(grep -E '^(ok|FAIL|---)' $L/$n.log | tail -2 | tr '\n' ' ')"; }
RACEENV="CGO_ENABLED=1 CC=$HOME/bin/zcc GOFLAGS=-ldflags=-linkmode=external"
run race-short env $RACEENV go test -race -short -count=1 -timeout 30m .
run soak env TF_STRESS=60s go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
run soak-race env $RACEENV TF_STRESS=20s go test -race -count=1 -run '^TestStressSoak$' -v -timeout 0 .
run soak-bg env TF_BG=1 TF_STRESS=60s go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
run soak-bg-tags env TF_BG=1 TF_STRESS=60s TF_STRESS_TAGS=8 go test -count=1 -run '^TestStressSoak$' -v -timeout 0 .
run fuzz env TF_FUZZ=1e8 go test -count=1 -run '^TestFuzzUpper$' -v -timeout 0 .
run cfuzz env TF_CFUZZ=2m go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
run cfuzz-tags env TF_CFUZZ=2m TF_CFUZZ_TAGS=8 go test -count=1 -run '^TestFuzzConcurrent$' -v -timeout 0 .
run racy env STRESS_RUNS=100 verify/replay.sh stress 100
