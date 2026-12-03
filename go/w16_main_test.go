//go:build w16

package temporalfilter

// lab/sw W16: the reach counters (w16.go) reported by the test binary. Each
// process appends its counts to the file TF_W16_REACH names, a line
// every 30 seconds and one at its end, so that a run whose output
// the runner does not keep (a passing package) still leaves its reach, and a
// run that dies leaves its last interim line.

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// w16Head names the build in the lines the process prints.
func w16Head() string {
	off := w16Off
	if off == "" {
		off = "none"
	}
	return fmt.Sprintf("off=%s drip=%v regrow=%v push=%v", off, dripOn, regrowOn, pushOn)
}

// w16Line is the process's reach line, with each counter's count now; end
// is 1 in the process's last line.
func w16Line(end bool) string {
	e := 0
	if end {
		e = 1
	}
	var b strings.Builder
	fmt.Fprintf(&b, "W16 reach: pid=%d end=%d %s", os.Getpid(), e, w16Head())
	for i, name := range w16Names {
		fmt.Fprintf(&b, " %s=%d", name, w16Reach[i].n.Load())
	}
	return b.String()
}

// w16Append adds line to the file TF_W16_REACH names, if it is set, in one
// write.
func w16Append(line string) {
	path := os.Getenv("TF_W16_REACH")
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "W16 reach file: %v\n", err)
		return
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		fmt.Fprintf(os.Stderr, "W16 reach file: %v\n", err)
	}
	f.Close()
}

func TestMain(m *testing.M) {
	fmt.Printf("W16 start: pid=%d %s\n", os.Getpid(), w16Head())
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				w16Append(w16Line(false))
			case <-stop:
				return
			}
		}
	}()
	code := m.Run()
	close(stop)
	<-done
	line := w16Line(true)
	w16Append(line)
	fmt.Println(line)
	os.Exit(code)
}

// TestW16Line reads no filter and changes no counter: it parses the end
// line and checks each field against the build.
func TestW16Line(t *testing.T) {
	const prefix = "W16 reach: "
	line := w16Line(true)
	rest, ok := strings.CutPrefix(line, prefix)
	if !ok {
		t.Fatalf("line %q lacks the prefix %q", line, prefix)
	}
	off := w16Off
	if off == "" {
		off = "none"
	}
	want := []string{
		"pid=" + strconv.Itoa(os.Getpid()),
		"end=1",
		"off=" + off,
		fmt.Sprintf("drip=%v", dripOn),
		fmt.Sprintf("regrow=%v", regrowOn),
		fmt.Sprintf("push=%v", pushOn),
	}
	fields := strings.Fields(rest)
	if len(fields) != len(want)+len(w16Names) {
		t.Fatalf("line %q has %d fields, want %d", line, len(fields), len(want)+len(w16Names))
	}
	for i, w := range want {
		if fields[i] != w {
			t.Errorf("field %d is %q, want %q", i, fields[i], w)
		}
	}
	for i, name := range w16Names {
		k, v, ok := strings.Cut(fields[len(want)+i], "=")
		if !ok || k != name {
			t.Errorf("counter field %d is %q, want %s=<n>", i, fields[len(want)+i], name)
			continue
		}
		if _, err := strconv.ParseUint(v, 10, 64); err != nil {
			t.Errorf("counter %s: %q is not an unsigned count", name, v)
		}
	}
}
