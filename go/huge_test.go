package temporalfilter

import (
	"testing"
	"unsafe"
)

// TestHugeWordsShape: hugeWords returns alignedWords' shape (length and
// capacity n, 64-byte aligned, zeroed) at every size, and on Linux a slice of
// a megabyte or more starts on a 2 MB boundary, where its huge pages begin.
func TestHugeWordsShape(t *testing.T) {
	for _, n := range []int{8, 1000, 1 << 17, 1<<17 + 3, 1 << 20} {
		w := hugeWords(n)
		if len(w) != n || cap(w) != n {
			t.Fatalf("n %d: len %d cap %d", n, len(w), cap(w))
		}
		addr := uintptr(unsafe.Pointer(&w[0]))
		if addr%64 != 0 {
			t.Fatalf("n %d: address %#x not 64-byte aligned", n, addr)
		}
		if hugeOn && n*8 >= 1<<20 && addr%(2<<20) != 0 {
			t.Fatalf("n %d: address %#x not 2 MB-aligned", n, addr)
		}
		for i, x := range w {
			if x != 0 {
				t.Fatalf("n %d: word %d is %#x", n, i, x)
			}
		}
	}
}
