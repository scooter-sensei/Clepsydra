package temporalfilter

import (
	"math/bits"
	"syscall"
	"time"
	"unsafe"
)

// ctNow and ctSince are the clock a ConstantTime call is padded by. Go's own
// on Windows moves once a timer interrupt (0.5 to 15.6 ms; 1 ms the median on
// the Ryzen host), so a pad of a few hundred ns spun out on it lasted until
// the next one. The performance counter's step is 100 ns. Times from ctNow
// compare only with each other.
var (
	qpcProc = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceCounter")
	qpcFreq = qpcFrequency()
	ctBase  = time.Now()
	ctBase0 = qpcRead()
)

func qpcFrequency() uint64 {
	var f int64
	p := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryPerformanceFrequency")
	p.Call(uintptr(unsafe.Pointer(&f))) // can't fail since Windows XP
	return uint64(f)
}

func qpcRead() uint64 {
	var c int64
	syscall.SyscallN(qpcProc.Addr(), uintptr(unsafe.Pointer(&c)))
	return uint64(c)
}

func ctNow() time.Time {
	hi, lo := bits.Mul64(qpcRead()-ctBase0, uint64(time.Second))
	ns, _ := bits.Div64(hi, lo, qpcFreq)
	return ctBase.Add(time.Duration(ns))
}

func ctSince(t time.Time) time.Duration { return ctNow().Sub(t) }
