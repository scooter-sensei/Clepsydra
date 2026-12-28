//! go/internal/siphash: siphash_test.go, batch_test.go.

use super::check::*;
use crate::siphash::Key;
use crate::slots::*;

#[test]
fn TestSipHashVectors() {
    let t = T::new("TestSipHashVectors");
    let key: [u8; 16] = std::array::from_fn(|i| i as u8);
    let k = Key::new(&key);
    let msg: [u8; 15] = std::array::from_fn(|i| i as u8);
    // Reference outputs from the SipHash paper and its test vectors.
    for (n, want) in [(0usize, 0x726fdb47dd0e0e31u64), (15, 0xa129ca6149be45e5)] {
        let got = k.hash_string(&msg[..n]);
        if got != want {
            errorf!(t, "siphash({n} bytes) = {got:#x}, want {want:#x}");
        }
    }
    for x in [0u64, 1, 0x0706050403020100, !0] {
        if k.hash_uint64(x) != k.hash_string(&x.to_le_bytes()) {
            errorf!(t, "uint64({x:#x}) differs from the byte path");
        }
    }
}

/// TestHashUint64sMatches: HashUint64s equals HashUint64 on every batch
/// length 0-130 and on 1M keys in batches of random lengths, under random
/// keys. (The reference runs it through hash8x, where the CPU has AVX-512,
/// and with it off; the port hashes one key at a time: one pass.)
#[test]
fn TestHashUint64sMatches() {
    let t = T::new("TestHashUint64sMatches");
    logf!(t, "AVX-512F: false (the port's batch hash takes one key at a time)");
    let mut x = 0x13198a2e03707344u64;
    let mut next = || {
        x ^= x << 13;
        x ^= x >> 7;
        x ^= x << 17;
        x
    };
    let (mut keys, mut out) = ([0u64; 130], [0u64; 130]);
    let mut total = 0usize;
    let mut c = 0usize;
    while total < 1_000_000 {
        let mut kb = [0u8; 16];
        kb[..8].copy_from_slice(&next().to_le_bytes());
        kb[8..].copy_from_slice(&next().to_le_bytes());
        let k = Key::new(&kb);
        let mut n = c % 131; // every length 0-130 first, then the same again
        if c > 131 {
            n = (next() % 131) as usize;
        }
        for key in &mut keys[..n] {
            *key = next();
        }
        out.fill(0xdeadbeef);
        k.hash_uint64s(&keys[..n], &mut out);
        for i in 0..n {
            let want = k.hash_uint64(keys[i]);
            if out[i] != want {
                fatalf!(t, "batch of {n}, key {i} ({:#x}): {:#x}, want {want:#x}", keys[i], out[i]);
            }
        }
        for (i, &o) in out.iter().enumerate().skip(n) {
            if o != 0xdeadbeef {
                fatalf!(t, "batch of {n}: out[{i}] written");
            }
        }
        total += n;
        c += 1;
    }
}

/// TestSipHash13MatchesStd: the unkeyed hash is SipHash-1-3, as the standard
/// library's RandomState is. Under the all-zero key it equals DefaultHasher
/// (std's SipHash-1-3 under that key) on integers and on every string length
/// 0-64; under other keys the integer path equals the string path.
#[test]
fn TestSipHash13MatchesStd() {
    use std::hash::{DefaultHasher, Hasher};
    let t = T::new("TestSipHash13MatchesStd");
    let std13 = |b: &[u8]| {
        let mut h = DefaultHasher::new();
        h.write(b);
        h.finish()
    };
    let zero = Key::new(&[0; 16]);
    let mut xs: Vec<u64> = vec![0, 1, 0x0706050403020100, 1 << 40, !0];
    xs.extend((0..64).map(|b| 1u64 << b));
    xs.extend((0..100_000).map(mix64));
    for &x in &xs {
        let (got, want) = (zero.hash13_uint64(x), std13(&x.to_le_bytes()));
        if got != want {
            fatalf!(t, "siphash13({x:#x}) = {got:#x}, std's {want:#x}");
        }
    }
    let msg: [u8; 64] = std::array::from_fn(|i| (i * 37 + 200) as u8);
    for n in 0..=64 {
        let (got, want) = (zero.hash13_string(&msg[..n]), std13(&msg[..n]));
        if got != want {
            fatalf!(t, "siphash13({n} bytes) = {got:#x}, std's {want:#x}");
        }
    }
    for i in 0..1000u64 {
        let mut kb = [0u8; 16];
        kb[..8].copy_from_slice(&mix64(2 * i).to_le_bytes());
        kb[8..].copy_from_slice(&mix64(2 * i + 1).to_le_bytes());
        let k = Key::new(&kb);
        for &x in &xs[..100] {
            if k.hash13_uint64(x) != k.hash13_string(&x.to_le_bytes()) {
                fatalf!(t, "key {i}: uint64({x:#x}) differs from the byte path");
            }
        }
    }
}

/// TestSipHash13Key: both words of the key reach the hash: flipping any of
/// its 128 bits changes about half of the output's 64.
#[test]
fn TestSipHash13Key() {
    let t = T::new("TestSipHash13Key");
    for bit in 0..128usize {
        let mut flips = 0;
        for i in 0..200u64 {
            let mut kb = [0u8; 16];
            kb[..8].copy_from_slice(&mix64(2 * i).to_le_bytes());
            kb[8..].copy_from_slice(&mix64(2 * i + 1).to_le_bytes());
            let a = Key::new(&kb).hash13_uint64(i);
            kb[bit / 8] ^= 1 << (bit % 8);
            flips += (a ^ Key::new(&kb).hash13_uint64(i)).count_ones();
        }
        let mean = f64::from(flips) / 200.0;
        if !(30.0..34.0).contains(&mean) {
            errorf!(t, "key bit {bit} flips {mean} output bits, want about 32");
        }
    }
}

