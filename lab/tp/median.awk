# lab/tp/median.awk: pair.sh's lines (any number of readings files) summed up. Per <a> <b> <pass> <flood>: the
# pairs, the median ratio, min-max, and the pairs at or above 1.00; per <a> <b> <pass>: G, the geometric mean of
# its floods' medians, with the number of floods it covers.
#   awk -f lab/tp/median.awk lab/tp/readings/s0-base.txt
{
	r = $NF
	sub(/^ratio=/, "", r)
	k = $1 SUBSEP $2 SUBSEP $4 SUBSEP $3
	if (!(k in n)) {
		order[++keys] = k
	}
	v[k, ++n[k]] = r + 0
	if (r + 0 >= 1) {
		ge[k]++
	}
}
function median(k, m, i, j, t, a) {
	m = n[k]
	for (i = 1; i <= m; i++) {
		a[i] = v[k, i]
	}
	for (i = 2; i <= m; i++) {
		t = a[i]
		for (j = i - 1; j >= 1 && a[j] > t; j--) {
			a[j + 1] = a[j]
		}
		a[j + 1] = t
	}
	lo = a[1]
	hi = a[m]
	return m % 2 ? a[(m + 1) / 2] : (a[m / 2] + a[m / 2 + 1]) / 2
}
END {
	for (i = 1; i <= keys; i++) {
		k = order[i]
		split(k, f, SUBSEP)
		med = median(k)
		printf "%s %s %s %-8s pairs=%d median=%.4f min=%.4f max=%.4f ge1=%d\n", f[1], f[2], f[3], f[4], n[k], med, lo, hi, ge[k] + 0
		g = f[1] SUBSEP f[2] SUBSEP f[3]
		if (!(g in gn)) {
			gorder[++gkeys] = g
		}
		gn[g]++
		gl[g] += log(med)
	}
	for (i = 1; i <= gkeys; i++) {
		g = gorder[i]
		split(g, f, SUBSEP)
		printf "%s %s %s G=%.4f floods=%d\n", f[1], f[2], f[3], exp(gl[g] / gn[g]), gn[g]
	}
}
