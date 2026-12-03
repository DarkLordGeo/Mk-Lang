// Why: a generic body cannot see the selected impl's Signature.SharedBeforeFail
// through a bound, so mono must judge closed instances whenever they are
// reached—at direct calls, fn values, const relocations, value roots, and
// compile-time evaluation.
//
// What: SharedBeforeFailMiss, SharedBeforeFailProvider, CheckSharedBeforeFail,
// recordInlineCellReads, and collector's rejectSharedBeforeFail helpers.
//
// How: CheckSharedBeforeFail inspects every type parameter in the callee's
// SharedBeforeFail against the caller's cell predicate, recording layout,
// inline field and shape reads on both accept and reject so cached callers
// invalidate when a cell type changes. collector formats E0411 with the call,
// fn-value, const-read or value-root site and caller note.

package mono

import (
	"fmt"

	"mk/internal/diag"
	"mk/internal/mir"
	"mk/internal/source"
	"mk/internal/types"
)

// SharedBeforeFailMiss describes a closed instance refused because an argument
// for a type parameter in the callee's Signature.SharedBeforeFail holds an
// inline cell of a value that is not plain.
type SharedBeforeFailMiss struct {
	Instance string
	Callee   string
	Param    string
	Arg      string
}

// SharedBeforeFailProvider is optionally implemented by Env to give mono
// borrow's cell predicate for closed SharedBeforeFail judgements.
type SharedBeforeFailProvider interface {
	SharedBeforeFailCellPredicate() func(types.TypeID) bool
}

// CheckSharedBeforeFail judges whether item at args (whose first generics
// entries are its generic arguments) gives any type parameter in item's
// Signature.SharedBeforeFail a type that holds a cell of a non-plain value.
// When env implements LayoutReader, FieldsReader or ShapeReader, it records
// those reads for every judged argument on both accept and reject.
func CheckSharedBeforeFail(env Env, pred func(types.TypeID) bool, item types.ItemID, args []types.GenericArg, generics int) *SharedBeforeFailMiss {
	if pred == nil || generics == 0 {
		return nil
	}
	it := env.Items().Get(item)
	fd, ok := it.Decl.(*types.FuncDecl)
	if !ok || len(fd.Sig.SharedBeforeFail) == 0 {
		return nil
	}
	sig := &fd.Sig
	lr, _ := env.(LayoutReader)
	fr, _ := env.(FieldsReader)
	sr, _ := env.(ShapeReader)
	var miss *SharedBeforeFailMiss
	for _, k := range sig.SharedBeforeFail {
		if int(k) >= generics || int(k) >= len(args) || args[k].IsConst {
			continue
		}
		t := args[k].Type
		if lr != nil {
			lr.ReadLayout(t)
		}
		if fr != nil || sr != nil {
			recordInlineCellReads(env.Items(), env.Table(), t, fr, sr)
		}
		if miss == nil && pred(t) {
			miss = sharedBeforeFailMiss(env, it, sig, args[:generics], k, t)
		}
	}
	return miss
}

// maxInlineCellRecur bounds how deep one constructor may nest inside itself
// on a single walk path; maxInlineCellInstances caps how many nested instances
// of one constructor recordInlineCellReads enters across the whole walk.
const (
	maxInlineCellRecur     = 64
	maxInlineCellInstances = 4096
)

