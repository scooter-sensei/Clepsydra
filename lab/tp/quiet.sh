#!/bin/bash
# lab/tp/quiet.sh: is the host quiet enough for a speed reading or a peek? Exits 1 at once, naming them, if any of this
# lab's or another lab's jobs run (go test and its test binaries, the gate script, verify/ab.sh, TLC, W16's and W13's
# runners, an h2h-style "run -trace"/"split -trace", cargo); otherwise waits, polling every 15 s for up to QUIET_WAIT
# seconds (600), for the 1-minute load average to fall under QUIET_LOAD (1.5): exit 0 when it does, 1 on the timeout.
set -u
pat='[g]o test|[.]test -test[.]|[g]ates[.]sh|[a]b[.]sh|[t]la2tools|[w]16[.]sh|[w]13[.]sh|run -tra[c]e|split -tra[c]e|[c]argo'
# Not this script's own ancestors: a caller's command line may name a pattern (task-done's, a wrapper's).
anc=" $$ " p=$$
while [ "$p" -gt 1 ] 2>/dev/null; do
	p=$(awk '{print $4}' /proc/$p/stat 2>/dev/null) || break
	anc="$anc$p "
done
busy=$(pgrep -af "$pat" | while read -r pid rest; do case "$anc" in *" $pid "*) ;; *) echo "$pid $rest" ;; esac; done)
if [ -n "$busy" ]; then
	echo "quiet: busy:"
	echo "$busy" | cut -c1-160
	exit 1
fi
max=${QUIET_LOAD:-1.5} left=${QUIET_WAIT:-600}
while :; do
	load=$(cut -d' ' -f1 /proc/loadavg)
	if awk -v l="$load" -v m="$max" 'BEGIN { exit !(l < m) }'; then
		echo "quiet: ok (load $load)"
		exit 0
	fi
	if [ "$left" -le 0 ]; then
		echo "quiet: load $load still at or over $max"
		exit 1
	fi
	sleep 15
	left=$((left - 15))
done
