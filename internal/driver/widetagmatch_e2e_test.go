// Why: a match over an enum whose tag is 64 bits wide must compile and take
// the right arm on the LLVM backend in both profiles and on the native
// backend, and the corpus case that runs tests/programs/widetagmatch has no
// way to pick a backend.
//
// What: TestWideTagMatchProgramBothBackends runs tests/programs/widetagmatch
// with LLVM in dev, with the native backend and with LLVM in release, and
// checks each output against widetagmatch.out.
//
// How: runProgramOnBackends, which runs x86_64-linux only when MK_LINUX=1.

package driver

import "testing"

func TestWideTagMatchProgramBothBackends(t *testing.T) {
	runProgramOnBackends(t, "widetagmatch")
}