// recordInlineCellReads walks the types held inline inside t and reports every
// struct, enum or error declaration it reaches to fr and sr.
func recordInlineCellReads(items *types.Items, tab *types.Table, t types.TypeID, fr FieldsReader, sr ShapeReader) {
	seen := map[types.TypeID]bool{}
	seenItem := map[types.ItemID]bool{}
	seenErr := map[types.ItemID]bool{}
	onPath := map[types.ItemID]int{}
	met := map[types.ItemID]int{}
	var walk func(types.TypeID)
	walk = func(cur types.TypeID) {
		if cur == types.NoType || seen[cur] {
			return
		}
		seen[cur] = true
		ty := tab.Get(cur)
		switch ty.Kind {
		case types.KArray, types.KOptional:
			walk(ty.Elem)
		case types.KErrorUnion, types.KErrorSet:
			walk(ty.Elem)
			for _, m := range tab.Members(ty.Errors) {
				if m.IsParam || m.Item == types.NoItem || seenErr[m.Item] {
					continue
				}
				seenErr[m.Item] = true
				if d, ok := items.Get(m.Item).Decl.(*types.ErrorDecl); ok {
					if fr != nil {
						fr.ReadFields(m.Item)
					}
					for _, f := range d.Fields {
						walk(f.Type)
					}
				}
			}
		case types.KRecord:
			for _, f := range ty.Fields {
				walk(f.Type)
			}
		case types.KNamed:
			it := items.Get(ty.Item)
			sd, isStruct := it.Decl.(*types.StructDecl)
			ed, isEnum := it.Decl.(*types.EnumDecl)
			if !isStruct && !isEnum {
				return
			}
			if !seenItem[ty.Item] {
				seenItem[ty.Item] = true
				if fr != nil {
					fr.ReadFields(ty.Item)
				}
				if sr != nil {
					sr.ReadShape(ty.Item)
				}
			}
			if onPath[ty.Item] > 0 {
				met[ty.Item]++
				if onPath[ty.Item] >= maxInlineCellRecur || met[ty.Item] > maxInlineCellInstances {
					return
				}
			}
			onPath[ty.Item]++
			if isStruct {
				for _, f := range sd.Fields {
					walk(Subst(tab, f.Type, ty.Args))
				}
			} else {
				for _, v := range ed.Variants {
					for _, f := range v.Fields {
						walk(Subst(tab, f.Type, ty.Args))
					}
				}
			}
			onPath[ty.Item]--
		}
	}
	walk(t)
}

func sharedBeforeFailMiss(env Env, it *types.Item, sig *types.Signature, gargs []types.GenericArg, k uint32, arg types.TypeID) *SharedBeforeFailMiss {
	tab := env.Table()
	callee := tab.Interner().Str(it.Name)
	if it.Owner != types.NoItem {
		if owner := env.Items().Get(it.Owner); owner.Name != source.NoSymbol {
			callee = tab.Interner().Str(owner.Name) + "." + callee
		}
	}
	if callee == "" {
		callee = "fn"
	}
	param := "a type parameter"
	if int(k) < len(sig.Generics) {
		param = tab.Interner().Str(sig.Generics[k].Name)
	}
	return &SharedBeforeFailMiss{
		Instance: nameOf(env, it.ID, gargs),
		Callee:   callee,
		Param:    param,
		Arg:      tab.TypeString(arg, nil),
	}
}

// rejectSharedBeforeFail judges a closed call, fn value or const relocation
// inside body b, including an impl that was not known to borrow when it checked
// the caller's generic body.
func (c *collector) rejectSharedBeforeFail(b *mir.Body, r request) bool {
	caller := &c.nodes[c.cur].inst
	callerKey := c.env.Items().Get(caller.Item).Key.String()
	inst := "in " + callerKey
	if len(caller.Args) > 0 {
		inst = "in the instance " + caller.Name + " of " + callerKey
	}
	return c.rejectSharedBeforeFailAt(b.Span(r.span), inst, r)
}

// rejectSharedBeforeFailAt judges r at span at with the caller/root note inst.
func (c *collector) rejectSharedBeforeFailAt(at source.Span, inst string, r request) bool {
	m := CheckSharedBeforeFail(c.env, c.sharedCell, r.item, r.args, r.generics)
	if m == nil {
		return false
	}
	d := diag.New(diag.E0411, at, fmt.Sprintf(
		"%s is used with %s = %s, which holds a cell of a value that is not plain, and the instance may change that cell through a shared borrow before an error edge returns the value",
		m.Callee, m.Param, m.Arg)).
		Text("callee", m.Callee).Text("type", m.Arg)
	if inst != "" {
		d.Text("instance", inst)
	}
	d.Alt("pass the value by reference, or keep the cell's value plain (a Box of it, or an index)")
	c.diags = append(c.diags, d)
	return true
}
