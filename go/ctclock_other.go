//go:build !windows

package temporalfilter

import "time"

// ctNow and ctSince are the clock a ConstantTime call is padded by.
func ctNow() time.Time                  { return time.Now() }
func ctSince(t time.Time) time.Duration { return time.Since(t) }
