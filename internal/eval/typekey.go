// Why: std.dyn.erased.Key[T]() names a type at run time; a compile-time
// evaluation of Ref.Of or Ref.Get must agree with the native program on it.
//
// What: typeKey and keyOf, the intrinsic.
//
// How: types.TypeKey computes the constant that codegen and eval share.

package eval

import (
	"mk/internal/mir"
	"mk/internal/types"
)

// typeKeyIntrinsic is the std item whose calls return typeKey.
const typeKeyIntrinsic = "std.dyn.erased.Key"

// typeKey delegates to types.TypeKey.
func typeKey(tt *types.Table, t types.TypeID) uint64 {
	return types.TypeKey(tt, t)
}

// keyOf runs Key[T](): the type key of the call's one type argument, which
// mono substituted (an instance body), as a u64, noted for the
// serialization of a SharedRef made under it (noteKey).
func keyOf(m *Machine, f *frame, t *mir.Terminator, fn types.FnRef) {
	m.targ(f, fn, 0)
	m.store(m.dest(f, t), m.noteKey(fn.Args[0].Type))
}
