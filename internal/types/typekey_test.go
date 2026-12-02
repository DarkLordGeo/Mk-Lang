// Why: code generation and evaluation must agree on type identity across
// separately interned tables.
// What: TestTypeKey_StableEncoding and TestTypeKey_Registration.
// How: pin the keys of concrete types and check that a program's registered
// types are deduplicated and independent of other programs.

package types

import (
	"slices"
	"testing"
)

type typeKeyCase struct {
	name string
	ty   TypeID
	want uint64
}

func typeKeyCases(w *world, reverse bool) []typeKeyCase {
	tt := w.tab
	point := tt.Named(w.item("geo", "Point", KindStruct), nil)
	other := tt.Named(w.item("math", "Point", KindStruct), nil)
	w.items.Get(tt.Get(other).Item).Exported = true
	box := w.item("geo", "Box", KindStruct)
	mapper := w.item("math", "Map", KindFunc)
	errs := []ErrorMember{{Item: w.item("geo", "Invalid", KindError)}, {Item: w.item("math", "Invalid", KindError)}}
	ref := tt.Ref(I32)
	fields := []RecordField{{Name: w.in.Intern("left"), Type: Bool}, {Name: w.in.Intern("right"), Type: ref}}
	if reverse {
		slices.Reverse(errs)
		slices.Reverse(fields)
	}
	set := tt.ErrorSet(errs)
	record := tt.Record(fields)
	path := []FieldStep{{Field: 1, Type: ref}}
	behind := Source{Param: 2, Behind: true, Path: path}
	fn := tt.Fn(FnType{
		Params: []FnParam{
			{Type: ref, Into: 3},
			{Type: tt.Ref(record), IntoTargets: []IntoTarget{{Param: 3, Path: path}}},
			{Type: tt.Mut(record)},
		},
		Result:  record,
		Errors:  set,
		Sources: []Source{{Param: 1}, behind},
		Fields:  []FieldSources{{Field: 1, Sources: []Source{behind}}},
		Stores:  []Store{{From: 2, Into: 3, IntoPath: path}},
		Ends:    []ParamIndex{3},
	})
	constArg := func(v ConstValue) ConstArg { return ConstArg{Kind: CAValue, Value: w.consts.Intern(v)} }
	length := constArg(ConstValue{Type: Int, Align: 8, Bytes: []byte{4, 0, 0, 0, 0, 0, 0, 0}})
	size := ConstArg{Kind: CASizeOf, Type: point}
	pointee := w.consts.Intern(ConstValue{Type: I32, Align: 4, Bytes: []byte{7, 0, 0, 0}})
	data := constArg(ConstValue{Type: ref, Align: 8, Bytes: make([]byte, 8), Relocs: []Reloc{{Kind: RelocData, Data: pointee}}})
	fnValue := constArg(ConstValue{Type: fn, Align: 8, Bytes: make([]byte, 8), Relocs: []Reloc{
		{Kind: RelocFn, Fn: FnRef{Item: mapper, Args: []GenericArg{TypeArg(point), ConstGenericArg(length)}}},
	}})
	named := func(t TypeID, c ConstArg) TypeID {
		return tt.Named(box, []GenericArg{TypeArg(t), ConstGenericArg(c)})
	}
	return []typeKeyCase{
		{"i32", I32, 0x4d1ab0b45079db60},
		{"u32", U32, 0x9cacf76623ddb0f4},
		{"i64", I64, 0xe797add598aec09f},
		{"int", Int, 0xfca2b9116360459f},
		{"uint", Uint, 0x8249690b3db7c3e3},
		{"f32", F32, 0x1802bfca503ef77b},
		{"f64", F64, 0x4a8644d7f68e8ad0},
		{"bool", Bool, 0x445579970da8b8db},
		{"char", Char, 0xdfbe9dee6845d5b3},
		{"void", Void, 0x42acea0c6b9ae2f2},
		{"never", Never, 0x337f90f2adc8bda1},
		{"str", Str, 0x2fbdb948dbbba685},
		{"private-nominal", point, 0xcdb4c64cadb22ddd},
		{"exported-nominal-other-module", other, 0x4b5162085b13c399},
		{"ref", ref, 0x78b42385d92eef81},
		{"mut", tt.Mut(I32), 0x83c6d3d8c24956fd},
		{"slice", tt.Slice(I32), 0x7d0112b81ab29e7f},
		{"mut-slice", tt.MutSlice(I32), 0x89b222c2a6e1681c},
		{"raw-ptr", tt.RawPtr(I32), 0x7865559070fbe4df},
		{"optional", tt.Optional(ref), 0x6f406378568e61d8},
		{"array", tt.Array(length, U8), 0x0f6485329bf433b7},
		{"array-sizeof", tt.Array(size, U8), 0x4771964f46450157},
		{"error-set", tt.ErrorSetType(set), 0x8fb6ea32eb3808e9},
		{"error-union", tt.ErrorUnion(set, record), 0xa5f9b15b44efc421},
		{"record", record, 0x91b3b4ace476e980},
		{"fn-flows", fn, 0x78be24e8e0a01dde},
		{"generic-with-data-reloc", named(tt.Optional(record), data), 0x986674e945f50cd2},
		{"generic-with-fn-reloc", named(tt.Optional(record), fnValue), 0x4be9b29a9b0ce5a8},
	}
}

