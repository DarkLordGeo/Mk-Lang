// Why: a shared borrow of a by-value parameter is a change (E0411) when it
// reaches a cell that can move a value that is not plain in or out through
// that borrow; a cell the rule misses lets a failing callee consume a value
// its caller still owns.
//
// What: TestSharedMovesNonPlain, a table over holdsMutexNonPlain: Mutex and
// SpinCore of plain and non-plain values, nested in structs, arrays and
// optionals, behind a reference, Box and Chan, whose values live behind a
// pointer, and a generic type with a non-plain argument beside a plain
// Mutex, a cell only when declared in an unsafe-permitted module.
//
// How: types built with the test kit; each row is the answer the walk must
// give, with a fresh walker per row so no memo carries over.

package borrow

import (
	"testing"

	"mk/internal/types"
)

func TestSharedMovesNonPlain(t *testing.T) {
	t.Parallel()
	k := newKit(t)
	spinRes := k.named("SpinCore", k.tab.Optional(k.Res))
	k.structItem(k.main, "HeldSpin", 0, false, false, field("n", types.I32), field("s", spinRes))
	k.structItem(k.main, "HeldPlain", 0, false, false, field("s", k.named("SpinCore", types.I32)))
	stats := field("stats", k.named("Mutex", types.I32))
	k.structItem(k.main, "Srv", 1, false, false, field("h", k.tab.Param(0)), stats)
	k.structItem(k.std, "StdSrv", 1, false, false, field("h", k.tab.Param(0)), stats)
	rows := []struct {
		name string
		ty   types.TypeID
		want bool
	}{
		{"Mutex[Res]", k.named("Mutex", k.Res), true},
		{"Mutex[i32]", k.named("Mutex", types.I32), false},
		{"SpinCore[?Res]", spinRes, true},
		{"SpinCore[i32]", k.named("SpinCore", types.I32), false},
		{"struct holding SpinCore[?Res]", k.named("HeldSpin"), true},
		{"struct holding SpinCore[i32]", k.named("HeldPlain"), false},
		{"[2]SpinCore[?Res]", k.tab.Array(k.lenArg(2), spinRes), true},
		{"?SpinCore[?Res]", k.tab.Optional(spinRes), true},
		{"&SpinCore[?Res]", k.tab.Ref(spinRes), false},
		{"Box[Res]", k.named("Box", k.Res), false},
		{"Chan[Res]", k.named("Chan", k.Res), false},
		{"Res", k.Res, false},
		{"safe Srv[Res]: Res beside an unrelated Mutex[i32]", k.named("Srv", k.Res), false},
		{"unsafe-permitted StdSrv[Res]", k.named("StdSrv", k.Res), true},
	}
	for _, r := range rows {
		w := walkerOf(k, nil)
		if got := w.holdsMutexNonPlain(r.ty); got != r.want {
			t.Errorf("holdsMutexNonPlain(%s) = %v, want %v", r.name, got, r.want)
		}
	}
}
