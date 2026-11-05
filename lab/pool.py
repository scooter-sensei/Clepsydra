import sys, math, collections
def wilson(k, n, z=1.96):
    if n == 0: return (0, 0)
    p = k / n; d = 1 + z*z/n
    c = (p + z*z/(2*n)) / d; h = z*math.sqrt(p*(1-p)/n + z*z/(4*n*n)) / d
    return (max(0, c-h)*100, min(1, c+h)*100)
agg = collections.defaultdict(lambda: [0]*8)
for line in open(sys.argv[1]):
    f = line.split()
    arm, fl = f[0], f[2]
    a = agg[(arm, fl)]
    a[0] += int(f[4]); a[1] += int(f[5]); a[2] += int(f[7]); a[3] += int(f[8])
    a[4] += int(f[10]); a[5] += float(f[13]); a[6] += 1
order = ['heavy1x','heavy2x','heavy4x','heavy8x','heavy16x','light16x']
arms = sorted({k[0] for k in agg}, key=lambda x: (x != 'base', x))
print(f"{'flood':9} {'arm':5} {'false-allow':>12} {'false-deny % [Wilson 95%]':>30} {'upperlow>=4':>11} {'abserr':>7}")
for fl in order:
    for arm in arms:
        a = agg.get((arm, fl))
        if not a: continue
        lo, hi = wilson(a[2], a[3])
        print(f"{fl:9} {arm:5} {a[0]:>5}/{a[1]:<6} {100*a[2]/a[3]:>8.3f}% [{lo:.3f}, {hi:.3f}] {a[4]:>11} {a[5]/a[6]:>7.3f}")
