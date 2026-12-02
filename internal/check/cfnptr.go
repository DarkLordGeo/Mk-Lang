// Why: a C import binds a C function pointer as an Mk fn type (`?fn` in a
// struct field), which safe code could unwrap and call, running unchecked C
// code. A call through a fn value cannot know where the value came from. A
// COM-style struct whose first field points to a vtable of function pointers
// taking a pointer to the struct also emits methods whose vtable pointer safe
// code could have forged (such as via mem.Zeroed).
//
// What: cFnPointer, cFnRead, cFnPatField and cFnFields (E1101
// c-fn-pointer), cFnFieldsField and cFnFieldsAlt (such a struct meets no
// Fields[B], E0701), holdsFn, structItem, and cComMethod / isCComStruct
// (E1101 c-vtable-method).
//
// How: the obligation sits where the value leaves C: reading a field of a C
// import's struct whose type holds a fn (a fn, a ?fn, or an array of them)
// is E1101 outside unsafe, whether by a field expression, a match or
// destructure pattern that binds the field or matches it with anything but
// `_`, or a concrete fields loop over the struct, whose body is handed every
// field. A generic fields loop cannot tell, so outside its binding module
// such a struct meets no Fields[B] at all, in unsafe or not. Calling or
// naming a method on a C-import
// struct of the COM vtable shape (decided from the struct's type alone, never
// a body) is E1101 outside unsafe. The other ways out of C need unsafe
// already: a bodiless extern's call, an extern var and a raw pointer's pointee
// (E1103). A store into such a field reads nothing out of C and stays safe.

package check

