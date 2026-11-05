#!/bin/bash
# Build ceiling binaries: each removes one part of the path (not correct code).
export PATH=$HOME/sdk/go1.24.7/bin:$PATH GOTOOLCHAIN=local CGO_ENABLED=0
set -e
cd ~/lab-h2h/go
git stash -q 2>/dev/null || true; git stash pop -q 2>/dev/null || true
cat > lab_switch.go <<'G'
package temporalfilter

import "os"

var (
	labNoHitSketch  = os.Getenv("TF_LAB_CEIL") == "hitsketch"
	labNoEstimate   = os.Getenv("TF_LAB_CEIL") == "estimate"
	labNoMissSketch = os.Getenv("TF_LAB_CEIL") == "misssketch"
	labNoSearch     = os.Getenv("TF_LAB_CEIL") == "search"
)
G
cp touch.go /tmp/touch.go.orig; cp cuckoo.go /tmp/cuckoo.go.orig
perl -0pi -e 's/\t\tvar r Result\n\t\tif wantCount \{\n\t\t\tr = f.estimateAt/\t\tvar r Result\n\t\tif wantCount \&\& !labNoEstimate {\n\t\t\tr = f.estimateAt/' touch.go
perl -0pi -e 's/if f.sketchLive\(now\) && \(wantCount \|\| !r.Seen \|\| f.ct\)/if !labNoHitSketch \&\& f.sketchLive(now) \&\& (wantCount || !r.Seen || f.ct)/' touch.go
perl -0pi -e 's/(\t\t\t\tmu.Unlock\(\)\n\t\t\t\tif r.Count < 0 \{\n\t\t\t\t\tcontinue\n\t\t\t\t\}\n\t\t\t\tif )f.sketchLive\(now\)/$1!labNoMissSketch \&\& f.sketchLive(now)/' touch.go
perl -0pi -e 's/\t\tf.warmAlts\(lines\)\n\t\tfor depth := 0; depth <= relocDepth; depth\+\+ \{/\t\tif labNoSearch {\n\t\t\tbudget = 0\n\t\t} else {\n\t\t\tf.warmAlts(lines)\n\t\t}\n\t\tfor depth := 0; depth <= relocDepth; depth++ {/' cuckoo.go
git diff --stat
go build -o ~/lab-h2h-bin/h2h-ceil ./cmd/h2h
