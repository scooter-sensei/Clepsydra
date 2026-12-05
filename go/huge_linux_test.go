//go:build linux

package temporalfilter

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"
)

// thpMode reads the kernel's transparent huge page mode: "always", "madvise" or "never" ("" if unreadable).
func thpMode() string {
	b, err := os.ReadFile("/sys/kernel/mm/transparent_hugepage/enabled")
	if err != nil {
		return ""
	}
	s := string(b)
	if i := strings.IndexByte(s, '['); i >= 0 {
		if j := strings.IndexByte(s[i:], ']'); j > 0 {
			return s[i+1 : i+j]
		}
	}
	return ""
}

// vmstat reads one /proc/vmstat counter (-1 if missing).
func vmstat(name string) int64 {
	f, err := os.Open("/proc/vmstat")
	if err != nil {
		return -1
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if k, v, ok := strings.Cut(s.Text(), " "); ok && k == name {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return -1
}

// anonHugeKB sums AnonHugePages over the VMAs that overlap [lo, hi) in /proc/self/smaps.
func anonHugeKB(t *testing.T, lo, hi uintptr) int {
	f, err := os.Open("/proc/self/smaps")
	if err != nil {
		t.Skipf("no smaps: %v", err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	in, kb := false, 0
	for s.Scan() {
		l := s.Text()
		if r, _, ok := strings.Cut(l, " "); ok && !strings.HasSuffix(r, ":") {
			if a, b, ok := strings.Cut(r, "-"); ok {
				x, e1 := strconv.ParseUint(a, 16, 64)
				y, e2 := strconv.ParseUint(b, 16, 64)
				if e1 == nil && e2 == nil {
					in = uintptr(x) < hi && uintptr(y) > lo
					continue
				}
			}
		}
		if v, ok := strings.CutPrefix(l, "AnonHugePages:"); ok && in {
			n, _ := strconv.Atoi(strings.Fields(v)[0])
			kb += n
		}
	}
	return kb
}

var hugeSink [][]byte

// hugeChild runs the calling test again in a child process of the test binary, whose heap holds no other test's
// tables (smaps counts huge pages per mapping, and a neighbor's advised table could share the mapping), and
// reports its result. It returns false in the child, which then runs the test's body.
func hugeChild(t *testing.T) bool {
	t.Helper()
	if os.Getenv("TF_HUGE_CHILD") == t.Name() {
		return false
	}
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	cmd.Env = append(os.Environ(), "TF_HUGE_CHILD="+t.Name())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	if bytes.Contains(out, []byte("--- SKIP")) {
		t.Skipf("child skipped:\n%s", out)
	}
	if !bytes.Contains(out, []byte("--- PASS: "+t.Name())) {
		t.Fatalf("child ran no test:\n%s", out)
	}
	return true
}

// TestHugeWordsLastPage: a table that ends just past a huge page boundary has its last, partial huge page on a
// huge page too, wherever its buffer starts (with one huge page of slack, only a buffer starting within 8 KB of
// a boundary would have room for it).
func TestHugeWordsLastPage(t *testing.T) {
	if m := thpMode(); m != "madvise" && m != "always" {
		t.Skipf("transparent huge pages %q", m)
	}
	if hugeChild(t) {
		return
	}
	const n = (hugePage + 8<<10) / 8 // 2 MB and 8 KB: two huge pages
	fallback := vmstat("thp_fault_fallback")
	w := hugeWords(n)
	for i := range w {
		w[i] = uint64(i) | 1
	}
	if vmstat("thp_fault_fallback") != fallback {
		t.Skip("the kernel fell back to base pages: no test")
	}
	lo := uintptr(unsafe.Pointer(&w[0]))
	if got := anonHugeKB(t, lo, lo+2*hugePage); got < 2*hugePage>>10 {
		t.Fatalf("%d of %d KB on huge pages", got, 2*hugePage>>10)
	}
	runtime.KeepAlive(w)
}

// TestHugeWordsReusedSpan: a big table whose memory the heap reuses (it arrives zeroed, so already resident in
// base pages) still ends up on huge pages once its words are written, as a fresh one does. It runs in a child
// process of the test binary, whose heap holds no other test's tables: smaps counts huge pages per mapping, and
// a neighbor's advised table could share the mapping.
func TestHugeWordsReusedSpan(t *testing.T) {
	if m := thpMode(); m != "madvise" && m != "always" {
		t.Skipf("transparent huge pages %q", m)
	}
	if hugeChild(t) {
		return
	}
	for range 64 { // 256 MB written, dropped and collected: the next big allocation reuses some of it
		x := make([]byte, 4<<20)
		for i := 0; i < len(x); i += 4096 {
			x[i] = 1
		}
		hugeSink = append(hugeSink, x)
	}
	hugeSink = nil
	runtime.GC()
	runtime.GC()
	fallback := vmstat("thp_fault_fallback")
	const n = 8 << 20 / 8
	w := hugeWords(n)
	for i := range w {
		w[i] = uint64(i) | 1
	}
	if vmstat("thp_fault_fallback") != fallback {
		t.Skip("the kernel fell back to base pages: no test")
	}
	lo := (uintptr(unsafe.Pointer(&w[0])) + hugePage - 1) / hugePage * hugePage
	hi := (uintptr(unsafe.Pointer(&w[0])) + n*8) / hugePage * hugePage
	if got, want := anonHugeKB(t, lo, hi), int(hi-lo)>>10; got < want {
		t.Fatalf("%d of %d KB on huge pages", got, want)
	}
	runtime.KeepAlive(w)
}
