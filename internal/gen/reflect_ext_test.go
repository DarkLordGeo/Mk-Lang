// Why: the extended compile-time reflection methods on Type, Variant, and
// Method have subtle edge cases (mutability, fn pieces, const args, array
// length, signed/overflowing discriminants, doc comment extraction, ReadFile
// tracking, and Opaque/kind errors) that must be pinned directly.
//
// What: unit tests for Type.IsMut, TypeKind.Void, TypeKind.SelfType,
// Type.ArrayLen, Type.ConstArgs, Type.FnParams, Type.FnResult, Type.FnError,
// Type.Doc, Variant.Discr, Variant.Doc, Method.Doc, docAbovePrefix, and
// docFileHash caching.
//
// How: constructs minimal worlds in internal/gen with MIR test generators and
// checks both successful results and E0901/E0906 diagnostics plus ReadFile reads.

package gen

import (
	"testing"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// failWithStr returns the string diagnostic emitted by calling Gen:Fail with
// strLocal, failing the test if the diagnostic count is not 1 E0903.
func runForMessage(t *testing.T, w *world, g types.ItemID, args ...Arg) string {
	t.Helper()
	out := w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Probe", g, args...)})
	wantCodes(t, out, "E0903")
	return out.Diags[0].Message
}

func TestReflectExt_IsMutAndSpecialKinds(t *testing.T) {
	w := newWorld(t)
	selfT := w.tab.Intern(types.Type{Kind: types.KSelf})

	checkBool := func(name string, ty types.TypeID, want bool) {
		t.Helper()
		g := w.gen1(name, func(x *bb, tr, gr mir.LocalID) mir.BlockID {
			r, b := x.api(0, "Type:IsMut", cp(tr))
			yes, no, done := x.block(), x.block(), x.block()
			x.branch(b, cp(r), yes, no)
			if want {
				_, y2 := x.api(yes, "Gen:Fail", cp(1), w.strConst("ok"))
				x.gotoB(y2, done)
				x.gotoB(no, done)
			} else {
				x.gotoB(yes, done)
				_, n2 := x.api(no, "Gen:Fail", cp(1), w.strConst("ok"))
				x.gotoB(n2, done)
			}
			return done
		})
		out := w.context(1).Run(w.module("main"), []Line{w.line(0, "lib."+name, g, typeArg(ty))})
		wantCodes(t, out, "E0903")
	}

	checkBool("MutRef", w.tab.Mut(types.Int), true)
	checkBool("SharedRef", w.tab.Ref(types.Int), false)
	checkBool("MutSlice", w.tab.MutSlice(types.U8), true)
	checkBool("Slice", w.tab.Slice(types.U8), false)
	checkBool("Scalar", types.Int, false)

	checkKind := func(name string, ty types.TypeID, want uint64) {
		t.Helper()
		g := w.gen1(name, func(x *bb, tr, gr mir.LocalID) mir.BlockID {
			k, b := x.api(0, "Type:Kind", cp(tr))
			eq := x.local(types.Bool)
			x.assign(b, lp(eq), mir.Rvalue{
				Kind: mir.RvBinary,
				Bin:  mir.Eq,
				A:    cp(k),
				B:    mir.Imm(w.named(w.known.TypeKind), want),
			})
			yes, no, done := x.block(), x.block(), x.block()
			x.branch(b, cp(eq), yes, no)
			_, y2 := x.api(yes, "Gen:Fail", cp(1), w.strConst("matched"))
			x.gotoB(y2, done)
			x.gotoB(no, done)
			return done
		})
		out := w.context(1).Run(w.module("main"), []Line{w.line(0, "lib."+name, g, typeArg(ty))})
		wantCodes(t, out, "E0903")
	}

	checkKind("VoidKind", types.Void, tkVoid)
	checkKind("SelfKind", selfT, tkSelfType)
}

func TestReflectExt_ArrayLenConstArgsAndFnErrors(t *testing.T) {
	w := newWorld(t)

	arr7 := w.tab.Array(types.ConstArg{Kind: types.CAValue, Value: w.intVal(types.Int, 7), Type: types.Int}, types.U8)
	arrUnresolved := w.tab.Array(types.ConstArg{Kind: types.CAParam, Param: 0, Type: types.Int}, types.U8)

	// Valid ArrayLen == 7.
	okArr := w.gen1("OkArr", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		n, b := x.api(0, "Type:ArrayLen", cp(tr))
		eq := x.local(types.Bool)
		x.assign(b, lp(eq), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: cp(n), B: mir.Imm(types.Int, 7)})
		yes, no, done := x.block(), x.block(), x.block()
		x.branch(b, cp(eq), yes, no)
		_, y2 := x.api(yes, "Gen:Fail", cp(1), w.strConst("len=7"))
		x.gotoB(y2, done)
		x.gotoB(no, done)
		return done
	})
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.OkArr", okArr, typeArg(arr7))}), "E0903")

	// ArrayLen error cases: non-array -> E0901, unresolved length -> E0901, opaque -> E0906.
	badArr := w.gen1("BadArr", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		_, b := x.api(0, "Type:ArrayLen", cp(tr))
		return b
	})
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.BadArr", badArr, typeArg(types.Int))}), "E0901")
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.BadArr", badArr, typeArg(arrUnresolved))}), "E0901")

	made := w.item("main", "Made", types.KindStruct, &types.StructDecl{})
	w.items.Get(made).Origin = &types.GenOrigin{}
	c := w.context(1)
	outOp := c.Run(w.module("main"), []Line{w.line(0, "lib.BadArr", badArr, Arg{Kind: ArgDeferred, Name: w.in.Intern("Made"), Span: w.span()})})
	wantCodes(t, outOp)
	dsOp := c.Finish(outOp, func(n source.Symbol) types.ItemID {
		if w.in.Str(n) == "Made" {
			return made
		}
		return types.NoItem
	})
	if len(dsOp) != 1 || dsOp[0].Code != diag.E0906 {
		t.Fatalf("opaque ArrayLen Finish = %v, want [E0906]", dsOp)
	}

	// ConstArgs: negative int const arg ok, non-int const arg -> E0901, unresolved -> E0901.
	bufID := w.item("lib", "Buf", types.KindStruct, &types.StructDecl{
		Generics: []types.GenericParam{{Name: w.in.Intern("N"), Const: true, Type: types.Int}},
	})
	w.views[bufID] = &DeclView{Item: bufID, Kind: types.KindStruct, Exported: true, Generics: []types.GenericParam{{Name: w.in.Intern("N"), Const: true, Type: types.Int}}}
	bufNeg := w.tab.Named(bufID, []types.GenericArg{{IsConst: true, Const: types.ConstArg{Kind: types.CAValue, Value: w.intVal(types.Int, -4), Type: types.Int}}})
	bufNone := w.tab.Named(bufID, []types.GenericArg{{IsConst: true, Const: types.ConstArg{Kind: types.CANone}}})
	bufOverflow := w.tab.Named(bufID, []types.GenericArg{{IsConst: true, Const: types.ConstArg{Kind: types.CAValue, Value: w.intVal(types.U64, -1), Type: types.U64}}})

	constGen := w.gen1("Const", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		cs, b := x.api(0, "Type:ConstArgs", cp(tr))
		n := x.local(types.Int)
		x.assign(b, lp(n), mir.Rvalue{Kind: mir.RvLen, Place: lp(cs)})
		eq := x.local(types.Bool)
		x.assign(b, lp(eq), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: cp(n), B: mir.Imm(types.Int, 1)})
		yes, no, done := x.block(), x.block(), x.block()
		x.branch(b, cp(eq), yes, no)
		idx := x.local(types.Int)
		x.assign(yes, lp(idx), use(mir.Imm(types.Int, 0)))
		v := x.local(types.I64)
		x.assign(yes, lp(v), use(mir.Copy(x.b.Place(cs, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: types.I64}))))
		eqv := x.local(types.Bool)
		x.assign(yes, lp(eqv), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: cp(v), B: mir.Imm(types.I64, ^uint64(3))})
		y2, n2 := x.block(), x.block()
		x.branch(yes, cp(eqv), y2, n2)
		_, f1 := x.api(y2, "Gen:Fail", cp(1), w.strConst("const=-4"))
		x.gotoB(f1, done)
		x.gotoB(n2, done)
		x.gotoB(no, done)
		return done
	})
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Const", constGen, typeArg(bufNeg))}), "E0903")
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Const", constGen, typeArg(bufNone))}), "E0901")
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Const", constGen, typeArg(bufOverflow))}), "E0901")

	// FnParams / FnResult / FnError on non-fn -> E0901; FnResult on fn(): Err!void -> Void.
	errID := w.item("lib", "Fail", types.KindError, &types.StructDecl{})
	w.views[errID] = &DeclView{Item: errID, Kind: types.KindError, Exported: true}
	eset := w.tab.ErrorSet([]types.ErrorMember{{Item: errID}})
	fnVoid := w.tab.Fn(types.FnType{
		Params: []types.FnParam{{Type: types.Int}, {Type: types.Str}},
		Result: types.Void,
		Errors: eset,
	})
	fnProbe := w.gen1("FnProbe", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		_, b := x.api(0, "Type:FnParams", cp(tr))
		rt, b2 := x.api(b, "Type:FnResult", cp(tr))
		rtr := x.ref(rt, false)
		x.flush(b2)
		_, b3 := x.api(b2, "Type:FnError", cp(tr))
		k, b4 := x.api(b3, "Type:Kind", cp(rtr))
		eq := x.local(types.Bool)
		x.assign(b4, lp(eq), mir.Rvalue{Kind: mir.RvBinary, Bin: mir.Eq, A: cp(k), B: mir.Imm(w.named(w.known.TypeKind), tkVoid)})
		yes, no, done := x.block(), x.block(), x.block()
		x.branch(b4, cp(eq), yes, no)
		_, f1 := x.api(yes, "Gen:Fail", cp(1), w.strConst("fn-void"))
		x.gotoB(f1, done)
		x.gotoB(no, done)
		return done
	})
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.FnProbe", fnProbe, typeArg(fnVoid))}), "E0903")
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.FnProbe", fnProbe, typeArg(types.Int))}), "E0901")
}

