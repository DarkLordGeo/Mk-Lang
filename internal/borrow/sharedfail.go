// Why: a generic body is checked once for every instance, so it cannot see
// whether a by-value argument of type T holds a cell. Run[T](x: T): Full!void
// that calls x.Drain() (a shared borrow) and then fails changes nothing for
// T = i32, but for T = W { s: Spin[?Tok] } Drain may move the Tok out of x's
// cell and consume it; the caller, which still owns the bytes it passed,
// consumes the same Tok again on its error path (R2). The fact is computed
// in the body, as type parameters, and judged where T is known.
//
// What: openCells (the type parameters a type holds inline that may stand
// for a cell), openSite (a shared borrow of a by-value parameter of such a
// type), calleeShared, instanceCells (the judgement at a call or fn value
// of a generic instance), ifaceCells (a fallible interface call that takes
// a by-value value back on its error edge), fnName and unionU32.
//
// How: an open site goes into the parameter's changed set, flagged, so the
// path-sensitive E0411 machinery decides whether an error exit follows it;
// ret turns each flagged site an E0411 exit reaches into type parameters of
// the body's Signature.SharedBeforeFail (Result.SharedBeforeFail), which the
// driver publishes bottom-up by SCC. At an instance of a function with a
// non-empty set, an argument for one of its parameters that holds a cell of
// a value that is not plain (holdsMutexNonPlain) is E0411 at the instance,
// and one that holds a type parameter of this body that may stand for one
// puts that parameter in this body's own set.

package borrow

import (
	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// openSiteFlag marks a site of entry.changed as an open site (openSite).
// Real sites are dense statement numbers, far below it.
const openSiteFlag uint32 = 1 << 31

// openCells is the sorted indexes, in the body's Generics, of the type
// parameters that t holds inline (inlineFields: through [N]T, ?T, E!T,
// records, struct fields and enum payloads, never behind a reference or a
// raw pointer) and that neither Plain nor Freeze bounds: an instance may
// give such a parameter a type that holds a cell of a value that is not
// plain. Box[T] and List[T] hold their T behind a raw pointer, outside the
// bytes a by-value copy holds, so they hold none.
func (w *walker) openCells(t types.TypeID) []uint32 {
	if r, ok := w.open[t]; ok {
		return r
	}
	w.open[t] = nil // in progress: a type met again adds nothing more
	var out []uint32
	if ty := w.tab.Get(t); ty.Kind == types.KParam {
		if f := w.factsOf(t); f.Kind != types.Plain && !f.Freeze {
			out = []uint32{ty.Index}
		}
	} else {
		for _, f := range w.inlineFields(t) {
			out = unionU32(out, w.openCells(f))
		}
	}
	w.open[t] = out
	return out
}

// openSite records a shared borrow of by-value parameter r whose borrowed
// place holds the type parameters gens inline: the site, flagged, joins r's
// changed set, and an E0411 exit it reaches puts gens in the body's
// SharedBeforeFail (ret) instead of reporting.
func (c *checker) openSite(st *state, ctx *stmtCtx, r rootID, gens []uint32) {
	if len(gens) == 0 || !c.e0411Param(r) {
		return
	}
	s := c.site(ctx)
	c.openGens[s] = unionU32(c.openGens[s], gens)
	e := st.get(r)
	e.changed = c.sets.add(e.changed, s|openSiteFlag)
	c.put(st, r, e)
}

// calleeShared is item's SharedBeforeFail: the SCC's working value while the
// driver solves the SCC (Env.SharedBeforeFail), else its signature's.
func (c *checker) calleeShared(item types.ItemID) []uint32 {
	if item == types.NoItem {
		return nil
	}
	if c.env.SharedBeforeFail != nil {
		return c.env.SharedBeforeFail(item)
	}
	if c.env.Callee != nil {
		if s := c.env.Callee(item); s != nil {
			return s.SharedBeforeFail
		}
	}
	return nil
}

// instanceCells judges the instance fn names, at a direct call or as a fn
// value. For each type parameter k of the callee's SharedBeforeFail, the
// argument for k (the parameter itself when fn passes no arguments, as a
// literal shares its owner's) is E0411 here when it holds a cell of a value
// that is not plain: the instance may change, through a shared borrow, bytes
// its caller still owns after it fails. An argument that holds a type
// parameter of this body that may stand for such a cell puts that parameter
// in this body's own SharedBeforeFail. Only the report pass judges.
func (c *checker) instanceCells(ctx *stmtCtx, fn mir.FnRef) {
	if !c.report {
		return
	}
	ks := c.calleeShared(fn.Item)
	if len(ks) == 0 {
		return
	}
	args := c.body.GenericArgs[fn.Args.Start:fn.Args.End()]
	var sig *types.Signature
	if c.env.Callee != nil {
		sig = c.env.Callee(fn.Item)
	}
	for _, k := range ks {
		a := types.NoType
		switch {
		case len(args) == 0:
			a = c.tab.Param(k)
		case int(k) < len(args) && !args[k].IsConst:
			a = args[k].Type
		}
		if a == types.NoType {
			continue
		}
		if c.w.holdsMutexNonPlain(a) {
			name, param := c.fnName(fn.Item), "a type parameter"
			if sig != nil && int(k) < len(sig.Generics) {
				param = c.symbol(sig.Generics[k].Name)
			}
			c.errAt(diag.E0411, ctx.span, "%s is used with %s = %s, which holds a cell of a value that is not plain, and the instance may change that cell through a shared borrow before an error edge returns the value", name, param, c.tab.TypeString(a, c.sigGenerics())).
				Text("callee", name).Text("type", c.tab.TypeString(a, c.sigGenerics())).
				Alt("pass the value by reference, or keep the cell's value plain (a Box of it, or an index)")
			continue
		}
		c.shared = unionU32(c.shared, c.w.openCells(a))
	}
}

// ifaceCells is a fallible interface call that takes back, on its error
// edge, a by-value argument of type t: the impl it reaches is chosen per
// instance and may be one whose SharedBeforeFail holds the type, so every
// type parameter of this body that t holds inline and that may stand for a
// cell joins this body's SharedBeforeFail. Only the report pass judges.
func (c *checker) ifaceCells(t types.TypeID) {
	if c.report {
		c.shared = unionU32(c.shared, c.w.openCells(t))
	}
}

// fnName is a function's name as its source writes it: Run, or Hold.Run
// for a method of a named owner (an impl method has none, so Go).
func (c *checker) fnName(id types.ItemID) string {
	items := c.tab.Items()
	it := items.Get(id)
	name := c.symbol(it.Name)
	if it.Owner != types.NoItem {
		if o := items.Get(it.Owner); o.Name != source.NoSymbol {
			return c.symbol(o.Name) + "." + name
		}
	}
	return name
}

// sigGenerics is the body's generics, for naming its type parameters.
func (c *checker) sigGenerics() []types.GenericParam {
	if c.env.Sig == nil {
		return nil
	}
	return c.env.Sig.Generics
}

// unionU32 is the sorted union of two sorted, duplicate-free lists; it
// returns a when b adds nothing, so a shared list is never written.
func unionU32(a, b []uint32) []uint32 {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]uint32, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case j == len(b) || i < len(a) && a[i] < b[j]:
			out = append(out, a[i])
			i++
		case i == len(a) || b[j] < a[i]:
			out = append(out, b[j])
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	if len(out) == len(a) {
		return a
	}
	return out
}
