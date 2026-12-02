// Why: under --backend=native internal/native emits some packs of a unit
// and this package the others, and a function one pack defines and
// another calls must get the same calling convention from both; a caller
// outside the two packages can only compare their choices through
// exported views.
//
// What: ValueFnSet, the functions some pack uses as values (valueFns), and
// InternalABISet, the functions declared, defined and called under
// abi.LowerInternal (internalABI).
//
// How: a packGen over pack 0 with no LLVM module answers both, since
// neither choice depends on the pack; neither view emits IR, and each
// returns a fresh map, so the caller cannot change the memoized set.

package codegen

// ValueFnSet returns the indices of u.Funcs that some pack of u uses as a
// value: a const relocation, an RvFnRef or an asm sym operand names them,
// so every pack gives them the C ABI. It reads u and env and changes
// neither. A unit with no packs has none.
func ValueFnSet(u *Unit, env Env, cfg Config) map[int]bool {
	out := map[int]bool{}
	if len(u.Packs) == 0 {
		return out
	}
	for fi := range newPackGen(u, 0, env, &cfg, nil).valueFns() {
		out[fi] = true
	}
	return out
}

// InternalABISet returns the indices of u.Funcs that every pack of u
// declares, defines and calls under abi.LowerInternal rather than the C
// ABI. It reads u and env and changes neither. A unit with no packs has
// none.
func InternalABISet(u *Unit, env Env, cfg Config) map[int]bool {
	out := map[int]bool{}
	if len(u.Packs) == 0 {
		return out
	}
	g := newPackGen(u, 0, env, &cfg, nil)
	for fi := range u.Funcs {
		if g.internalABI(fi) {
			out[fi] = true
		}
	}
	return out
}