func TestTypeKey_StableEncoding(t *testing.T) {
	first := newWorld()
	a := typeKeyCases(first, false)
	w := newWorld()
	// Shift the dynamically allocated IDs before interning the second copy.
	w.tab.Ref(Str)
	w.tab.ErrorSet([]ErrorMember{{Item: w.item("pad", "Unused", KindError)}})
	w.consts.Intern(ConstValue{Type: Bool, Align: 1, Bytes: []byte{1}})
	b := typeKeyCases(w, true)
	seen := make(map[uint64]string, len(a))
	for i, c := range a {
		t.Run(c.name, func(t *testing.T) {
			got := TypeKey(first.tab, c.ty)
			if got != c.want {
				t.Errorf("key = %#016x, want %#016x", got, c.want)
			}
			if got2 := TypeKey(w.tab, b[i].ty); got2 != got {
				t.Errorf("key in another table = %#016x, want %#016x", got2, got)
			}
			if prev, ok := seen[got]; ok {
				t.Errorf("shares key %#016x with %s", got, prev)
			}
			seen[got] = c.name
		})
	}
}

func TestTypeKey_Registration(t *testing.T) {
	var r, other TypeKeyRegistry
	if got := r.RegisteredTypeKeys(); len(got) != 0 {
		t.Fatalf("zero-value registry contains %v", got)
	}
	t.Run("concurrent", func(t *testing.T) {
		for _, ty := range []TypeID{U64, I32, Str, I32, U64, Str} {
			t.Run("register", func(t *testing.T) {
				t.Parallel()
				r.RegisterTypeKey(ty)
				if got := r.RegisteredTypeKeys(); !slices.IsSorted(got) || !slices.Contains(got, ty) {
					t.Errorf("snapshot after registering %d = %v", ty, got)
				}
			})
		}
	})
	other.RegisterTypeKey(Bool)
	want := []TypeID{I32, U64, Str}
	snapshot := r.RegisteredTypeKeys()
	if !slices.Equal(snapshot, want) {
		t.Fatalf("registered types = %v, want %v", snapshot, want)
	}
	snapshot[0] = Bool
	if got := r.RegisteredTypeKeys(); !slices.Equal(got, want) {
		t.Errorf("edited snapshot changed registry to %v", got)
	}
	if got := other.RegisteredTypeKeys(); !slices.Equal(got, []TypeID{Bool}) {
		t.Errorf("independent registry = %v, want [%d]", got, Bool)
	}
}
