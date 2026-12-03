// Why: mono collection must enforce Signature.SharedBeforeFail on every way a
// closed generic instance can be reached, not only direct calls: function
// values (RvFnRef), function relocations inside consts (RelocFn) and emitted
// value roots (RootValue).
// What: TestSharedBeforeFail_FnRef, TestSharedBeforeFail_ConstReloc,
// TestSharedBeforeFail_ValueRoot and TestSharedBeforeFail_RecordInlineCellReads.
// How: builds small MIR worlds with a test SharedBeforeFailCellPredicate and
// verifies that cell arguments emit E0411 without collecting the instance while
// non-cell arguments collect cleanly.

package mono

import (
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

type sharedWorld struct {
	*world
	bad map[types.TypeID]bool
}

func (s *sharedWorld) SharedBeforeFailCellPredicate() func(types.TypeID) bool {
	return func(t types.TypeID) bool { return s.bad[t] }
}

func (s *sharedWorld) named(name string) types.TypeID {
	id := s.items.AddItem(&types.Item{
		Module: s.mod,
		Key:    types.ItemKey("m", name),
		Name:   s.in.Intern(name),
		Kind:   types.KindStruct,
		Span:   s.span(),
	})
	s.items.Get(id).Decl = &types.StructDecl{}
	return s.tab.Named(id, nil)
}

func (s *sharedWorld) sharedFn(name string) types.ItemID {
	p0 := s.tab.Param(0)
	id := s.fn(name, 1, []types.TypeID{p0}, p0)
	fd := s.items.Get(id).Decl.(*types.FuncDecl)
	fd.Sig.SharedBeforeFail = []uint32{0}
	fb := s.body(id)
	fb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvUse, A: copyOf(fb.b, 1)})
	fb.ret()
	return id
}

func (s *sharedWorld) constItem(name string, v types.ConstID) types.ItemID {
	ty := s.consts.Get(v).Type
	id := s.items.AddItem(&types.Item{
		Module: s.mod,
		Key:    types.ItemKey("m", name),
		Name:   s.in.Intern(name),
		Kind:   types.KindConst,
		Span:   s.span(),
	})
	s.items.Get(id).Decl = &types.ConstDecl{Type: ty, Value: v, HasValue: true}
	return id
}

func (s *sharedWorld) fnConst(fn types.ItemID, arg types.TypeID) types.ConstID {
	fnT := s.tab.Fn(types.FnType{Params: []types.FnParam{{Type: arg}}, Result: arg})
	return s.consts.Intern(types.ConstValue{
		Type:  fnT,
		Align: 8,
		Bytes: make([]byte, 8),
		Relocs: []types.Reloc{{
			Offset: 0,
			Kind:   types.RelocFn,
			Fn:     types.FnRef{Item: fn, Args: []types.GenericArg{ty(arg)}},
		}},
	})
}

func assertNoInstance(t *testing.T, in *Instances, name string) {
	t.Helper()
	for i := range in.List {
		if in.List[i].Name == name {
			t.Fatalf("rejected instance %s was collected", name)
		}
	}
}

func assertE0411(t *testing.T, ds []*diag.Diagnostic, callee, argType, instSub string) {
	t.Helper()
	if len(ds) != 1 || ds[0].Code != diag.E0411 {
		t.Fatalf("got %d diagnostics (%v), want one E0411", len(ds), ds)
	}
	d := ds[0]
	if !d.At.IsValid() {
		t.Errorf("E0411 has invalid span")
	}
	if f, ok := d.FactValue("callee"); !ok || f.Str != callee {
		t.Errorf("callee fact %q, want %q", f.Str, callee)
	}
	if f, ok := d.FactValue("type"); !ok || f.Str != argType {
		t.Errorf("type fact %q, want %q", f.Str, argType)
	}
	if f, ok := d.FactValue("instance"); !ok || !strings.Contains(f.Str, instSub) {
		t.Errorf("instance fact %q, want substring %q", f.Str, instSub)
	}
}

