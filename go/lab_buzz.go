package temporalfilter

import "os"

// lab/bio4-2026-11's switches for arms B12 and B12b, the feeding buzz
// (BIO4-RESULTS.md). Unset, the filter is the committed one. They are read
// once; the lab's tests set them between filters.
var (
	// labBuzz (TF_BUZZ), arm B12: TouchIfUnder gives a key an exact log of
	// its admitted events on an uncertain refusal (buzz.go).
	labBuzz = os.Getenv("TF_BUZZ") != ""
	// labBuzz2 (TF_BUZZ=2), arm B12b: an entry answers for any register
	// that is not full (B12: none with a bucket at 31), an event a horizon
	// old leaves the log, and a key has eight ways (B12: two).
	labBuzz2 = func() int {
		if os.Getenv("TF_BUZZ") == "2" {
			return 1
		}
		return 0
	}()
)
