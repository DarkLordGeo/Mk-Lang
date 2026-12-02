// Why: a fn type's per-field clause (FnType.Fields) is part of its identity,
// and so of the identity of every type that holds such a fn, so a type key
// must tell apart a reference, optional, slice, fn or generic instance over
// two fn types that differ only in that clause, with the values codegen
// gives.
//
// What: fnFlowKeyCases and fnFlowKeyPins (written out the same in
// internal/codegen's typekey_fnholders_test.go) and TestTypeKey_FnFieldFlows.
//
// How: fn types that differ only in their per-field clause (with a flat
// clause beside it), and types holding two of them, are built in two tables
// interned in different orders; every key must be distinct, equal across the
// tables and equal to the pinned value codegen's copy pins too.

package eval

import (
	"testing"

	"mk/internal/types"
)

// fnFlowKeyCases builds in tt, a table of its own, fn types that differ only
// in their per-field clause, and types that hold two of them (reference,
// optional, slice, parameter, result, generic argument). Every case is a
// distinct type of tt. internal/codegen's typekey_fnholders_test.go has the
// same function: keep the two copies equal.
func fnFlowKeyCases(tt *types.Table) []types.TypeID {
	in := tt.Interner()
	items := tt.Items()
	mod := items.AddModule(&types.Module{Path: "flowkey"})
	box := items.AddItem(&types.Item{Module: mod, Name: in.Intern("Box"), Kind: types.KindStruct,
		Key: types.ItemKey("flowkey", "Box"), Decl: &types.StructDecl{}})
	refI := tt.Ref(types.I64)
	pair := tt.Record([]types.RecordField{{Name: in.Intern("a"), Type: refI}, {Name: in.Intern("b"), Type: refI}})
	held := func(p types.ParamIndex) types.Source { return types.Source{Param: p} }
	behind := func(p types.ParamIndex, field uint32) types.Source {
		return types.Source{Param: p, Behind: true, Path: []types.FieldStep{{Field: field, Type: types.I64}}}
	}
	fs := func(field uint32, srcs ...types.Source) types.FieldSources {
		return types.FieldSources{Field: field, Sources: srcs}
	}
	fn := func(fields ...types.FieldSources) types.TypeID {
		return tt.Fn(types.FnType{
			Params:  []types.FnParam{{Type: refI}, {Type: refI}},
			Result:  pair,
			Sources: []types.Source{held(1), held(2)},
			Fields:  fields,
		})
	}
	plain := fn()
	split := fn(fs(0, held(1)), fs(1, held(2)))
	swapped := fn(fs(0, held(2)), fs(1, held(1)))
	cases := []types.TypeID{
		plain, split, swapped,
		fn(fs(0, held(1))),
		fn(fs(1, held(1))),
		fn(fs(0, held(2))),
		fn(fs(0, held(1), held(2))),
		fn(fs(0)),
		fn(fs(0, behind(1, 0))),
		fn(fs(0, behind(1, 1))),
		fn(fs(0, types.Source{Param: 1, Path: []types.FieldStep{{Field: 0, Type: types.I64}}})),
		fn(fs(0, held(1)), fs(1, held(1), held(2))),
	}
	for _, f := range []types.TypeID{split, swapped} {
		cases = append(cases,
			tt.Ref(f), tt.Optional(f), tt.Slice(f),
			tt.Fn(types.FnType{Params: []types.FnParam{{Type: f}}, Result: types.Void}),
			tt.Fn(types.FnType{Result: f}),
			tt.Named(box, []types.GenericArg{types.TypeArg(f)}),
		)
	}
	return cases
}

// fnFlowKeyPins are the keys of fnFlowKeyCases, in order (encoding
// mk.typekey.v1); internal/codegen pins the same values.
var fnFlowKeyPins = []uint64{
	0x20a4c7003cd8daac, 0xbae530c7d1e2d585, 0xe0e361f133a71bbb, 0x98476e5b879b572a,
	0x02367431c6852211, 0xdfc2498ff02ea50f, 0x132671cd2fb46d84, 0x7fbb35726b2adbec,
	0x864a7eba62fc07e2, 0xf0e83e1412973add, 0x12c4020a9620e152, 0xf9a5239d198815cf,
	0xdfe4e10e0c4535d2, 0x379b0c92bd734e08, 0x7393070ea588a3d7, 0xc7ff87e296fc1168,
	0x51a0c7c1520088c8, 0xd601638123526a44, 0x38d3f9116eb17434, 0x8eb6c611f0f2856e,
	0xcab81a5640fccc39, 0x5dbd1f3f3a076a42, 0xf03a876652ca09bb, 0xc5fa0dba382f6fbe,
}

// TestTypeKey_FnFieldFlows: fn types that differ only in a per-field clause,
// and types that hold them, get distinct keys; the keys do not depend on
// the order types were interned and equal codegen's pinned values.
func TestTypeKey_FnFieldFlows(t *testing.T) {
	t.Parallel()
	w1 := newWorld(t)
	ts1 := fnFlowKeyCases(w1.tab)
	w2 := newWorld(t)
	w2.tab.Slice(types.Str) // shift every later TypeID of w2
	w2.tab.Fn(types.FnType{Params: []types.FnParam{{Type: types.U8}}, Result: types.U8})
	ts2 := fnFlowKeyCases(w2.tab)
	if len(ts1) != len(fnFlowKeyPins) {
		t.Fatalf("%d cases, %d pins", len(ts1), len(fnFlowKeyPins))
	}
	seen := map[uint64]int{}
	for i, ty := range ts1 {
		for j := 0; j < i; j++ {
			if ts1[j] == ty {
				t.Fatalf("cases %d and %d are one type", j, i)
			}
		}
		k := typeKey(w1.tab, ty)
		if j, ok := seen[k]; ok {
			t.Errorf("case %d and case %d (%s) share the key %#x", j, i, w1.tab.TypeString(ty, nil), k)
		}
		seen[k] = i
		if k2 := typeKey(w2.tab, ts2[i]); k2 != k {
			t.Errorf("case %d: key %#x in one table, %#x in another", i, k, k2)
		}
		if k != fnFlowKeyPins[i] {
			t.Errorf("case %d (%s): key %#x, want %#x", i, w1.tab.TypeString(ty, nil), k, fnFlowKeyPins[i])
		}
	}
}
