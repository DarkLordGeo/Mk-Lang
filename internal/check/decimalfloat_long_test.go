// Why: check reads every float literal's value and f32 range with its own
// copy of parseDecimalFloat; a literal millions of digits long must cost
// work linear in its length here too.
//
// What: TestDecimalFloatBoundedWorkInCheck.
//
// How: the bytes check's parser allocates for a million-digit text are
// measured at both widths.

package check

import (
	"runtime"
	"strings"
	"testing"
)

// TestDecimalFloatBoundedWorkInCheck: a million-digit text is parsed with
// a bounded allocation, not one growing with its length.
func TestDecimalFloatBoundedWorkInCheck(t *testing.T) {
	long := "2." + strings.Repeat("7", 1_000_000) + "e-5"
	for _, bits := range []int{32, 64} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		v, ok := parseDecimalFloat(long, bits)
		runtime.ReadMemStats(&after)
		if !ok || v == 0 {
			t.Fatalf("%d bits: %g %v", bits, v, ok)
		}
		if n := after.TotalAlloc - before.TotalAlloc; n > 64<<10 {
			t.Errorf("parseDecimalFloat of %d digits at %d bits allocated %d bytes", len(long), bits, n)
		}
	}
}
