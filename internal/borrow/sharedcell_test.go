// Why: a shared borrow of a by-value parameter is a change (E0411) when it
// reaches a cell that can move a value that is not plain in or out through
// that borrow; a cell the rule misses lets a failing callee consume a value
// its caller still owns, and a type counted as a cell that has none rejects
// sound code.
//
// What: TestSharedMovesNonPlain, a table over holdsMutexNonPlain: Mutex and
// SpinCore of plain and non-plain values, nested in structs, arrays and
// optionals, behind a reference, Box and Chan, whose values live behind a
// pointer; cells that hold an atomic word or a raw pointer in their own
// fields beside a non-plain value, generic or not, struct or enum, the word
// a raw.Atomic or a type whose bytes are all atomic words (a Lock struct, a
// generic wrapper, two Locks, a Lock beside void); structs whose atomic word
// sits beside a plain count, which are no such word; fields that hold no
// bytes ([0]mut T markers, empty structs and records, a [0]Atomic), which
// are neither a value nor a word; and generic structs with no such field of
// their own, whatever their argument.
// TestSharedCellIgnoresUnsafePermitted: the answer and the reads it records,
// those of a nested Lock's declaration included, do not depend on the
// permission of the module that declares the type.
//
// How: types built with the test kit; each row is the answer the walk must
// give, with a fresh walker per row so no memo carries over.

package borrow

import (
	"testing"

	"mk/internal/types"
)

// cellKit is the test kit with std.raw's Atomic and the cell shapes the
// tables share: TokCell (an atomic word beside ?Res), PtrCell (a raw
// pointer beside ?Res), Word (an atomic word beside an int), OnceT[T] (an
// atomic word beside ?T), Pair[T] (no field of its own beside T), and
// LockCell (a Lock, a struct of one atomic word, beside ?Res).
func cellKit(t *testing.T) *kit {
	k := newKit(t)
	p0 := k.tab.Param(0)
	k.known.Atomic = k.structItem(k.std, "Atomic", 1, false, false, field("v", p0))
	return k
}

// cellShapes declares the cell shapes in module m under names with suffix.
func cellShapes(k *kit, m *types.Module, suffix string) {
	p0 := k.tab.Param(0)
	word := k.named("Atomic", types.U32)
	k.structItem(m, "TokCell"+suffix, 0, false, true, field("word", word), field("v", k.tab.Optional(k.Res)))
	k.structItem(m, "PtrCell"+suffix, 0, false, true, field("p", k.tab.RawPtr(types.U8)), field("v", k.tab.Optional(k.Res)))
	k.structItem(m, "Word"+suffix, 0, false, false, field("word", word), field("n", types.Int))
	k.structItem(m, "OnceT"+suffix, 1, false, false, field("state", word), field("v", k.tab.Optional(p0)))
	k.structItem(m, "Pair"+suffix, 1, false, false, field("a", p0))
	k.structItem(m, "Lock"+suffix, 0, false, false, field("a", word))
	k.structItem(m, "LockCell"+suffix, 0, false, true, field("word", k.named("Lock"+suffix)), field("v", k.tab.Optional(k.Res)))
}

