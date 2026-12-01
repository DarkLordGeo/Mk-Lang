// Why: keep reflection methods modular while internal/gen/reflect.go stays under
// the repository line limit.
//
// What: Type.IsMut, Type.ArrayLen, Type.ConstArgs, Type.FnParams, Type.FnResult,
// Type.FnError, Type.Doc, Variant.Discr, Variant.Doc, Method.Doc and helpers.
//
// How: queries stage-4 type metadata, const generic arguments, enum variant
// discriminants and source doc comments (recording ReadFile once per file as
// Field.Doc does) through eval.Machine.

package gen

import (
	"math"
	"slices"
	"strings"

	"mk/internal/eval"
	"mk/internal/source"
	"mk/internal/types"
)

func (r *run) typeIsMut(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.typeArg(m, c, 0)
	if err != nil {
		return err
	}
	mut := false
	if h.opaque == source.NoSymbol && h.iface == types.NoItem && h.id != types.NoType {
		k := r.c.Types.Get(h.id).Kind
		mut = k == types.KMut || k == types.KMutSlice
	}
	m.SetBool(c.Result, mut)
	return nil
}

func (r *run) typeArrayLen(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.typeArg(m, c, 0)
	if err != nil {
		return err
	}
	if h.opaque != source.NoSymbol {
		return r.opaqueFail(h, c.Span, "Type.ArrayLen")
	}
	if r.kind(h) != tkArray {
		return fail("gen: Type.ArrayLen of %s, which is not an array", r.text(h))
	}
	n, err := r.constArgI64(r.c.Types.Get(h.id).Len, "Type.ArrayLen")
	if err != nil {
		return err
	}
	if n < 0 || (r.c.Target.PointerBytes == 4 && n > math.MaxInt32) {
		return fail("gen: Type.ArrayLen %d out of target int range", n)
	}
	m.SetInt(c.Result, n)
	return nil
}

func (r *run) typeConstArgs(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.typeArg(m, c, 0)
	if err != nil {
		return err
	}
	if h.opaque != source.NoSymbol {
		return r.opaqueFail(h, c.Span, "Type.ConstArgs")
	}
	var xs []int64
	if h.id != types.NoType {
		if t := r.c.Types.Get(h.id); t.Kind == types.KNamed {
			for _, a := range t.Args {
				if !a.IsConst {
					continue
				}
				v, err := r.constArgI64(a.Const, "Type.ConstArgs")
				if err != nil {
					return err
				}
				xs = append(xs, v)
			}
		}
	}
	m.SetI64s(c.Result, xs)
	return nil
}

func (r *run) constArgI64(a types.ConstArg, what string) (int64, *types.EvalError) {
	if a.Kind != types.CAValue {
		return 0, fail("gen: %s of non-constant argument", what)
	}
	cv := r.c.Consts.Get(a.Value)
	ty := r.c.Types.Get(cv.Type)
	if !ty.IsInteger() || len(cv.Bytes) == 0 || len(cv.Bytes) > 8 {
		return 0, fail("gen: %s of non-integer constant `%s`", what, r.c.Types.ConstString(a.Value))
	}
	u := types.LoadUint(cv.Bytes, len(cv.Bytes))
	if ty.Signed {
		bits := uint(len(cv.Bytes) * 8)
		if bits < 64 {
			shift := 64 - bits
			return int64(u<<shift) >> shift, nil
		}
		return int64(u), nil
	}
	if u > math.MaxInt64 {
		return 0, fail("gen: %s value %d overflows i64", what, u)
	}
	return int64(u), nil
}

func (r *run) fnTypeArg(m *eval.Machine, c *eval.Call, what string) (*types.FnType, *types.EvalError) {
	h, err := r.typeArg(m, c, 0)
	if err != nil {
		return nil, err
	}
	if h.opaque != source.NoSymbol {
		return nil, r.opaqueFail(h, c.Span, what)
	}
	if r.kind(h) != tkFn {
		return nil, fail("gen: %s of %s, which is not a fn type", what, r.text(h))
	}
	return r.c.Types.Get(h.id).Fn, nil
}

func (r *run) typeFnParams(m *eval.Machine, c *eval.Call) *types.EvalError {
	fn, err := r.fnTypeArg(m, c, "Type.FnParams")
	if err != nil {
		return err
	}
	hs := make([]uint32, 0, len(fn.Params))
	for _, p := range fn.Params {
		if err := r.checked(p.Type, "Type.FnParams"); err != nil {
			return err
		}
		r.params = append(r.params, paramH{name: source.NoSymbol, typ: r.newType(hostType{id: p.Type})})
		hs = append(hs, uint32(len(r.params)-1))
	}
	m.SetHandles(c.Result, elemType(m, r, c), hs)
	return nil
}

