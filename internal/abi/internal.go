// Why: Win64 passes every aggregate that is not 1, 2, 4 or 8 bytes by
// reference and returns it through sret, and every target's C ABI returns
// 17 to 24-byte non-HFA aggregates (such as E!str, E![]T, and 3-scalar
// records) through sret. A Mk function no C code can reach needs no C
// convention for them.
//
// What: LowerInternal (direct-only Mk functions) and LowerTail (preserve_none
// tail-dispatch clones and become verification), sharing Win64 2-register
// aggregate unpacking.
//
// How: Lower, except that on x86_64 Windows a parameter or result of 9 to
// 16 bytes whose two eightbytes System V would classify INTEGER travels as
// System V passes it (Direct, two GP registers); LowerInternal additionally
// unpacks a GP-only aggregate result of 17 to 24 bytes into three GP registers
// on x86_64 and AArch64 (LowerTail keeps 17+ byte results Indirect/sret).

package abi

import "mk/internal/types"

// LowerInternal lowers a non-variadic signature of a function that only Mk
// direct calls reach: never an extern, an export, a fn value, a callback or
// a function another language or the support code calls by symbol. On
// x86_64 Windows a two-eightbyte INTEGER aggregate of 9 to 16 bytes is
// Direct (internalPair); on x86_64 and AArch64 a GP-only aggregate result
// of 17 to 24 bytes returns Direct in three GP registers (internalRet3).
// Elsewhere it is Lower.
func LowerInternal(tt *types.Table, layout LayoutOf, target types.Target, params []types.TypeID, result types.TypeID) Sig {
	sig := Lower(tt, layout, target, params, len(params), false, result)
	if target.Arch != types.ArchX64 && target.Arch != types.ArchArm64 {
		return sig
	}
	v := newView(tt, layout, target)
	if target.Arch == types.ArchX64 && target.OS == types.OSWindows {
		sig = lowerWin64Pairs(sig, v, params, result, true)
	}
	if sl, ok := internalRet3(v, result, sig.Ret); ok {
		sig.Ret = sl
	}
	return sig
}

// LowerTail lowers a non-variadic signature for preserve_nonecc tail-dispatch
// clones and `become` tail-call verification. It matches Lower everywhere except
// on x86_64 Windows, where 9 to 16-byte GP-only two-eightbyte aggregates ([]T,
// mut []T, str, ?int, 2-word structs) unpack into two Direct GP register parts
// via internalPair for both parameters and return, eliminating Win64 stack
// indirection while leaving >16-byte aggregates (sret) unchanged.
func LowerTail(tt *types.Table, layout LayoutOf, target types.Target, params []types.TypeID, result types.TypeID) Sig {
	sig := Lower(tt, layout, target, params, len(params), false, result)
	if target.Arch != types.ArchX64 || target.OS != types.OSWindows {
		return sig
	}
	return lowerWin64Pairs(sig, newView(tt, layout, target), params, result, false)
}

func lowerWin64Pairs(sig Sig, v *view, params []types.TypeID, result types.TypeID, allowFloat bool) Sig {
	if sl, ok := internalPair(v, result, sig.Ret, allowFloat); ok {
		sig.Ret = sl
	}
	for i, p := range params {
		if sl, ok := internalPair(v, p, sig.Params[i], allowFloat); ok {
			sig.Params[i] = sl
		}
	}
	return sig
}

// flatIntAgg flattens non-scalar aggregate t if all leaves are aligned
// integers or pointers of at most 8 bytes.
func (v *view) flatIntAgg(t types.TypeID) (flat, bool) {
	if _, ok := v.scalarOf(t); ok {
		return flat{}, false
	}
	fl := v.flatten(t)
	if fl.unaligned || len(fl.leaves) == 0 {
		return flat{}, false
	}
	for _, l := range fl.leaves {
		if l.class == leafFloat || l.size > 8 {
			return flat{}, false
		}
	}
	return fl, true
}

// internalPair is the Direct slot of an Indirect Win64 slot sl of type t
// when t is an aggregate of 9 to 16 bytes, aligned to at most 8, whose
// leaves are aligned and at most 8 bytes: System V's two register eightbytes.
// When allowFloat is false (LowerTail), only INTEGER eightbytes qualify.
func internalPair(v *view, t types.TypeID, sl Slot, allowFloat bool) (Slot, bool) {
	if sl.Kind != Indirect || sl.Size <= 8 || sl.Size > 16 || sl.Align > 8 {
		return Slot{}, false
	}
	if !allowFloat {
		if _, ok := v.flatIntAgg(t); !ok {
			return Slot{}, false
		}
		c := sysvClassify(v, t)
		if c.memory || c.needSSE != 0 || len(c.slot.Parts) != 2 {
			return Slot{}, false
		}
		return c.slot, true
	}
	if _, ok := v.scalarOf(t); ok {
		return Slot{}, false
	}
	fl := v.flatten(t)
	if fl.unaligned || len(fl.leaves) == 0 {
		return Slot{}, false
	}
	for _, l := range fl.leaves {
		if l.size > 8 {
			return Slot{}, false
		}
	}
	c := sysvClassify(v, t)
	if c.memory || len(c.slot.Parts) != 2 {
		return Slot{}, false
	}
	return c.slot, true
}

// internalRet3 is the Direct 3-GP-register return slot of an Indirect
// result slot sl of type t when t is an aggregate of 17 to 24 bytes,
// aligned to at most 8, whose leaves are integers and pointers of at most 8
// bytes at aligned offsets.
func internalRet3(v *view, t types.TypeID, sl Slot) (Slot, bool) {
	if sl.Kind != Indirect || sl.Size <= 16 || sl.Size > 24 || sl.Align > 8 {
		return Slot{}, false
	}
	fl, ok := v.flatIntAgg(t)
	if !ok {
		return Slot{}, false
	}
	if v.target.Arch == types.ArchArm64 {
		return direct(sl.Size, sl.Align, intPart(8), intPart(8), intPart(8)), true
	}
	w0 := intWidth(fl, 0, 8)
	w1 := intWidth(fl, 8, 8)
	w2 := intWidth(fl, 16, sl.Size-16)
	if max(w0, max(w1, w2)) < 8 {
		w1 = 8
	}
	return direct(sl.Size, sl.Align, intPart(w0), intPart(w1), intPart(w2)), true
}
