// Why: a compile-time Key[T]() must equal the one the native program folds,
// also for fn types, whose flow clauses (flat and per-field) are part of
// their identity.
//
// What: TestTypeKey_FnFlowClausesMatchCodegen.
//
// How: the fn variants of codegen's TestTypeKeyFnFlowClauses (each differs
// from the others in one part) are built here in the same order and their
// keys compared against the values codegen pins.

package eval

import (
	"testing"

	"mk/internal/types"
)

// fnFlowCases is codegen's fnFlowCases: fn(&i32, &i32): Pair in variants
// that differ in one part each, the flat `from a, b` first, then
// `from (r: a, s: b)` and `from (r: b, s: a)`.
func fnFlowCases(w *world) []types.TypeID {
	ri := w.tab.Ref(types.I32)
	_, pair := w.structType("geo", "Pair", ri, ri)
	params := func() []types.FnParam {
		return []types.FnParam{{Type: ri, Into: types.NoParam}, {Type: ri, Into: types.NoParam}}
	}
	src := func(p types.ParamIndex) types.Source { return types.Source{Param: p} }
	flat := []types.Source{src(1), src(2)}
	fn := func(f types.FnType) types.TypeID {
		if f.Params == nil {
			f.Params = params()
		}
		if f.Result == 0 {
			f.Result = pair
		}
		return w.tab.Fn(f)
	}
	step := []types.FieldStep{{Field: 0, Type: ri}}
	into := params()
	into[0].IntoTargets = []types.IntoTarget{{Param: 2, Path: step}}
	intoBare := params()
	intoBare[0].Into = 2
	return []types.TypeID{
		fn(types.FnType{Sources: flat}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0, Sources: []types.Source{src(1)}}, {Field: 1, Sources: []types.Source{src(2)}}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0, Sources: []types.Source{src(2)}}, {Field: 1, Sources: []types.Source{src(1)}}}}),
		fn(types.FnType{Sources: flat, Fields: []types.FieldSources{{Field: 0, Sources: []types.Source{src(1)}}, {Field: 1, Sources: []types.Source{src(2)}}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0, Sources: flat}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 1, Sources: flat}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0, Sources: []types.Source{{Param: 1, Behind: true, Path: step}}}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0, Sources: []types.Source{{Param: 1, Path: step}}}}}),
		fn(types.FnType{Fields: []types.FieldSources{{Field: 0}}}),
		fn(types.FnType{}),
		fn(types.FnType{Sources: []types.Source{src(1)}}),
		fn(types.FnType{Sources: []types.Source{{Param: 1, Behind: true}}}),
		fn(types.FnType{Sources: flat, Stores: []types.Store{{From: 2, Into: 1}}}),
		fn(types.FnType{Sources: flat, Ends: []types.ParamIndex{1}}),
		fn(types.FnType{Params: into, Sources: flat}),
		fn(types.FnType{Params: intoBare, Sources: flat}),
		fn(types.FnType{Sources: flat, Result: types.I32}),
	}
}

// TestTypeKey_FnFlowClausesMatchCodegen: eval's key of every variant is the
// value codegen's TestTypeKeyFnFlowClauses pins, and no two variants share
// a key.
func TestTypeKey_FnFlowClausesMatchCodegen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ts := fnFlowCases(w)
	seen := map[uint64]int{}
	for i, ty := range ts {
		got := typeKey(w.tab, ty)
		if j, ok := seen[got]; ok {
			t.Errorf("cases %d and %d share the key %#x", j, i, got)
		}
		seen[got] = i
	}
	want := []uint64{}
	if len(want) != len(ts) {
		t.Fatalf("%d pinned keys for %d cases", len(want), len(ts))
	}
	for i, ty := range ts {
		if got := typeKey(w.tab, ty); got != want[i] {
			t.Errorf("typeKey(case %d, %s) = %#x, want %#x", i, w.tab.TypeString(ty, nil), got, want[i])
		}
	}
}
