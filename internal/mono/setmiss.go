// Why: a type parameter that a generic's body writes as an error
// (`if E is E | A`, `y: ?(E!int)`) is an error set in every instance, but
// no caller's check reads that body; an instance that gives it a type that
// is no set has no body, and the build must say so at the call, not stop
// with an internal error.
//
// What: setMiss (the substitution of an error-set parameter by a type that
// is no set, raised by the substituter), SetMiss (the same for
// InstantiateChecked's caller), namedArgs and setFields (the same for an
// argument of a struct or enum whose fields name the parameter in a set:
// `W[T]` in a body, T given int) and the collector's setProblem, the E0701
// that reports it.
//
// How: the substituter panics with a *setMiss; instantiate recovers only
// that value and returns it, so Collect reports E0701 at the outermost
// concrete call of the instance's chain, as an E0708 is anchored, and
// builds nothing more under it. InstantiateChecked returns it as a SetMiss
// to the evaluator's Program, and the evaluation that needed the instance
// reports E0701 at its site. Every other caller of the substituter lets
// the panic through, where source.Guard reports it as the internal error
// it is there: a checked caller never gives such an argument. Each struct
// or enum whose fields setFields reads is told to an Env that is a
// FieldsReader, refused or not, so the evaluator's cached result is
// redone when one of those fields changes.

package mono

import (
	"fmt"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/types"
)

// setMiss is an error-set parameter given arg, a type that is no set.
type setMiss struct {
	param uint32
	arg   types.TypeID
	kind  types.TypeKind
}

func (e *setMiss) Error() string {
	return fmt.Sprintf("internal compiler error: mono: Subst: error-set parameter %d given a %v", e.param, e.kind)
}

// SetMiss is an instance InstantiateChecked refuses: its generic's body
// writes a type parameter as an error, and the instance gives it Arg, a
// type that is no set. Instance is the instance's name, as setProblem's
// E0701 spells it.
type SetMiss struct {
	Instance string
	Arg      types.TypeID
}

// namedArgs panics with a setMiss when substitution turned argument k of
// struct or enum item from old into one that is no set while item's fields
// name its parameter k in an error set: the type has no fields to lay out.
// An argument substitution left as it was was judged where it was written.
func (s *substituter) namedArgs(item types.ItemID, old, args []types.GenericArg) {
	for k, a := range args {
		if a.IsConst || a.Type == old[k].Type {
			continue
		}
		switch kind := s.tab.Kind(a.Type); kind {
		case types.KErrorSet, types.KParam, types.KPoison, types.KInfer:
		default:
			w := setFields{items: s.items, tab: s.tab, rd: s.fields}
			if w.field(item, uint32(k)) {
				panic(&setMiss{param: uint32(k), arg: a.Type, kind: kind})
			}
		}
	}
}

// setFields is one query of whether a struct's or an enum's fields name a
// parameter in an error set; seen ends a recursive type. rd, when set, is
// told every struct or enum whose fields the query reads, whatever it
// answers.
type setFields struct {
	items *types.Items
	tab   *types.Table
	rd    FieldsReader
	seen  map[[2]uint32]bool
}

// field reports whether a field of struct or enum item names its parameter
// k in an error set, at any depth.
func (w *setFields) field(item types.ItemID, k uint32) bool {
	key := [2]uint32{uint32(item), k}
	if w.seen[key] {
		return false
	}
	if w.seen == nil {
		w.seen = map[[2]uint32]bool{}
	}
	w.seen[key] = true
	var fields []types.FieldDecl
	switch d := w.items.Get(item).Decl.(type) {
	case *types.StructDecl:
		fields = d.Fields
	case *types.EnumDecl:
		for _, v := range d.Variants {
			fields = append(fields, v.Fields...)
		}
	default:
		return false
	}
	if w.rd != nil {
		w.rd.ReadFields(item)
	}
	for _, f := range fields {
		if w.member(f.Type, k) {
			return true
		}
	}
	return false
}

// member reports whether t names type parameter k as a member of an error
// set, at any depth: an argument of a struct or enum names it there when
// the parameter it fills is one in that type's fields.
func (w *setFields) member(t types.TypeID, k uint32) bool {
	inSet := func(es types.ErrorSetID) bool {
		for _, m := range w.tab.Members(es) {
			if m.IsParam && m.Param == k {
				return true
			}
		}
		return false
	}
	ty := w.tab.Get(t)
	switch ty.Kind {
	case types.KErrorSet:
		return inSet(ty.Errors)
	case types.KErrorUnion:
		return inSet(ty.Errors) || w.member(ty.Elem, k)
	case types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KOptional, types.KArray:
		return w.member(ty.Elem, k)
	case types.KRecord:
		for _, f := range ty.Fields {
			if w.member(f.Type, k) {
				return true
			}
		}
	case types.KNamed:
		for j, a := range ty.Args {
			if a.IsConst {
				continue
			}
			if w.member(a.Type, k) {
				return true
			}
			if at := w.tab.Get(a.Type); at.Kind == types.KParam && at.Index == k && w.field(ty.Item, uint32(j)) {
				return true
			}
		}
	case types.KFn:
		if inSet(ty.Fn.Errors) {
			return true
		}
		for _, p := range ty.Fn.Params {
			if w.member(p.Type, k) {
				return true
			}
		}
		return w.member(ty.Fn.Result, k)
	}
	return false
}

// setProblem reports E0701 for node i, whose instance gives a type
// parameter its generic body names in an error set a type that is no set:
// at the outermost concrete call of its chain (the call a non-generic
// function makes into it), with the chain from that function down to the
// instance refused.
func (c *collector) setProblem(i int, m *setMiss) {
	var path []int // i up to the first instance of depth 0, innermost first
	for j := i; j >= 0; j = c.nodes[j].parent {
		path = append(path, j)
		if c.nodes[j].inst.Depth == 0 {
			break
		}
	}
	var body *mir.Body
	var span mir.SpanID
	if len(path) > 1 {
		child := c.nodes[path[len(path)-2]]
		body, span = child.siteBody, child.siteSpan
	}
	chain := make([]string, 0, len(path))
	for j := len(path) - 1; j >= 0; j-- {
		chain = append(chain, c.nodes[path[j]].inst.Name)
	}
	in := &c.nodes[i].inst
	ts := c.env.Table().TypeString(m.arg, nil)
	msg := fmt.Sprintf("%s puts `%s` where its body has an error set", in.Name, ts)
	at := c.env.Items().Get(in.Item).Span
	if body != nil {
		at = body.Span(span)
	}
	d := diag.New(diag.E0701, at, msg).
		Text("type", ts).
		Text("instance", in.Name).
		Fact("chain", diag.TextList(chain...)).
		Alt("give the parameter an error set")
	c.diags = append(c.diags, d)
}
