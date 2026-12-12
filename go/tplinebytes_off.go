//go:build !tpnolinebytes

package temporalfilter

// lineBytesOff: Bytes() leaves out the full-line bits (tplinebytes_on.go).
const lineBytesOff = false
