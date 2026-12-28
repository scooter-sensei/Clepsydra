#!/bin/bash
# lab/tp/inl.sh <tree-go-dir> <list>: which of the list's call sites the package's regrow build (tfdrip,tfregrow)
# inlines. <list> lines are "<caller> <callee>": the caller as Recv.Name or Name (the function the call sits in),
# the callee as the compiler's -m output names it ((*Filter).slotWords, mix64). Prints "missing <caller> <callee>"
# for each one not inlined there and exits 1 if any is, else prints ok.
#   lab/tp/inl.sh <tree-go-dir> --dump [pgo-file]: every "<caller> <callee>" the build inlines, sorted, once each
#   (with a profile when given): what the list is made from.
# The compiler's diagnostics come from a fresh build cache (a cached build prints none), so a run takes a minute
# or two.
set -u
[ $# -ge 2 ] || { sed -n '2,10p' "$0"; exit 2; }
tree=$1 list=$2 pgo=${3:-}
if [ "$list" != --dump ]; then
	[ -r "$list" ] || { echo "inl: no list $list"; exit 2; }
	list=$(cd "$(dirname "$list")" && pwd)/$(basename "$list")
	grep -qv '^#' "$list" || { echo "inl: empty list $list"; exit 2; }
fi
export PATH=$HOME/sdk/go1.24.7/bin:$PATH GOTOOLCHAIN=local CGO_ENABLED=0
cd "$tree" || exit 2
cache=$(mktemp -d)
trap 'rm -rf "$cache"' EXIT
flags=(-tags=tfdrip,tfregrow -gcflags=-m=2)
if [ "$list" = --dump ] && [ -n "$pgo" ]; then
	flags+=(-pgo="$pgo")
fi
# The functions' first lines, per file: "<file> <line> <name>".
idx=$(for f in *.go; do
	case $f in *_test.go) continue ;; esac
	grep -n '^func ' "$f" | sed -E 's/^([0-9]+):func (\([A-Za-z0-9_]+ \*?([A-Za-z0-9_]+)(\[[^]]*\])?\) )?([A-Za-z0-9_]+).*/\1 \3 \5/' |
		awk -v f="$f" '{ if (NF == 3) print f, $1, $2 "." $3; else print f, $1, $2 }'
done)
pairs=$(GOCACHE=$cache go build "${flags[@]}" -o /dev/null . 2>&1 | grep -E '^\./[a-z0-9_]+\.go:[0-9]+:[0-9]+: inlining call to ' |
	awk -v idx="$idx" '
	BEGIN {
		n = split(idx, l, "\n")
		for (i = 1; i <= n; i++) {
			split(l[i], t, " ")
			k = ++cnt[t[1]]
			start[t[1], k] = t[2] + 0
			name[t[1], k] = t[3]
		}
	}
	{
		split($1, p, ":")
		file = substr(p[1], 3)
		line = p[2] + 0
		callee = $0
		sub(/.*inlining call to /, "", callee)
		sub(/ .*/, "", callee)
		caller = "?"
		for (k = 1; k <= cnt[file]; k++) {
			if (start[file, k] <= line) {
				caller = name[file, k]
			}
		}
		print caller, callee
	}' | sort -u)
if [ "$list" = --dump ]; then
	echo "$pairs"
	exit 0
fi
miss=0
while read -r caller callee; do
	[ -z "$caller" ] && continue
	case $caller in \#*) continue ;; esac
	if ! grep -qxF "$caller $callee" <<<"$pairs"; then
		echo "missing $caller $callee"
		miss=1
	fi
done <"$list"
[ $miss = 0 ] && echo ok
exit $miss
