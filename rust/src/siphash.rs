//! The reference's `internal/siphash`: SipHash-2-4 behind `Config::key`. And
//! SipHash-1-3, the standard library's hash, under a random key per filter,
//! for hashing without one: std's own hasher takes any input in pieces and is
//! not inlined whole, which a touch of an 8-byte key pays for.

use std::hash::{BuildHasher, RandomState};

/// A 128-bit SipHash key.
#[derive(Clone, Copy, Default)]
pub(crate) struct Key {
    k0: u64,
    k1: u64,
}

#[inline(always)]
fn sip_round(v: &mut [u64; 4]) {
    v[0] = v[0].wrapping_add(v[1]);
    v[1] = v[1].rotate_left(13) ^ v[0];
    v[0] = v[0].rotate_left(32);
    v[2] = v[2].wrapping_add(v[3]);
    v[3] = v[3].rotate_left(16) ^ v[2];
    v[0] = v[0].wrapping_add(v[3]);
    v[3] = v[3].rotate_left(21) ^ v[0];
    v[2] = v[2].wrapping_add(v[1]);
    v[1] = v[1].rotate_left(17) ^ v[2];
    v[2] = v[2].rotate_left(32);
}

/// sip_word takes message word m, in C rounds.
#[inline(always)]
fn sip_word<const C: usize>(v: &mut [u64; 4], m: u64) {
    v[3] ^= m;
    for _ in 0..C {
        sip_round(v);
    }
    v[0] ^= m;
}

/// sip_finish takes the last word, then D rounds: SipHash-C-D's end.
#[inline(always)]
fn sip_finish<const C: usize, const D: usize>(mut v: [u64; 4], last: u64) -> u64 {
    sip_word::<C>(&mut v, last);
    v[2] ^= 0xff;
    for _ in 0..D {
        sip_round(&mut v);
    }
    v[0] ^ v[1] ^ v[2] ^ v[3]
}

impl Key {
    /// NewKey: the key's 16 bytes, little-endian.
    pub(crate) fn new(k: &[u8; 16]) -> Key {
        Key { k0: u64::from_le_bytes(k[..8].try_into().unwrap()), k1: u64::from_le_bytes(k[8..].try_into().unwrap()) }
    }

    /// A random key: 128 bits from the standard library's keyed hash under
    /// its own random key (`RandomState`, whose keys can't be read).
    pub(crate) fn random() -> Key {
        let r = RandomState::new();
        Key { k0: r.hash_one(0u64), k1: r.hash_one(1u64) }
    }

    /// The key's two words.
    #[cfg(test)]
    pub(crate) fn words(&self) -> (u64, u64) {
        (self.k0, self.k1)
    }

    #[inline(always)]
    fn init(&self) -> [u64; 4] {
        [self.k0 ^ 0x736f6d6570736575, self.k1 ^ 0x646f72616e646f6d, self.k0 ^ 0x6c7967656e657261, self.k1 ^ 0x7465646279746573]
    }

    /// HashString: SipHash-2-4 of the key's bytes.
    pub(crate) fn hash_string(&self, s: &[u8]) -> u64 {
        self.bytes::<2, 4>(s)
    }

    /// SipHash-1-3 of the key's bytes, as std's hasher gives.
    pub(crate) fn hash13_string(&self, s: &[u8]) -> u64 {
        self.bytes::<1, 3>(s)
    }

    /// SipHash-1-3 of x's 8 little-endian bytes.
    #[inline(always)]
    pub(crate) fn hash13_uint64(&self, x: u64) -> u64 {
        let mut v = self.init();
        sip_word::<1>(&mut v, x);
        sip_finish::<1, 3>(v, 8 << 56)
    }

    /// SipHash-C-D of the key's bytes.
    #[inline(always)]
    fn bytes<const C: usize, const D: usize>(&self, s: &[u8]) -> u64 {
        let mut v = self.init();
        let n = s.len();
        let mut b = s;
        while b.len() >= 8 {
            sip_word::<C>(&mut v, u64::from_le_bytes(b[..8].try_into().unwrap()));
            b = &b[8..];
        }
        let mut last = (n as u64) << 56;
        for (i, &c) in b.iter().enumerate() {
            last |= u64::from(c) << (8 * i);
        }
        sip_finish::<C, D>(v, last)
    }

    /// HashUint64: SipHash-2-4 of x's 8 little-endian bytes.
    #[inline]
    pub(crate) fn hash_uint64(&self, x: u64) -> u64 {
        let mut v = self.init();
        sip_word::<2>(&mut v, x);
        sip_finish::<2, 4>(v, 8 << 56)
    }

    /// HashUint64s: out[i] = hash_uint64(keys[i]). (The reference hashes 8
    /// keys at once with AVX-512F; one at a time here, the same results.)
    pub(crate) fn hash_uint64s(&self, keys: &[u64], out: &mut [u64]) {
        let out = &mut out[..keys.len()];
        for (o, &k) in out.iter_mut().zip(keys) {
            *o = self.hash_uint64(k);
        }
    }
}
