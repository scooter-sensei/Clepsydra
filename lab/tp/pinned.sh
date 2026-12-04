#!/bin/bash
# lab/tp/pinned.sh record|check: the throughput lab's comparison, pinned. record writes the sha256 of the exact map's
# runner and the six flood traces to $PIN_FILE (default lab/tp/pinned.txt, beside this script), $HOME written as ~;
# check recomputes them and exits 0 only if every one matches ("pinned: ok"), else prints "pinned: CHANGED <path>"
# for each that differs or is missing and exits 1.
set -u
here=$(cd "$(dirname "$0")" && pwd)
PIN_FILE=${PIN_FILE:-$here/pinned.txt}
files() {
	echo "$HOME/h2h-target/release/h2h"
	for f in heavy1x heavy2x heavy4x heavy8x heavy16x light16x; do echo "$HOME/h2h-work/$f.trace"; done
}
case ${1:-} in
record)
	files | xargs sha256sum | sed "s|  $HOME/|  ~/|" >"$PIN_FILE" || exit 1
	cat "$PIN_FILE"
	;;
check)
	[ -s "$PIN_FILE" ] || { echo "pinned: no file $PIN_FILE"; exit 1; }
	bad=0
	while read -r sum path; do
		real=${path/#\~/$HOME}
		now=$(sha256sum "$real" 2>/dev/null | cut -d' ' -f1)
		[ "$now" = "$sum" ] || { echo "pinned: CHANGED $path"; bad=1; }
	done <"$PIN_FILE"
	[ "$(wc -l <"$PIN_FILE")" -eq 7 ] || { echo "pinned: CHANGED (expected 7 entries, file has $(wc -l <"$PIN_FILE"))"; bad=1; }
	[ $bad = 0 ] && echo "pinned: ok"
	exit $bad
	;;
*)
	sed -n '2,5p' "$0"
	exit 2
	;;
esac