/// TestSeedPerFilter: every unkeyed filter hashes under a secret key of its
/// own, on one thread and across threads, and both words of it are drawn.
#[test]
fn TestSeedPerFilter() {
    let t = T::new("TestSeedPerFilter");
    let hashes = || -> Vec<(u64, u64, u64)> {
        (0..64)
            .map(|_| {
                let f = crate::Filter::new(crate::Config { capacity: 10, horizon: MINUTE, ..crate::Config::default() }).expect("a filter");
                let (k0, k1) = f.seed.words();
                (k0, k1, f.hash_uint64(7))
            })
            .collect()
    };
    let mut all = hashes();
    let other = std::thread::spawn(hashes).join().expect("the thread");
    all.extend(other);
    for (name, mut v) in
        [("k0", all.iter().map(|x| x.0).collect::<Vec<_>>()), ("k1", all.iter().map(|x| x.1).collect()), ("hash", all.iter().map(|x| x.2).collect())]
    {
        v.extend(if name == "k1" { all.iter().map(|x| x.0).collect() } else { Vec::new() });
        let n = v.len();
        v.sort_unstable();
        v.dedup();
        if v.len() != n {
            errorf!(t, "{name}: {} of {n} distinct", v.len());
        }
    }
}

/// TestUnkeyedStringIsItsBytes: without Config.Key, as with it, a string of 8
/// bytes hashes as the integer they spell.
#[test]
fn TestUnkeyedStringIsItsBytes() {
    let t = T::new("TestUnkeyedStringIsItsBytes");
    let f = crate::Filter::new(crate::Config { capacity: 10, horizon: MINUTE, ..crate::Config::default() }).expect("a filter");
    if f.hash("clepsydr") != f.hash_uint64(u64::from_le_bytes(*b"clepsydr")) {
        errorf!(t, "the string path differs from the integer path");
    }
}

/// TestUnkeyedHashSpread: the fields the filter cuts from an unkeyed hash
/// (line, fingerprint, tag, claim stripe, decay bits) are uniform, singly and
/// in pairs, over structured keys, under 20 fixed seeds: chi-square within 6.5
/// standard deviations.
#[test]
fn TestUnkeyedHashSpread() {
    let t = T::new("TestUnkeyedHashSpread");
    const N: u64 = 1 << 16;
    type Keys = fn(u64) -> u64;
    let kinds: [(&str, Keys); 5] = [
        ("counter", |i| i),
        ("high counter", |i| i + (1 << 40)),
        ("shifted", |i| i << 48),
        ("stride 4096", |i| i << 12),
        ("byte-swapped", u64::swap_bytes),
    ];
    for seed in 0..20 {
        let mut kb = [0u8; 16];
        kb[..8].copy_from_slice(&mix64(2 * seed).to_le_bytes());
        kb[8..].copy_from_slice(&mix64(2 * seed + 1).to_le_bytes());
        let cfg = crate::Config { capacity: 7000, horizon: MINUTE, ..crate::Config::default() };
        let f = crate::Filter::with(cfg, |c| c.seed = Key::new(&kb)).expect("a filter");
        for (kind, key) in kinds {
            let hs: Vec<u64> = (0..N).map(|i| f.hash_uint64(key(i))).collect();
            type Field<'a> = (&'a str, Box<dyn Fn(u64) -> u64 + 'a>, u64);
            let fields: [Field<'_>; 5] = [
                ("line", Box::new(|h| f.primary(h) * 32 / f.lines), 32),
                ("fingerprint", Box::new(|h| fingerprint(h) & 31), 32),
                ("tag", Box::new(|h| tag(h) & 31), 32),
                ("stripe", Box::new(|h| h >> 59), 32),
                ("decay", Box::new(|h| h & 31), 32),
            ];
            for a in 0..fields.len() {
                for b in a..fields.len() {
                    let ((na, fa, ka), (nb, fb, kb)) = (&fields[a], &fields[b]);
                    let cells = if a == b { *ka } else { ka * kb };
                    let mut c = vec![0u64; cells as usize];
                    for &h in &hs {
                        c[(if a == b { fa(h) } else { fa(h) * kb + fb(h) }) as usize] += 1;
                    }
                    // (a line cell holds a whole number of lines, so its share is counted, not assumed)
                    let share = |cell: u64| -> f64 {
                        let of_line = |g: u64| (0..f.lines).filter(|l| l * 32 / f.lines == g).count() as f64 / f.lines as f64;
                        match (a == b, *na) {
                            (true, "line") => of_line(cell),
                            (false, "line") => of_line(cell / kb) / *kb as f64,
                            _ => 1.0 / cells as f64,
                        }
                    };
                    let chi: f64 = c
                        .iter()
                        .enumerate()
                        .map(|(i, &n)| {
                            let e = N as f64 * share(i as u64);
                            (n as f64 - e).powi(2) / e
                        })
                        .sum();
                    let df = (cells - 1) as f64;
                    if (chi - df) / (2.0 * df).sqrt() > 6.5 {
                        errorf!(t, "seed {seed}, {kind}, {na} x {nb}: chi-square {chi:.0}, {df} degrees");
                    }
                }
            }
        }
    }
}
