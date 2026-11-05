import sys
p = sys.argv[1] + '/ghost.go'
s = open(p).read()
def sub(old, new, n=1):
    global s
    if s.count(old) != n:
        sys.exit(f'expected {n} of {old[:70]!r}, found {s.count(old)}')
    s = s.replace(old, new)

# (b) Bloom positions never use bit 63 of words 1-7: a stray bit there would make an entry word look frozen.
sub('''	ghBloomBits = (ghWords - 1) * 64 // words 1-7, all 64 bits''',
    '''	ghBloomBits = (ghWords - 1) * 63 // words 1-7, bits 0-62 (bit 63 stays the freeze bit)''')
sub('''// ghBloomHas: every position of fp is set in a Bloom bucket's words line
// (line[0] is word 0).
func ghBloomHas(line *[ghWords]uint64, fp uint64) bool {
	for _, p := range ghBloomPos(fp) {
		if line[1+p/64]>>(p%64)&1 == 0 {''', '''// ghBloomHas: every position of fp is set in a Bloom bucket's words line
// (line[0] is word 0). Position p is bit p%63 of word 1+p/63: bit 63 of a
// word is never a position, so a bit set late (an add that outlived a sweep
// of its bucket) can't leave an entry bucket's word looking frozen.
func ghBloomHas(line *[ghWords]uint64, fp uint64) bool {
	for _, p := range ghBloomPos(fp) {
		if line[1+p/63]>>(p%63)&1 == 0 {''')
sub('''		member := true
		for _, p := range pos {
			if atomic.LoadUint64(&g.words[base+1+int(p/64)])>>(p%64)&1 == 0 {
				member = false
				break
			}
		}
		e := w0 & ghLane0''', '''		member := true
		for _, p := range pos {
			if atomic.LoadUint64(&g.words[base+1+int(p/63)])>>(p%63)&1 == 0 {
				member = false
				break
			}
		}
		e := w0 & ghLane0''')
# (a) the summary commits only at the epoch it was decoded against
sub('''		nw := ghTop | ghEntry(0, c, esl)
		if nw != w0 && !atomic.CompareAndSwapUint64(&g.words[base], w0, nw) {
			continue
		}
		break
	}
	for _, p := range pos {
		w := &g.words[base+1+int(p/64)]
		for {
			old := atomic.LoadUint64(w)
			if old>>(p%64)&1 != 0 || atomic.CompareAndSwapUint64(w, old, old|1<<(p%64)) {''', '''		nw := ghTop | ghEntry(0, c, esl)
		if nw != w0 && !(g.epoch.Load() == ep && atomic.CompareAndSwapUint64(&g.words[base], w0, nw)) {
			continue // as add's writes: committed only at the epoch its slices were decoded against
		}
		break
	}
	for _, p := range pos {
		w := &g.words[base+1+int(p/63)]
		for {
			old := atomic.LoadUint64(w)
			if old>>(p%63)&1 != 0 || atomic.CompareAndSwapUint64(w, old, old|1<<(p%63)) {''')
# (c) a conversion sums the entries that share a fingerprint (one key's two entries, or two keys': both bounded)
sub('''	var nl [ghWords]uint64
	c, esl, members := n, stamp(sl, ep), uint64(1)
	put := func(f uint64) {
		for _, p := range ghBloomPos(f) {
			nl[1+p/64] |= 1 << (p % 64)
		}
	}
	put(fp)
	for wi := range ghWords {
		k := 0
		if wi == 0 {
			k = 1
		}
		for ; k < ghPerWord; k++ {
			e := line[wi] >> (uint(k) * ghEntryBits) & ghEntryMask
			if e == 0 || !g.live(g.real(e, ep), g.horizon, now) {
				continue
			}
			put(ghFP(e))
			c, esl, members = max(c, ghCnt(e)), max(esl, g.real(e, ep)), members+1
		}
	}''', '''	// Every live entry and the newcomer, with the count of each
	// fingerprint summed over them: a key with two entries here (a race of
	// two of its spills) must not read the larger alone.
	var fps, cnts [ghEntries + 1]uint64
	fps[0], cnts[0] = fp, n
	members, esl := 1, stamp(sl, ep)
	for wi := range ghWords {
		k := 0
		if wi == 0 {
			k = 1
		}
		for ; k < ghPerWord; k++ {
			e := line[wi] >> (uint(k) * ghEntryBits) & ghEntryMask
			if e == 0 || !g.live(g.real(e, ep), g.horizon, now) {
				continue
			}
			fps[members], cnts[members] = ghFP(e), ghCnt(e)
			members++
			esl = max(esl, g.real(e, ep))
		}
	}
	var nl [ghWords]uint64
	c := uint64(0)
	for i := range members {
		sum := uint64(0)
		for j := range members {
			if fps[j] == fps[i] {
				sum += cnts[j]
			}
		}
		c = max(c, min(sum, ghCntMax))
		for _, p := range ghBloomPos(fps[i]) {
			nl[1+p/63] |= 1 << (p % 63)
		}
	}''')
sub('''	g.floored.Add(members)
	return true''', '''	g.floored.Add(uint64(members))
	return true''')
open(p, 'w').write(s)
print('ok')