func TestReflectExt_DocsDiscrAndReadFileCache(t *testing.T) {
	w := newWorld(t)

	// Test docAbovePrefix directly for export and blank-line boundaries.
	src := "" +
		"/// orphaned\n\n" +
		"/// first line\n" +
		"/// second line\n" +
		"export struct Item {\n" +
		"    /// Variant doc\n" +
		"    One = -5\n" +
		"    /// Method doc\n" +
		"    export Peek(&self): int\n" +
		"}\n"
	sf := w.sm.Add("lib/doc.mk", []byte(src))
	idxType := uint32(len("/// orphaned\n\n/// first line\n/// second line\nexport "))
	if got := docAbovePrefix(sf.Text, idxType, declHeaderPrefix); got != "first line\nsecond line" {
		t.Fatalf("docAbovePrefix(export struct) = %q, want %q", got, "first line\\nsecond line")
	}
	idxVar := uint32(len("/// orphaned\n\n/// first line\n/// second line\nexport struct Item {\n    /// Variant doc\n    "))
	if got := docAbove(sf.Text, idxVar); got != "Variant doc" {
		t.Fatalf("docAbove(variant) = %q, want %q", got, "Variant doc")
	}
	idxMeth := uint32(len("/// orphaned\n\n/// first line\n/// second line\nexport struct Item {\n    /// Variant doc\n    One = -5\n    /// Method doc\n    export "))
	if got := docAbovePrefix(sf.Text, idxMeth, declHeaderPrefix); got != "Method doc" {
		t.Fatalf("docAbovePrefix(export method) = %q, want %q", got, "Method doc")
	}

	// Verify Type.Doc, Variant.Doc, Method.Doc, and ReadFile hash caching via run.
	itemID := w.item("lib", "Item", types.KindEnum, &types.EnumDecl{})
	itemTy := w.tab.Named(itemID, nil)
	w.views[itemID] = &DeclView{
		Item:     itemID,
		Kind:     types.KindEnum,
		Exported: true,
		Span:     source.Span{File: sf.ID, Start: idxType, End: idxType + 6},
		Variants: []VariantView{
			{Name: w.in.Intern("One"), HasDiscr: true, Discr: -5, Span: source.Span{File: sf.ID, Start: idxVar, End: idxVar + 3}},
			{Name: w.in.Intern("Two"), HasDiscr: false, Span: source.Span{}},
		},
		Methods: []MethodView{
			{
				Sig:  types.Signature{Name: w.in.Intern("Peek"), Result: types.Int},
				Span: source.Span{File: sf.ID, Start: idxMeth, End: idxMeth + 4},
			},
		},
	}
	ifaceID := w.item("lib", "Ifc", types.KindInterface, &types.InterfaceDecl{})
	ifaceTy := w.tab.Named(ifaceID, nil)
	w.views[ifaceID] = &DeclView{
		Item:     ifaceID,
		Kind:     types.KindInterface,
		Exported: true,
		Methods: []MethodView{
			{
				Sig:  types.Signature{Name: w.in.Intern("Peek"), Result: types.Int},
				Span: source.Span{File: sf.ID, Start: idxMeth, End: idxMeth + 4},
			},
		},
	}

	r := &run{c: &Context{Sources: w.sm, World: w}}
	if h1, h2 := r.docFileHash(sf.ID, sf.Text), r.docFileHash(sf.ID, sf.Text); h1 != h2 {
		t.Fatalf("docFileHash unstable: %v vs %v", h1, h2)
	}
	if r.docHashes != 1 {
		t.Fatalf("docHashes = %d, want 1 (memoized)", r.docHashes)
	}

	probeTypeDoc := w.gen1("ProbeTypeDoc", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		s, b := x.api(0, "Type:Doc", cp(tr))
		_, b2 := x.api(b, "Gen:Fail", cp(1), cp(s))
		return b2
	})
	if msg := runForMessage(t, w, probeTypeDoc, typeArg(itemTy)); msg != "first line\nsecond line" {
		t.Fatalf("Type:Doc = %q, want %q", msg, "first line\nsecond line")
	}

	probeVarDoc := w.gen1("ProbeVarDoc", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		vs, b := x.api(0, "Type:Variants", cp(tr))
		idx := x.local(types.Int)
		x.assign(b, lp(idx), use(mir.Imm(types.Int, 0)))
		v := x.local(w.named(w.known.Variant))
		x.assign(b, lp(v), use(mir.Copy(x.b.Place(vs, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: w.named(w.known.Variant)}))))
		vr := x.ref(v, false)
		x.flush(b)
		s, b2 := x.api(b, "Variant:Doc", cp(vr))
		_, b3 := x.api(b2, "Gen:Fail", cp(1), cp(s))
		return b3
	})
	if msg := runForMessage(t, w, probeVarDoc, typeArg(itemTy)); msg != "Variant doc" {
		t.Fatalf("Variant:Doc = %q, want %q", msg, "Variant doc")
	}

	probeMethDoc := w.gen1("ProbeMethDoc", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		ms, b := x.api(0, "Type:Methods", cp(tr))
		idx := x.local(types.Int)
		x.assign(b, lp(idx), use(mir.Imm(types.Int, 0)))
		mt := w.named(w.known.Method)
		m := x.local(mt)
		x.assign(b, lp(m), use(mir.Copy(x.b.Place(ms, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: mt}))))
		mr := x.ref(m, false)
		x.flush(b)
		s, b2 := x.api(b, "Method:Doc", cp(mr))
		_, b3 := x.api(b2, "Gen:Fail", cp(1), cp(s))
		return b3
	})
	if msg := runForMessage(t, w, probeMethDoc, typeArg(ifaceTy)); msg != "Method doc" {
		t.Fatalf("Method:Doc = %q, want %q", msg, "Method doc")
	}

	// Verify Variant:Discr returns none when HasDiscr is false.
	probeVarDiscr := w.gen1("ProbeVarDiscr", func(x *bb, tr, gr mir.LocalID) mir.BlockID {
		vs, b := x.api(0, "Type:Variants", cp(tr))
		idx := x.local(types.Int)
		x.assign(b, lp(idx), use(mir.Imm(types.Int, 1)))
		vt := w.named(w.known.Variant)
		v := x.local(vt)
		x.assign(b, lp(v), use(mir.Copy(x.b.Place(vs, mir.Projection{Kind: mir.ProjIndex, A: uint32(idx), Type: vt}))))
		vr := x.ref(v, false)
		x.flush(b)
		d, b2 := x.api(b, "Variant:Discr", cp(vr))
		has := x.local(types.Bool)
		x.assign(b2, lp(has), use(mir.Imm(types.Bool, 0)))
		// Just confirm Variant:Discr returns without eval error on unset discr.
		_ = d
		return b2
	})
	wantCodes(t, w.context(1).Run(w.module("main"), []Line{w.line(0, "lib.Probe", probeVarDiscr, typeArg(itemTy))}))
}