import (
	"mk/internal/ast"
	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// cFnPointer is E1101 c-fn-pointer for fe, a read of field type ft of the
// struct it, unless fe is the target of a store.
func (u *unit) cFnPointer(fe *ast.FieldExpr, it *types.Item, ft types.TypeID) {
	if fe.ID() == u.cFnStore {
		return
	}
	u.cFnRead(fe.Span(), it, ft)
}

// cFnRead is E1101 c-fn-pointer at at, a read of field type ft of the
// struct it, when it is a C import's struct and ft holds a fn, outside
// unsafe and outside the binding module itself.
func (u *unit) cFnRead(at source.Span, it *types.Item, ft types.TypeID) {
	cimp := u.c.cfg.CImport
	if u.unsafeDepth > 0 || cimp == nil || it == nil || (u.m != nil && it.Module == u.m.ID) || !cimp(it.Module) || !u.holdsFn(ft) {
		return
	}
	u.err(diag.E1101, at, "reading a C function pointer needs an `unsafe \"reason\" { }` block: calling it runs C code").
		Text("operation", "c-fn-pointer")
}

// cFnPatField is cFnRead for a pattern field f matching field type ft of
// struct type t: binding the field, or matching it with any pattern but
// `_`, reads it.
func (u *unit) cFnPatField(f *ast.PatField, t, ft types.TypeID) {
	if _, wild := f.Pat.(*ast.WildcardPattern); wild {
		return
	}
	u.cFnRead(f.Span(), u.structItem(t), ft)
}

// cFnFields is cFnRead for a fields loop over struct type t, whose bodies
// read every field in fts: the loop's source at reads the first that holds
// a fn.
func (u *unit) cFnFields(at source.Span, t types.TypeID, fts []types.TypeID) {
	it := u.structItem(t)
	for _, ft := range fts {
		if u.holdsFn(ft) {
			u.cFnRead(at, it, ft)
			return
		}
	}
}

// structItem is the struct item named type t is, or nil.
func (u *unit) structItem(t types.TypeID) *types.Item {
	ty := u.tab.Get(t)
	if ty.Kind != types.KNamed || ty.Item == types.NoItem {
		return nil
	}
	it := u.c.cfg.Items.Get(ty.Item)
	if it.Kind != types.KindStruct {
		return nil
	}
	return it
}

// cFnFieldsField is the exported field of the struct it (declaration d,
// type arguments args) whose type holds a fn, when it is a C import's
// struct seen from a module other than its binding: env's viewer, and a
// viewer-less query counts as other. Such a struct meets no Fields[B]
// (fieldsSatisfy): a generic fields loop over it would hand its body the
// C function pointer, which an `if T is` branch can return as a callable
// fn, and an instance's unsafe context is unknown where the bound is met.
func (c *Checker) cFnFieldsField(env *Env, it *types.Item, d *types.StructDecl, args []types.GenericArg) (source.Symbol, bool) {
	cimp := c.cfg.CImport
	if cimp == nil || it == nil || !cimp(it.Module) || (env != nil && env.view != nil && env.view.ID == it.Module) {
		return 0, false
	}
	for _, f := range d.Fields {
		if f.Exported && holdsFnType(c.cfg.Types, c.subst(f.Type, args, types.NoType)) {
			return f.Name, true
		}
	}
	return 0, false
}

// cFnFieldsAlt adds to d, the failure of t to meet bound b, the C function
// pointer field that made a Fields bound fail (cFnFieldsField).
func (c *Checker) cFnFieldsAlt(d *diag.Diagnostic, env *Env, b types.Bound, t types.TypeID) {
	if b.Kind != types.BoundFields || t == types.Poison || t == types.NoType {
		return
	}
	ty := c.cfg.Types.Get(t)
	if ty.Kind != types.KNamed || ty.Item == types.NoItem {
		return
	}
	it := c.cfg.Items.Get(ty.Item)
	sd, ok := c.declOfItem(it).(*types.StructDecl)
	if !ok {
		return
	}
	if name, hit := c.cFnFieldsField(env, it, sd, ty.Args); hit {
		d.Alt("the field `" + c.cfg.Interner.Str(name) + "` holds a C function pointer, so a C import's struct meets no `Fields` bound outside its binding module; read its fields by name")
	}
}

// holdsFn reports a fn type, an optional one, or an array of either.
func (u *unit) holdsFn(t types.TypeID) bool {
	return holdsFnType(u.tab, t)
}

// holdsFnType is holdsFn over table tab.
func holdsFnType(tab *types.Table, t types.TypeID) bool {
	for {
		ty := tab.Get(t)
		switch ty.Kind {
		case types.KFn:
			return true
		case types.KOptional, types.KArray:
			t = ty.Elem
		default:
			return false
		}
	}
}

// cComMethod reports whether it is a method of a C-import struct whose first
// field points to a struct of function pointers that each take a pointer to
// the struct as their first parameter (decided from the struct's type alone).
func (u *unit) cComMethod(it types.ItemID) bool {
	cimp := u.c.cfg.CImport
	if cimp == nil || it == types.NoItem {
		return false
	}
	item := u.c.cfg.Items.Get(it)
	if item.Kind != types.KindFunc || item.Owner == types.NoItem {
		return false
	}
	owner := u.c.cfg.Items.Get(item.Owner)
	if !cimp(owner.Module) || (u.m != nil && (owner.Module == u.m.ID || item.Module == u.m.ID)) {
		return false
	}
	return u.isCComStruct(owner)
}

// isCComStruct reports whether owner is a struct whose first field points to
// a struct of function pointers (fn or ?fn) each taking *owner first.
func (u *unit) isCComStruct(owner *types.Item) bool {
	if owner.Kind != types.KindStruct {
		return false
	}
	sd, ok := u.c.declOfItem(owner).(*types.StructDecl)
	if !ok || len(sd.Fields) == 0 {
		return false
	}
	u.x.rec.fields(owner.Key, true)
	pt := u.tab.Get(sd.Fields[0].Type)
	if pt.Kind != types.KRawPtr {
		return false
	}
	vt := u.tab.Get(pt.Elem)
	if vt.Kind != types.KNamed {
		return false
	}
	vitem := u.c.cfg.Items.Get(vt.Item)
	if vitem.Kind != types.KindStruct {
		return false
	}
	vsd, ok := u.c.declOfItem(vitem).(*types.StructDecl)
	if !ok || len(vsd.Fields) == 0 {
		return false
	}
	u.x.rec.fields(vitem.Key, true)
	for _, vf := range vsd.Fields {
		vft := u.tab.Get(vf.Type)
		if vft.Kind == types.KOptional {
			vft = u.tab.Get(vft.Elem)
		}
		if vft.Kind != types.KFn || vft.Fn == nil || len(vft.Fn.Params) == 0 {
			return false
		}
		p0 := u.tab.Get(vft.Fn.Params[0].Type)
		if p0.Kind != types.KRawPtr {
			return false
		}
		ep := u.tab.Get(p0.Elem)
		if ep.Kind != types.KNamed || ep.Item != owner.ID {
			return false
		}
	}
	return true
}
