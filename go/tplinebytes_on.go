//go:build tpnolinebytes

package temporalfilter

// lineBytesOff: Bytes() leaves out the full-line bits (lab/tp's instrument:
// the gates compare Bytes() with the stages before the bits).
const lineBytesOff = true