func TestSharedBeforeFail_FnRef(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		bad  bool
	}{
		{"cell-rejected", true},
		{"plain-accepted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sw := &sharedWorld{world: newWorld(), bad: map[types.TypeID]bool{}}
			argT := sw.named("W")
			if tc.bad {
				sw.bad[argT] = true
			}
			run := sw.sharedFn("Run")
			fnT := sw.tab.Fn(types.FnType{Params: []types.FnParam{{Type: argT}}, Result: argT})

			// Generic caller taking RvFnRef of Run[T].
			p0 := sw.tab.Param(0)
			genFnT := sw.tab.Fn(types.FnType{Params: []types.FnParam{{Type: p0}}, Result: p0})
			holder := sw.fn("Hold", 1, nil, genFnT)
			hb := sw.body(holder)
			hb.assign(mir.ReturnLocal, mir.Rvalue{
				Kind: mir.RvFnRef,
				Fn:   mir.FnRef{Item: run, Args: hb.b.AddGenericArgs(ty(p0))},
				Type: genFnT,
			})
			hb.ret()

			entry := sw.fn("Main", 0, nil, fnT)
			eb := sw.body(entry)
			eb.call(holder, []types.GenericArg{ty(argT)}, mir.ReturnLocal)
			eb.ret()

			in, ds := Collect(sw, []Root{mainRoot(entry)}, Options{Validate: true})
			if tc.bad {
				assertE0411(t, ds, "Run", "W", "m.Hold[W]")
				assertNoInstance(t, in, "m.Run[W]")
			} else {
				if len(ds) != 0 {
					t.Fatalf("unexpected diagnostics: %v", ds)
				}
				inst := sw.inst(t, in, "m.Run[W]")
				if !inst.AddrTaken {
					t.Fatalf("m.Run[W] should be address-taken")
				}
			}
		})
	}
}

func TestSharedBeforeFail_ConstReloc(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		nested bool
		bad    bool
	}{
		{"direct-cell-rejected", false, true},
		{"direct-plain-accepted", false, false},
		{"nested-cell-rejected", true, true},
		{"nested-plain-accepted", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sw := &sharedWorld{world: newWorld(), bad: map[types.TypeID]bool{}}
			argT := sw.named("W")
			if tc.bad {
				sw.bad[argT] = true
			}
			run := sw.sharedFn("Run")
			fc := sw.fnConst(run, argT)
			cid := fc
			if tc.nested {
				ptrT := sw.tab.Ref(sw.consts.Get(fc).Type)
				cid = sw.consts.Intern(types.ConstValue{
					Type:  ptrT,
					Align: 8,
					Bytes: make([]byte, 8),
					Relocs: []types.Reloc{{
						Offset: 0,
						Kind:   types.RelocData,
						Data:   fc,
					}},
				})
			}
			cItem := sw.constItem("BadFn", cid)
			entry := sw.fn("Main", 0, nil, sw.consts.Get(cid).Type)
			eb := sw.body(entry)
			eb.assign(mir.ReturnLocal, mir.Rvalue{Kind: mir.RvConstRef, Item: cItem, Type: sw.consts.Get(cid).Type})
			eb.ret()

			in, ds := Collect(sw, []Root{mainRoot(entry)}, Options{Validate: true})
			if tc.bad {
				assertE0411(t, ds, "Run", "W", "m.Main")
				assertNoInstance(t, in, "m.Run[W]")
			} else {
				if len(ds) != 0 {
					t.Fatalf("unexpected diagnostics: %v", ds)
				}
				sw.inst(t, in, "m.Run[W]")
			}
		})
	}
}

