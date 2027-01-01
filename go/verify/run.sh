#!/usr/bin/env bash
# Checks every reproducible claim in this repository. Run from a clean
# checkout with full git history (verify/isolated.sh does this in a fresh,
# offline container). Results go to $OUT (default ./verify-report):
# summary.txt plus one log per check.
#
#   verify/run.sh           deterministic checks: they must match verify/expected/ byte for byte (flood sizing, the
#                           answer digest and the harness replay: this branch's own, verify/expected-lab/)
#   verify/run.sh --speed   also the speed suite (host-dependent: reported, not checked)
#
# Deterministic results depend only on the code and the Go version: the
# workloads are seeded and single-threaded, and the integer-key hash is
# unkeyed. Expected files were produced on linux/amd64 with Go 1.24.7, and Go
# 1.27.3 (go.mod's toolchain) reproduces them byte for byte; other
# architectures may differ (Go may fuse floating-point multiply-adds there).
# linux/arm64 under qemu-user matched them (GOARCH=arm64
# GOFLAGS=-exec=qemu-aarch64 ./test.sh regression, at a6f7ea6).
set -uo pipefail
cd "$(dirname "$0")/.."
. verify/lib/lib.sh
. verify/lib/checks.sh

env_info | tee "$OUT/env.txt" | sed 's/^/      /' | tee -a "$SUM" >/dev/null
check vet - go vet ./...
check tests - go test -count=1 ./...
check race - go test -race -short -count=1 ./...
check constant-time - env TF_CT=1 go test -count=1 .
check background - env TF_BG=1 go test -count=1 .
check no-cas2 - env TF_NOCAS2=1 go test -count=1 .
check exact verify/expected/exact.txt go run ./cmd/tfbench -exact
check placement verify/expected/placement.txt placement
check register-experiment verify/expected/register-experiment.txt register_experiment
check velocity-bound verify/expected/velocity-bound.txt velocity_bound
check velocity-information verify/expected/velocity-information.txt velocity_information
check attacks verify/expected/attacks.txt attacks
check rates verify/expected/rates.txt rates
check sketch-experiments verify/expected/sketch-experiments.txt sketch_experiments
# expected-lab/, as in test.sh: this branch's Go differs from main's outputs there, and has more versions to replay
check flood-sizing verify/expected-lab/flood-sizing.txt flood_sizing
check answer-digest verify/expected-lab/answer-digest.txt answer_digest
check h2h-ecm verify/expected/h2h-ecm.txt go run ./cmd/h2h ecm
check fixes - verify/replay.sh fixes
check stress - verify/replay.sh stress 300
check history - verify/replay.sh history
check harness verify/expected-lab/harness.txt verify/replay.sh harness
check experiments verify/expected/experiments.txt verify/experiments.sh
if [ "${1:-}" = --speed ]; then
	check speed - speed
	check timing - timing
	check ct-pads - ct_pads
fi
if [ $failed = 0 ]; then say "ALL PASS"; else say "SOME CHECKS FAILED"; fi
exit $failed
