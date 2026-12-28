#!/bin/bash
# lab/tp/verdict.sh <readings file> [pairs]: the reading rule (TP-RESULTS.md) applied to a stage's reading against
# the last kept stage: median.awk's per-flood medians and G; kept iff G >= 1.0095 and no flood's median is below
# its floor (the gates are judged apart). Each of the six floods must have exactly <pairs> pairs (default 12), or
# there is no verdict and it exits 1.
set -u
[ $# -ge 1 ] || { echo "usage: verdict.sh <readings file> [pairs]" >&2; exit 2; }
LAB=$(cd "$(dirname "$0")" && pwd)
f=$1 want=${2:-12}
awk -f "$LAB/median.awk" "$f" | awk -v want="$want" '
BEGIN {
	floor["heavy1x"] = 0.9280; floor["heavy2x"] = 0.8958; floor["heavy4x"] = 0.9593
	floor["heavy8x"] = 0.9640; floor["heavy16x"] = 0.9856; floor["light16x"] = 0.9895
	ok = 1
}
/ G=/ { print; g = $4; sub(/G=/, "", g); next }
{
	print
	fl = $4; p = $5; sub(/pairs=/, "", p); m = $6; sub(/median=/, "", m)
	if (!(fl in floor)) { print "  unknown flood " fl; ok = 0; next }
	seen[fl] = 1
	if (p + 0 != want) { print "  " fl ": " p " pairs, want " want; ok = 0 }
	if (m + 0 < floor[fl]) { print "  " fl ": median " m " below its floor " floor[fl]; harm = 1 }
}
END {
	for (fl in floor) if (!(fl in seen)) { print "  missing flood " fl; ok = 0 }
	if (!ok) { print "VERDICT: incomplete reading (no verdict)"; exit 1 }
	printf "G=%s (keep needs >= 1.0095), floors %s\n", g, harm ? "breached" : "held"
	print (g + 0 >= 1.0095 && !harm) ? "VERDICT: kept (if its gates pass)" : "VERDICT: dropped"
}'
