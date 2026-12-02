// Why: an intrinsic that picks an x86 instruction form must see the
// features the current function is compiled with, including a function
// with no Funcs index (a wrapper or thunk) and a general-regs-only one, and
// a masked store must not compute an out-of-bounds inbounds address for
// lanes it never writes.
//
// What: simdHas (does the current function have an x86 feature, as LLVM
// compiles it), pshufbForm (which pshufb width Lookup16 may use at n
// lanes) and maskedElemAddr (CopyToMasked's address, without inbounds).
//
// How: simdHas unions the target's baseline, the closure of the build's
// cpu level and the function's own cpu set, and gives nothing to a
// general-regs-only function whose set lacks sse2 (featuresOf compiles it
// -sse) or to one with no Funcs index there (its features are not known
// here); pshufbForm also requires whole 16-, 32- or 64-lane chunks.

package codegen

import (
	"slices"

	"mk/internal/llvm"
	"mk/internal/types"
)

// simdHas reports whether the current function is compiled with the x86
// feature f (an Mk name) and its closure: its baseline, the build's cpu
// level (Config.CPU when it names one) and its own cpu set. A function
// with no Funcs index (fi < 0: a wrapper of an intrinsic named as a value,
// a thunk) counts the baseline and level only, which every function
// holds; in a general-regs-only bin it has nothing, as has a function
// whose own set lacks sse2 (compiled with groFeatures).
func (s *simdCall) simdHas(f string) bool {
	g := s.g
	var own []string
	if s.fg.fi >= 0 {
		own = g.cpuOf(s.fg.fi)
	}
	if g.cfg.GeneralRegsOnly && !slices.Contains(own, "sse2") {
		return false
	}
	have := map[string]bool{}
	for _, n := range types.CPUBaseline(g.cfg.Target) {
		have[n] = true
	}
	if g.cfg.CPU != "" {
		if lvl, bad := types.CPUClosure(g.cfg.Target.Arch, []string{g.cfg.CPU}); bad == "" {
			for _, n := range lvl {
				have[n] = true
			}
		}
	}
	for _, n := range own {
		have[n] = true
	}
	need, bad := types.CPUClosure(g.cfg.Target.Arch, []string{f})
	if bad != "" {
		return false
	}
	for _, n := range need {
		if !have[n] {
			return false
		}
	}
	return true
}

// pshufbForm is the pshufb width in lanes (64, 32 or 16) Lookup16 uses at n
// lanes on x86_64, or 0 for the lane-by-lane form: 64 needs avx512bw and
// n == 64, 32 needs avx2 and n a multiple of 32, 16 needs ssse3 and n a
// multiple of 16.
func (s *simdCall) pshufbForm(n int) int {
	if s.g.cfg.Target.Arch != types.ArchX64 || n < 16 || n%16 != 0 || !s.simdHas("ssse3") {
		return 0
	}
	switch {
	case n == 64 && s.simdHas("avx512bw"):
		return 64
	case n%32 == 0 && s.simdHas("avx2"):
		return 32
	}
	return 16
}

// maskedElemAddr is the address of element i (i64) of a slice of lane type
// lane for CopyToMasked: a plain (not inbounds) getelementptr, since with
// no lane set i may lie past the slice's end, where an inbounds address
// would be poison.
func (s *simdCall) maskedElemAddr(p, i llvm.Value, lane types.TypeID) llvm.Value {
	size, _ := s.g.sizeAlign(lane)
	off := s.fg.cur.Bin(llvm.Mul, i, s.i64(size), 0)
	return s.fg.cur.GEPBytes(p, off, false)
}