func TestSharedBeforeFail_ValueRoot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		bad  bool
	}{
		{"cell-rejected", true},
		{"plain-accepted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sw := &sharedWorld{world: newWorld(), bad: map[types.TypeID]bool{}}
			argT := sw.named("W")
			if tc.bad {
				sw.bad[argT] = true
			}
			run := sw.sharedFn("Run")
			fc := sw.fnConst(run, argT)
			cItem := sw.constItem("Table", fc)

			// RootValue alone (no function roots at all): collector.nodes starts empty.
			in, ds := Collect(sw, []Root{{Kind: RootValue, Item: cItem}}, Options{Validate: true})
			if tc.bad {
				assertE0411(t, ds, "Run", "W", "m.Table")
				if len(in.List) != 0 {
					var names []string
					for i := range in.List {
						names = append(names, in.List[i].Name)
					}
					t.Fatalf("collected %v, want none", slices.Compact(names))
				}
			} else {
				if len(ds) != 0 {
					t.Fatalf("unexpected diagnostics: %v", ds)
				}
				inst := sw.inst(t, in, "m.Run[W]")
				if !inst.AddrTaken {
					t.Fatalf("m.Run[W] should be address-taken")
				}
			}
		})
	}
}

type sharedReadWorld struct {
	*sharedWorld
	fields map[types.ItemID]bool
	shapes map[types.ItemID]bool
}

func newSharedReadWorld() *sharedReadWorld {
	return &sharedReadWorld{
		sharedWorld: &sharedWorld{world: newWorld(), bad: map[types.TypeID]bool{}},
		fields:      map[types.ItemID]bool{},
		shapes:      map[types.ItemID]bool{},
	}
}

func (s *sharedReadWorld) ReadFields(item types.ItemID) { s.fields[item] = true }
func (s *sharedReadWorld) ReadShape(item types.ItemID)  { s.shapes[item] = true }

func (s *sharedReadWorld) structItem(name string) types.ItemID {
	id := s.items.AddItem(&types.Item{
		Module: s.mod,
		Key:    types.ItemKey("m", name),
		Name:   s.in.Intern(name),
		Kind:   types.KindStruct,
		Span:   s.span(),
	})
	s.items.Get(id).Decl = &types.StructDecl{}
	return id
}