// wrappedShapes declares, in module m, cells whose lock word sits inside
// another type, and their precision twins: a generic wrapper of one atomic
// word (AtomicOf[T], as std.atomic's Atomic[T]), two Locks in one struct, a
// Lock beside a void field (as Mutex[void]), and a Hdr, an atomic word
// beside a plain count, which is a cell of a plain value, not an atomic
// word.
func wrappedShapes(k *kit, m *types.Module) {
	p0 := k.tab.Param(0)
	opt := k.tab.Optional(k.Res)
	k.structItem(m, "AtomicOf", 1, false, false, field("v", k.named("Atomic", p0)))
	k.structItem(m, "WordCell", 0, false, true, field("word", k.named("AtomicOf", types.U32)), field("v", opt))
	k.structItem(m, "TwoLocks", 0, false, false, field("a", k.named("Lock")), field("b", k.named("Lock")))
	k.structItem(m, "TwoLockCell", 0, false, true, field("word", k.named("TwoLocks")), field("v", opt))
	k.structItem(m, "VoidLock", 0, false, false, field("a", k.named("Atomic", types.U32)), field("z", types.Void))
	k.structItem(m, "VoidLockCell", 0, false, true, field("word", k.named("VoidLock")), field("v", opt))
	k.structItem(m, "ArrLockCell", 0, false, true, field("word", k.tab.Array(k.lenArg(2), k.named("Lock"))), field("v", opt))
	k.structItem(m, "Hdr", 0, false, false, field("a", k.named("Atomic", types.U32)), field("n", types.Int))
	k.structItem(m, "HdrBeside", 0, false, true, field("hdr", k.named("Hdr")), field("v", opt))
	k.structItem(m, "ParamLock", 1, false, false, field("a", k.named("Atomic", types.U32)), field("pad", p0))
	k.structItem(m, "ParamLockCell", 0, false, true, field("word", k.named("ParamLock", types.I32)), field("v", opt))
	k.structItem(m, "LockOnly", 0, false, false, field("word", k.named("Lock")), field("n", types.Int))
	k.structItem(m, "GuardLike", 1, true, true, field("p", k.tab.RawPtr(p0)), field("marker", k.tab.Array(k.lenArg(0), k.tab.Mut(p0))))
	k.structItem(m, "Empty", 0, false, false)
	k.structItem(m, "MarkerCell", 0, false, true, field("word", k.named("Atomic", types.U32)),
		field("e", k.named("Empty")), field("m", k.tab.Array(k.lenArg(0), k.Res)), field("r", k.tab.Record([]types.RecordField{})))
	k.structItem(m, "ZeroWord", 0, false, false, field("a", k.tab.Array(k.lenArg(0), k.named("Atomic", types.U32))))
	k.structItem(m, "ZeroWordCell", 0, false, true, field("word", k.named("ZeroWord")), field("v", opt))
}

func TestSharedMovesNonPlain(t *testing.T) {
	t.Parallel()
	k := cellKit(t)
	cell := &types.Module{Path: "cell", UnsafePermitted: true}
	k.items.AddModule(cell)
	cellShapes(k, cell, "")
	wrappedShapes(k, cell)
	spinRes := k.named("SpinCore", k.tab.Optional(k.Res))
	k.structItem(k.main, "HeldSpin", 0, false, false, field("n", types.I32), field("s", spinRes))
	k.structItem(k.main, "HeldPlain", 0, false, false, field("s", k.named("SpinCore", types.I32)))
	stats := field("stats", k.named("Mutex", types.I32))
	k.structItem(k.main, "Srv", 1, false, false, field("h", k.tab.Param(0)), stats)
	k.structItem(k.std, "StdSrv", 1, false, false, field("h", k.tab.Param(0)), stats)
	k.structItem(k.main, "HeldTok", 0, false, true, field("n", types.Int), field("c", k.named("TokCell")))
	k.structItem(k.main, "X", 0, false, true, field("s", k.named("SpinCore", types.I32)), field("r", k.Res))
	k.enumItem("RawEnum", 0, []fieldSpec{field("word", k.named("Atomic", types.U32)), field("r", k.Res)}, nil)
	k.enumItem("PlainEnum", 0, []fieldSpec{field("word", k.named("Atomic", types.U32)), field("n", types.Int)}, nil)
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
		{"HeapList[Res]", k.named("HeapList", k.Res), false},
		{"Res", k.Res, false},
		{"safe Srv[Res]: Res beside an unrelated Mutex[i32]", k.named("Srv", k.Res), false},
		{"std StdSrv[Res]: Res beside an unrelated Mutex[i32]", k.named("StdSrv", k.Res), false},
		{"TokCell: an atomic word beside ?Res, no generic", k.named("TokCell"), true},
		{"PtrCell: a raw pointer beside ?Res", k.named("PtrCell"), true},
		{"Word: an atomic word beside an int", k.named("Word"), false},
		{"OnceT[Res]", k.named("OnceT", k.Res), true},
		{"OnceT[i32]", k.named("OnceT", types.I32), false},
		{"struct holding a TokCell", k.named("HeldTok"), true},
		{"[1]TokCell", k.tab.Array(k.lenArg(1), k.named("TokCell")), true},
		{"&TokCell", k.tab.Ref(k.named("TokCell")), false},
		{"enum variant: an atomic word beside Res", k.named("RawEnum"), true},
		{"enum variant: an atomic word beside an int", k.named("PlainEnum"), false},
		{"Pair[X]: no field of its own, X's only cell holds i32", k.named("Pair", k.named("X")), false},
		{"Pair[Res]", k.named("Pair", k.Res), false},
		{"Pair[SpinCore[?Res]]: the cell is the argument's", k.named("Pair", spinRes), true},
		{"Pair[TokCell]", k.named("Pair", k.named("TokCell")), true},
		{"LockCell: a struct of one atomic word beside ?Res", k.named("LockCell"), true},
		{"WordCell: a generic wrapper of one atomic word beside ?Res", k.named("WordCell"), true},
		{"TwoLockCell: a struct of two Locks beside ?Res", k.named("TwoLockCell"), true},
		{"VoidLockCell: an atomic word and a void field beside ?Res", k.named("VoidLockCell"), true},
		{"ArrLockCell: [2]Lock beside ?Res", k.named("ArrLockCell"), true},
		{"Pair[LockCell]", k.named("Pair", k.named("LockCell")), true},
		{"HdrBeside: an atomic word beside an int, beside ?Res", k.named("HdrBeside"), false},
		{"ParamLockCell: an atomic word beside an i32 argument, beside ?Res", k.named("ParamLockCell"), false},
		{"LockOnly: a Lock beside an int", k.named("LockOnly"), false},
		{"Lock", k.named("Lock"), false},
		{"GuardLike[i32]: a raw pointer beside a [0]mut i32 marker", k.named("GuardLike", types.I32), false},
		{"GuardLike[Res]: a raw pointer beside a [0]mut Res marker", k.named("GuardLike", k.Res), false},
		{"MarkerCell: an atomic word beside an empty struct, [0]Res and an empty record", k.named("MarkerCell"), false},
		{"ZeroWordCell: [0]Atomic, which holds no word, beside ?Res", k.named("ZeroWordCell"), false},
	}
	for _, r := range rows {
		w := walkerOf(k, nil)
		if got := w.holdsMutexNonPlain(r.ty); got != r.want {
			t.Errorf("holdsMutexNonPlain(%s) = %v, want %v", r.name, got, r.want)
		}
	}
}

