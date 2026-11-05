import sys
p = sys.argv[1] + '/ghost.go'
s = open(p).read()
def sub(old, new):
    global s
    if s.count(old) != 1:
        sys.exit(f'expected 1 of {old[:70]!r}, found {s.count(old)}')
    s = s.replace(old, new)
sub('''	for wi := 1; wi < ghWords; wi++ {
		atomic.StoreUint64(&g.words[base+wi], nl[wi])
	}''', '''	// Every word of a Bloom bucket keeps bit 63: an add that scanned the
	// bucket as an entry bucket and loads one of its words after the
	// conversion sees no entry word there (as a frozen one) and looks
	// again, instead of writing an entry into the filter's bits.
	for wi := 1; wi < ghWords; wi++ {
		atomic.StoreUint64(&g.words[base+wi], nl[wi]|ghTop)
	}''')
sub('''	ghTop       = 1 << 63            // word 0: a Bloom bucket (summary in lane 0), or frozen (lane 0 empty); other words: frozen''',
    '''	ghTop       = 1 << 63            // word 0: a Bloom bucket (summary in lane 0), or frozen (lane 0 empty); other words: frozen, or a Bloom bucket's''')
open(p, 'w').write(s)
print('ok')