func (r *run) typeFnResult(m *eval.Machine, c *eval.Call) *types.EvalError {
	fn, err := r.fnTypeArg(m, c, "Type.FnResult")
	if err != nil {
		return err
	}
	if err := r.checked(fn.Result, "Type.FnResult"); err != nil {
		return err
	}
	m.SetHandle(c.Result, r.newType(hostType{id: fn.Result}))
	return nil
}

func (r *run) typeFnError(m *eval.Machine, c *eval.Call) *types.EvalError {
	fn, err := r.fnTypeArg(m, c, "Type.FnError")
	if err != nil {
		return err
	}
	if fn.Errors == types.EmptyErrors {
		m.SetOptHandle(c.Result, false, 0)
		return nil
	}
	var errType types.TypeID
	if ms := r.c.Types.Members(fn.Errors); len(ms) == 1 && !ms[0].IsParam {
		errType = r.c.Types.Named(ms[0].Item, nil)
	} else {
		errType = r.c.Types.ErrorSetType(fn.Errors)
	}
	if err := r.checked(errType, "Type.FnError"); err != nil {
		return err
	}
	m.SetOptHandle(c.Result, true, r.newType(hostType{id: errType}))
	return nil
}

func (r *run) variantDiscr(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.arg(m, c, 0, len(r.variants), "Variant")
	if err != nil {
		return err
	}
	v := r.variants[h]
	m.SetOptI64(c.Result, v.hasDiscr, v.discr)
	return nil
}

func (r *run) typeDoc(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.typeArg(m, c, 0)
	if err != nil {
		return err
	}
	if h.opaque != source.NoSymbol {
		return r.opaqueFail(h, c.Span, "Type.Doc")
	}
	it := r.itemOf(h)
	if it == types.NoItem {
		m.SetStr(c.Result, "")
		return nil
	}
	v, err := r.view(it)
	if err != nil {
		return err
	}
	r.identity(m, h)
	m.SetStr(c.Result, r.docAtSpan(m, v.Span, true))
	return nil
}

func (r *run) variantDoc(m *eval.Machine, c *eval.Call) *types.EvalError {
	h, err := r.arg(m, c, 0, len(r.variants), "Variant")
	if err != nil {
		return err
	}
	m.SetStr(c.Result, r.docAtSpan(m, r.variants[h].span, false))
	return nil
}

func (r *run) methodDoc(m *eval.Machine, c *eval.Call) *types.EvalError {
	mh, err := r.method(m, c)
	if err != nil {
		return err
	}
	m.SetStr(c.Result, r.docAtSpan(m, mh.span, true))
	return nil
}

func (r *run) docAtSpan(m *eval.Machine, sp source.Span, declHeader bool) string {
	if sp.File == source.NoFile || r.c.Sources == nil {
		return ""
	}
	f := r.c.Sources.File(sp.File)
	if f == nil {
		return ""
	}
	m.Reads().Add(types.Read{Kind: types.ReadFile, Name: f.Path, Hash: r.docFileHash(sp.File, f.Text)})
	if declHeader {
		return docAbovePrefix(f.Text, sp.Start, declHeaderPrefix)
	}
	return docAbove(f.Text, sp.Start)
}

func docAbovePrefix(text string, off uint32, okPrefix func(string) bool) string {
	if int(off) > len(text) {
		return ""
	}
	ls := strings.LastIndexByte(text[:off], '\n') + 1
	if !okPrefix(text[ls:off]) {
		return ""
	}
	var lines []string
	for end := ls; end > 0; {
		prev := strings.LastIndexByte(text[:end-1], '\n') + 1
		line := strings.TrimLeft(strings.TrimSuffix(text[prev:end-1], "\r"), " \t")
		if !strings.HasPrefix(line, "///") || strings.HasPrefix(line, "////") {
			break
		}
		lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "///"), " "))
		end = prev
	}
	slices.Reverse(lines)
	return strings.Join(lines, "\n")
}

func declHeaderPrefix(prefix string) bool {
	return !strings.ContainsAny(prefix, "{};\"") && !strings.Contains(prefix, "//")
}