// The same shapes declared in a module listed in unsafe_modules and in one
// that is not get the same answer, and the walk records the declaration
// reads (ReadFields "all", ReadShape) of each, so a cached verdict is
// reused only while those declarations are unchanged.
func TestSharedCellIgnoresUnsafePermitted(t *testing.T) {
	t.Parallel()
	k := cellKit(t)
	unsafeMod := &types.Module{Path: "boxu", UnsafePermitted: true}
	safeMod := &types.Module{Path: "boxs"}
	k.items.AddModule(unsafeMod)
	k.items.AddModule(safeMod)
	cellShapes(k, unsafeMod, "U")
	cellShapes(k, safeMod, "S")
	x := k.named("SpinCore", types.I32)
	k.structItem(k.main, "X", 0, false, true, field("s", x), field("r", k.Res))
	for _, c := range []struct {
		name string
		args []types.TypeID
		want bool
		// read names, besides name, the declarations whose reads the walk
		// must record (the Lock inside a LockCell).
		read []string
	}{
		{"TokCell", nil, true, nil},
		{"PtrCell", nil, true, nil},
		{"Word", nil, false, nil},
		{"OnceT", []types.TypeID{k.Res}, true, nil},
		{"Pair", []types.TypeID{k.named("X")}, false, nil},
		{"LockCell", nil, true, []string{"Lock"}},
	} {
		got := map[string]bool{}
		for _, suffix := range []string{"U", "S"} {
			var rs types.ReadSet
			w := walkerOf(k, &rs)
			got[suffix] = w.holdsMutexNonPlain(k.named(c.name+suffix, c.args...))
			path := map[string]string{"U": "boxu", "S": "boxs"}[suffix]
			for _, name := range append([]string{c.name}, c.read...) {
				key := types.ItemKey(path, name+suffix)
				fields, shape := false, false
				for _, r := range rs.Sorted() {
					fields = fields || r.Kind == types.ReadFields && r.Key == key && r.Name == "all"
					shape = shape || r.Kind == types.ReadShape && r.Key == key
				}
				if !fields || !shape {
					t.Errorf("%s%s: reads %v lack ReadFields all (%v) or ReadShape (%v) of %s", c.name, suffix, rs.Sorted(), fields, shape, key)
				}
			}
		}
		if got["U"] != c.want || got["S"] != c.want {
			t.Errorf("%s: unsafe-permitted module %v, safe module %v, want %v in both", c.name, got["U"], got["S"], c.want)
		}
	}
}
