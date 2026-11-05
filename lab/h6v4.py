import sys
p = sys.argv[1] + '/ghost.go'
s = open(p).read()
def sub(old, new, n=1):
    global s
    if s.count(old) != n:
        sys.exit(f'{p}: expected {n} of {old[:70]!r}, found {s.count(old)}')
    s = s.replace(old, new)

sub('''// ghFrozen: word 0 w0 is frozen''', '''// A Bloom bucket's word 0: bit 63, the summary's count and slice (mod 4)
// in lane 0, and the summary's slice again, mod 2^42, in bits 21-62. The
// long slice is what reads and writes decode: with a 2-bit slice the word
// held only four values for a saturated count, so an add descheduled
// between its epoch check and its CAS found the same word again four
// slices later and wrote back an old slice over a new one (ABA); the long
// one doesn't repeat within 2^42 slices.
const (
	ghSumShift = ghEntryBits
	ghSumMask  = 1<<42 - 1
)

// ghSum is a Bloom bucket's word 0 for a summary of count c, newest slice sl.
func ghSum(c, sl uint64) uint64 {
	return ghTop | (sl&ghSumMask)<<ghSumShift | ghEntry(0, c, sl)
}

// sumSlice decodes a Bloom bucket's summary slice from word 0 w0 against
// epoch ep (newest slice + 1).
func sumSlice(w0, ep uint64) uint64 {
	cur := ep - 1
	return cur - (cur-w0>>ghSumShift)&ghSumMask
}

// ghFrozen: word 0 w0 is frozen''')

# bloomAdd
sub('''		e := w0 & ghLane0
		c, esl := uint64(0), stamp(sl, ep)
		if g.real(e, ep)+2 >= ep-1 { // the summary is live
			c, esl = ghCnt(e), max(esl, g.real(e, ep))
		}''', '''		e, ss := w0&ghLane0, sumSlice(w0, ep)
		c, esl := uint64(0), stamp(sl, ep)
		if ss+2 >= ep-1 { // the summary is live
			c, esl = ghCnt(e), max(esl, ss)
		}''')
sub('''		nw := ghTop | ghEntry(0, c, esl)
		if nw != w0''', '''		nw := ghSum(c, esl)
		if nw != w0''')
# convert
sub('''	atomic.StoreUint64(&g.words[base], ghTop|ghEntry(0, c, esl))''', '''	atomic.StoreUint64(&g.words[base], ghSum(c, esl))''')
# advance
sub('''					if g.real(w0&ghLane0, ep)+2 < ns && atomic.CompareAndSwapUint64(&g.words[i], w0, ghTop) {''',
    '''					if sumSlice(w0, ep)+2 < ns && atomic.CompareAndSwapUint64(&g.words[i], w0, ghTop) {''')
# estimate
sub('''			if e := w0 & ghLane0; g.live(g.real(e, ep), window, now) && ghBloomHas(&line[bi], fp) {''',
    '''			if e := w0 & ghLane0; g.live(sumSlice(w0, ep), window, now) && ghBloomHas(&line[bi], fp) {''')
# anonLive
sub('''		if w0 := line[bi][0]; ghBloom(w0) && g.live(g.real(w0&ghLane0, ep), window, now) && ghBloomHas(&line[bi], fp) {''',
    '''		if w0 := line[bi][0]; ghBloom(w0) && g.live(sumSlice(w0, ep), window, now) && ghBloomHas(&line[bi], fp) {''')
# stack's floors(), if present
if 'func (g *ghost) floors(' in s:
    sub('''			if !ghBloom(w0) || !g.live(g.real(w0&ghLane0, ep), window, now) {''',
        '''			if !ghBloom(w0) || !g.live(sumSlice(w0, ep), window, now) {''')
assert 'g.real(w0&ghLane0' not in s and 'g.real(e, ep)+2 >= ep-1' not in s
open(p, 'w').write(s)
print('ok', p)
