import sys
d = sys.argv[1]
p = d + '/ghost.go'
s = open(p).read()
def sub(old, new):
    global s
    if s.count(old) != 1:
        sys.exit(f'expected 1 of {old[:60]!r}, found {s.count(old)}')
    s = s.replace(old, new)
# bloomAdd summary write
sub('''		nw := ghTop | ghEntry(0, c, esl)
		if nw != w0 && !(g.epoch.Load() == ep && atomic.CompareAndSwapUint64(&g.words[base], w0, nw)) {
			continue // as add's writes: committed only at the epoch its slices were decoded against
		}
		break''', '''		nw := ghTop | ghEntry(0, c, esl)
		if nw != w0 && !(g.epoch.Load() == ep && atomic.CompareAndSwapUint64(&g.words[base], w0, nw)) {
			continue // as add's writes: committed only at the epoch its slices were decoded against
		}
		labTrace(base, 1, sl, ep, g.epoch.Load(), w0, nw)
		break''')
sub('''	atomic.StoreUint64(&g.words[base], ghTop|ghEntry(0, c, esl))
	g.floored.Add(uint64(members))''', '''	atomic.StoreUint64(&g.words[base], ghTop|ghEntry(0, c, esl))
	labTrace(base, 2, sl, ep, g.epoch.Load(), w0, ghTop|ghEntry(0, c, esl))
	g.floored.Add(uint64(members))''')
sub('''						for wi := 1; wi < ghWords; wi++ {
							atomic.StoreUint64(&g.words[i+wi], 0)
						}
						atomic.StoreUint64(&g.words[i], 0)''', '''						for wi := 1; wi < ghWords; wi++ {
							atomic.StoreUint64(&g.words[i+wi], 0)
						}
						atomic.StoreUint64(&g.words[i], 0)
						labTrace(i, 3, ns, ep, ns+1, w0, 0)''')
s += '''
// labTrace records a write of a bucket's word 0 (lab only).
type labEvent struct{ base, kind, sl, ep, epAfter, old, new uint64 }

var (
	labEvents [1 << 16]labEvent
	labNext   atomic.Uint64
	labOn     atomic.Bool
)

func labTrace(base, kind, sl, ep, epAfter, old, nw uint64) {
	if !labOn.Load() {
		return
	}
	i := labNext.Add(1) - 1
	labEvents[i%(1<<16)] = labEvent{uint64(base), kind, sl, ep, epAfter, old, nw}
}
'''
s = s.replace('labTrace(base, 1, sl, ep', 'labTrace(uint64(base), 1, sl, ep').replace('labTrace(base, 2, sl, ep', 'labTrace(uint64(base), 2, sl, ep').replace('labTrace(i, 3, ns', 'labTrace(uint64(i), 3, ns')
s = s.replace('func labTrace(base, kind', 'func labTrace(base, kind').replace('labEvent{uint64(base), kind', 'labEvent{base, kind')
open(p, 'w').write(s)

t = d + '/lab_ghostdbg_test.go'
u = open(t).read()
u = u.replace('''	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))''', '''	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	labOn.Store(true)
	defer labOn.Store(false)''')
u = u.replace('''						if up < n && dumped.Add(1) <= 6 {''', '''						if up < n && dumped.Add(1) <= 1 {
							bases, _, _ := g.slot(r.id)
							end := labNext.Load()
							for j := end - min(end, 1<<15); j < end; j++ {
								ev := labEvents[j%(1<<16)]
								if ev.base == uint64(bases[0]) && j+40 > end-min(end, 400) {
									t.Logf(" ev %d kind %d sl %d ep %d epAfter %d old %x new %x", j, ev.kind, ev.sl, ev.ep, ev.epAfter, ev.old&0x7f, ev.new&0x7f)
								}
							}''')
open(t, 'w').write(u)
print('ok')