func TestSharedBeforeFail_RecordInlineCellReads(t *testing.T) {
	t.Parallel()

	t.Run("phantom-poly-recursion", func(t *testing.T) {
		t.Parallel()
		rw := newSharedReadWorld()
		run := rw.sharedFn("Run")
		p0 := rw.tab.Param(0)

		phantomID := rw.structItem("Phantom")
		rw.items.Get(phantomID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("n"), Type: types.Int},
		}

		polyID := rw.structItem("Poly")
		polyOpt := rw.tab.Named(polyID, []types.GenericArg{ty(rw.tab.Optional(p0))})
		rw.items.Get(polyID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("next"), Type: rw.tab.Named(phantomID, []types.GenericArg{ty(polyOpt)})},
		}

		polyInt := rw.tab.Named(polyID, []types.GenericArg{ty(types.Int)})
		if m := CheckSharedBeforeFail(rw, rw.SharedBeforeFailCellPredicate(), run, []types.GenericArg{ty(polyInt)}, 1); m != nil {
			t.Fatalf("unexpected miss: %+v", m)
		}
		for _, id := range []types.ItemID{polyID, phantomID} {
			if !rw.fields[id] || !rw.shapes[id] {
				t.Errorf("missing fields/shape read for %s (fields=%v shape=%v)", rw.items.Get(id).Key, rw.fields[id], rw.shapes[id])
			}
		}
	})

	t.Run("rawptr-poly-recursion", func(t *testing.T) {
		t.Parallel()
		rw := newSharedReadWorld()
		run := rw.sharedFn("Run")
		p0 := rw.tab.Param(0)

		wrapID := rw.structItem("Wrap")
		rw.items.Get(wrapID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("p"), Type: rw.tab.RawPtr(p0)},
		}

		polyID := rw.structItem("Poly")
		polyOpt := rw.tab.Named(polyID, []types.GenericArg{ty(rw.tab.Optional(p0))})
		rw.items.Get(polyID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("next"), Type: rw.tab.Named(wrapID, []types.GenericArg{ty(polyOpt)})},
		}

		polyInt := rw.tab.Named(polyID, []types.GenericArg{ty(types.Int)})
		if m := CheckSharedBeforeFail(rw, rw.SharedBeforeFailCellPredicate(), run, []types.GenericArg{ty(polyInt)}, 1); m != nil {
			t.Fatalf("unexpected miss: %+v", m)
		}
		for _, id := range []types.ItemID{polyID, wrapID} {
			if !rw.fields[id] || !rw.shapes[id] {
				t.Errorf("missing fields/shape read for %s (fields=%v shape=%v)", rw.items.Get(id).Key, rw.fields[id], rw.shapes[id])
			}
		}
	})

	t.Run("by-value-poly-cycle", func(t *testing.T) {
		t.Parallel()
		rw := newSharedReadWorld()
		run := rw.sharedFn("Run")
		p0 := rw.tab.Param(0)

		cycleID := rw.structItem("Cycle")
		rw.items.Get(cycleID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("next"), Type: rw.tab.Named(cycleID, []types.GenericArg{ty(rw.tab.Optional(p0))})},
		}

		cycleInt := rw.tab.Named(cycleID, []types.GenericArg{ty(types.Int)})
		if m := CheckSharedBeforeFail(rw, rw.SharedBeforeFailCellPredicate(), run, []types.GenericArg{ty(cycleInt)}, 1); m != nil {
			t.Fatalf("unexpected miss: %+v", m)
		}
		if !rw.fields[cycleID] || !rw.shapes[cycleID] {
			t.Errorf("missing fields/shape read for Cycle (fields=%v shape=%v)", rw.fields[cycleID], rw.shapes[cycleID])
		}
	})

	t.Run("branching-by-value-poly-cycle", func(t *testing.T) {
		t.Parallel()
		rw := newSharedReadWorld()
		run := rw.sharedFn("Run")
		p0 := rw.tab.Param(0)
		one := types.ConstArg{Kind: types.CAValue, Value: intConst(rw.consts, 1)}

		branchID := rw.structItem("Branch")
		rw.items.Get(branchID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("a"), Type: rw.tab.Named(branchID, []types.GenericArg{ty(rw.tab.Optional(p0))})},
			{Name: rw.in.Intern("b"), Type: rw.tab.Named(branchID, []types.GenericArg{ty(rw.tab.Array(one, p0))})},
		}

		branchInt := rw.tab.Named(branchID, []types.GenericArg{ty(types.Int)})
		if m := CheckSharedBeforeFail(rw, rw.SharedBeforeFailCellPredicate(), run, []types.GenericArg{ty(branchInt)}, 1); m != nil {
			t.Fatalf("unexpected miss: %+v", m)
		}
		if !rw.fields[branchID] || !rw.shapes[branchID] {
			t.Errorf("missing fields/shape read for Branch (fields=%v shape=%v)", rw.fields[branchID], rw.shapes[branchID])
		}
	})

	t.Run("nested-generic-inline-field", func(t *testing.T) {
		t.Parallel()
		rw := newSharedReadWorld()
		run := rw.sharedFn("Run")
		p0 := rw.tab.Param(0)

		leafID := rw.structItem("Leaf")
		boxedID := rw.structItem("Boxed")
		rw.items.Get(boxedID).Decl.(*types.StructDecl).Fields = []types.FieldDecl{
			{Name: rw.in.Intern("v"), Type: p0},
		}

		leafT := rw.tab.Named(leafID, nil)
		inner := rw.tab.Named(boxedID, []types.GenericArg{ty(leafT)})
		outer := rw.tab.Named(boxedID, []types.GenericArg{ty(inner)})
		if m := CheckSharedBeforeFail(rw, rw.SharedBeforeFailCellPredicate(), run, []types.GenericArg{ty(outer)}, 1); m != nil {
			t.Fatalf("unexpected miss: %+v", m)
		}
		for _, id := range []types.ItemID{boxedID, leafID} {
			if !rw.fields[id] || !rw.shapes[id] {
				t.Errorf("missing fields/shape read for %s (fields=%v shape=%v)", rw.items.Get(id).Key, rw.fields[id], rw.shapes[id])
			}
		}
	})
}
