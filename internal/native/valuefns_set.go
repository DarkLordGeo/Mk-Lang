// Why: a function some pack uses as a value must get the C ABI in every
// pack, whichever backend emits it, so the native set of value functions
// and the native choice of the internal ABI must equal the LLVM backend's;
// a caller outside this package can only compare them through exported
// views.
//
// What: ValueFnSet, the indices of u.Funcs that some pack of u uses as a
// value (a const reloc, an RvFnRef or an asm sym operand), as valueFns
// computes them for every pack's ABI choice, and InternalABISet, the
// indices internalABI gives the internal ABI.
//
// How: one packEmit over pack 0 answers both, since neither choice depends
// on the pack (valueFns walks every pack), and each set is copied so the
// caller cannot change a memoized one.

package native

// ValueFnSet returns the indices of u.Funcs that some pack of u uses as a
// value: the set that gives those functions the C ABI in every pack. It
// reads u and env and changes neither. A unit with no packs has none.
func ValueFnSet(u *Unit, env Env, cfg Config) map[int]bool {
	if len(u.Packs) == 0 {
		return map[int]bool{}
	}
	s := newPackEmit(u, 0, env, cfg).valueFns()
	out := make(map[int]bool, len(s))
	for fi := range s {
		out[fi] = true
	}
	return out
}

// InternalABISet returns the indices of u.Funcs that every pack of u
// defines and calls under abi.LowerInternal rather than the C ABI. It
// reads u and env and changes neither. A unit with no packs has none.
func InternalABISet(u *Unit, env Env, cfg Config) map[int]bool {
	out := map[int]bool{}
	if len(u.Packs) == 0 {
		return out
	}
	pe := newPackEmit(u, 0, env, cfg)
	for fi := range u.Funcs {
		if pe.internalABI(fi) {
			out[fi] = true
		}
	}
	return out
}
