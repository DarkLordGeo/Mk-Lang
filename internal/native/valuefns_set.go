// Why: a function some pack uses as a value must get the C ABI in every
// pack, whichever backend emits it, so the native set of value functions
// must equal the LLVM backend's; a caller outside this package can only
// compare the two through an exported view.
//
// What: ValueFnSet, the indices of u.Funcs that some pack of u uses as a
// value (a const reloc, an RvFnRef or an asm sym operand), as valueFns
// computes them for every pack's ABI choice.
//
// How: one packEmit over pack 0 runs valueFns, which walks every pack, and
// the memoized set is copied so the caller cannot change it.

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
