// Why: mono collection must enforce Signature.SharedBeforeFail on every way a
// closed generic instance can be reached, not only direct calls: function
// values (RvFnRef), function relocations inside consts (RelocFn) and emitted
// value roots (RootValue).
// What: TestSharedBeforeFail_FnRef, TestSharedBeforeFail_ConstReloc and
// TestSharedBeforeFail_ValueRoot.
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
