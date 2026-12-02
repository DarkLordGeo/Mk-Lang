// Why: a call's pathed store (`x into h.xs`, `x into s.r`) is resolved
// against the roots the argument's loans reach, and a path's step indexes
// the type the argument points at, which is not always the type of the
// root a loan targets: the argument may borrow a field of a split local
// (`mut o.sub`), reach a parameter's node through a field path of its own,
// or be a field reference a call returned, which carries the loan of all of
// what it points into (`GetSub(mut o)`).
// What: splitStepField, the field of a split root a pathed write lands in and
// the type its step indexes; argSubPlace and argSubPlaceOf, the field path
// inside a referent that the argument borrows (`mut h.sub`); writePrefixes
// and abstractWritePrefix, the parameter-relative field path of the place a
// loan reaches in a parameter's node; paramStructStep, whether a step
// indexes the parameter's own struct (its isolated field nodes and
// allocator fields apply); derefInsideParam, whether a body's write through
// a loan of all of a parameter's struct lands inside it, at no known path;
// writeArgType and writeStepTypes, the type each step indexes;
// inlinePlaceOf, the one place of a type inside another.
// How: they read the loan's place (keyOf for a split local, fieldPathOfLoan
// for a parameter's node, the place of a borrow through a deref, which has
// no target root) instead of assuming the loan borrows its whole target, and
// check the type that place holds against the type the step indexes: when
// they differ, the write lands in the one place of that type inside it (in
// all of it when that place is not known), and in what the root's
// references reach, at no known path: such a loan may stand for a result
// reborrowed through one of them.

package borrow

import (
	"slices"

	"mk/internal/mir"
	"mk/internal/types"
)

// splitStepField is where a write at path step step through loan l lands in
// split root t: fld is t's field the write is in (-1: every field), and base
// is the type step indexes. want is that type when the call's argument says
// it (writeStepTypes), else types.NoType: then it is the type of what l
// borrows. A loan of the whole root (or of its payload) borrows t's own
// type, so the step names t's field; a loan of field f borrows t.f (or a
// path inside it), so the write lands in f whatever the step. When l borrows
// another type than want (a field reference a call returned carries the
// loan of all of t), the write lands in the one place of type want inside
// what l borrows (inlinePlaceOf), and in every field when there is not
// exactly one; exact is false then, since such a loan may also stand for
// memory behind t's references (a result reborrowed through t).
func (c *checker) splitStepField(l loanID, t rootID, step uint32, want types.TypeID) (fld int, base types.TypeID, exact bool) {
	ri := &c.roots[t]
	lo := &c.loans[l]
	fld, base = -1, ri.typ
	whole := true
	if lo.place != noPath {
		if pi := c.paths.get(lo.place); pi.root == t {
			base = pi.typ()
			switch k, f, _ := c.keyOf(pi); {
			case k == keyField && int(f) < ri.nfields:
				fld, whole = int(f), false
			case k == keyPayload || len(pi.steps) == 0:
			default:
				whole = false
			}
		}
	}
	if want == types.NoType || c.unwrapStepContainer(base) == want {
		if whole {
			fld = int(step)
		}
		return fld, base, true
	}
	if whole {
		if p, ok := c.inlinePlaceOf(base, want); ok && len(p) > 0 {
			fld = int(p[0])
		}
	}
	return fld, want, false
}

// writePrefixes holds, for the loans of one step of resolveWriteTargets, the
// parameter-relative field path of the place each loan reaches, when known:
// the argument's own loan of a parameter's struct reaches its root (the
// empty path), and a loan met by following step s from a place with path P
// reaches P.s. Two ways to one loan keep their common prefix, a write into
// more of the parameter.
type writePrefixes map[uint32][]uint32

func (w writePrefixes) add(l uint32, p []uint32) {
	if old, ok := w[l]; ok {
		w[l] = commonPathPrefix(old, p)
		if w[l] == nil {
			w[l] = []uint32{}
		}
		return
	}
	w[l] = p
}

// argSubPlace is what an argument's loans say about the place it points at
// when that place lies inside a referent (`mut h.sub` for h: mut Holder): a
// borrow through a deref has no target root, so the argument's other loans
// (h's own) name the referent, and the borrow's place the field path inside
// it. has is false when no such borrow is among the loans; known is false
// when the path is not a plain field path, or two borrows disagree.
type argSubPlace struct {
	has, known bool
	steps      []uint32
}

// argSubPlaceOf reads argSubPlace from base, the argument's loans.
func (c *checker) argSubPlaceOf(base setID) argSubPlace {
	var a argSubPlace
	for _, l := range c.sets.get(base) {
		lo := &c.loans[l]
		if lo.target != noRoot || lo.place == noPath {
			continue
		}
		steps := c.paths.get(lo.place).steps
		last := -1
		for i, s := range steps {
			if s.kind == stDeref {
				last = i
			}
		}
		if last < 0 || last == len(steps)-1 {
			continue
		}
		var fs []uint32
		ok := true
		for _, s := range steps[last+1:] {
			if s.kind != stField || s.any {
				ok = false
				break
			}
			fs = append(fs, s.a)
		}
		switch {
		case !a.has:
			a = argSubPlace{has: true, known: ok, steps: fs}
		case !ok || !slices.Equal(a.steps, fs):
			a.known = false
		}
	}
	return a
}

// abstractWritePrefix is the parameter-relative field path of the place
// loan l reaches in t, a node of a parameter, at step si of a pathed write:
// the loan's own path (a tag, an isolated field node), followed at step 0 by
// the path of the field the argument borrows inside it (sub), or the path
// followed to the loan (pre). When the place there is not of want, the type
// step si indexes (types.NoType: not known), the argument points inside it:
// the path goes on to the one place of type want there (fitWritePrefix). ok
// is false when it is not known; exact is false when the place is not of
// want (fitWritePrefix).
func (c *checker) abstractWritePrefix(l loanID, t rootID, si int, pre writePrefixes, sub argSubPlace, want types.TypeID) (out []uint32, ok, exact bool) {
	lp := c.fieldPathOfLoan(l, t)
	switch {
	case si == 0 && sub.has:
		switch {
		case !sub.known:
			return nil, false, true
		case len(lp) > 0:
			out = concatPaths(append([]uint32(nil), lp...), sub.steps)
		case c.paramStructLoan(l, t, si):
			out = append([]uint32(nil), sub.steps...)
		default:
			return nil, false, true
		}
	case len(lp) > 0:
		out = lp
	case c.paramStructLoan(l, t, si):
		out = []uint32{}
	default:
		if out, ok = pre[uint32(l)]; !ok {
			return nil, false, true
		}
	}
	return c.fitWritePrefix(t, out, want)
}

// fitWritePrefix checks prefix, a parameter-relative path in t's parameter,
// against want, the type the write's next step indexes: the place of that
// type is the prefix itself (exact), or else the one place of type want
// inside it. ok is false when neither is known. When the place is not of
// want (exact false), the loan may also stand for memory behind the
// parameter's references (a result reborrowed through it), which the
// caller then writes at no known path.
func (c *checker) fitWritePrefix(t rootID, prefix []uint32, want types.TypeID) (out []uint32, ok, exact bool) {
	if want == types.NoType {
		return prefix, true, true
	}
	b, ok := c.paramPathType(t, prefix)
	if !ok {
		return nil, false, false
	}
	if b == want {
		return prefix, true, true
	}
	p, ok := c.inlinePlaceOf(b, want)
	if !ok {
		return nil, false, false
	}
	return concatPaths(append([]uint32(nil), prefix...), p), true, false
}

// paramPathType is the type at field path p of what t's parameter points
// at, through references (a path's steps cross them).
func (c *checker) paramPathType(t rootID, p []uint32) (types.TypeID, bool) {
	ri := &c.roots[t]
	if ri.param == types.NoParam || int(ri.param) >= len(c.roots) {
		return types.NoType, false
	}
	cur := c.roots[ri.param].typ
	for _, s := range p {
		ft, ok := c.fieldTypeAt(cur, s)
		if !ok {
			return types.NoType, false
		}
		cur = ft
	}
	cur = c.unwrapStepContainer(cur)
	return cur, cur != types.NoType
}

// paramStructStep reports whether step si of a pathed write, met on loan l
// into t, indexes the struct parameter t stands for: l borrows all of it
// (paramStructLoan), the argument points at no field inside it (sub), and
// the step indexes the parameter's own type (want, when known: a field
// reference a call returned carries the loan of all of the parameter).
// Only then do the parameter's isolated field nodes (n2F) and allocator
// fields belong to the step.
func (c *checker) paramStructStep(l loanID, t rootID, si int, sub argSubPlace, want types.TypeID) bool {
	if sub.has || !c.paramStructLoan(l, t, si) {
		return false
	}
	if want == types.NoType {
		return true
	}
	b, ok := c.paramPathType(t, nil)
	return ok && b == want
}

// paramStructLoan reports whether l, met at step si on t, is a loan of the
// argument itself that borrows all of the struct t's parameter points at:
// t is the parameter's first node and l carries no field path.
func (c *checker) paramStructLoan(l loanID, t rootID, si int) bool {
	ri := &c.roots[t]
	if si != 0 || ri.kind != rkAbstract || ri.param == types.NoParam || int(ri.param) >= len(c.params) {
		return false
	}
	if c.params[ri.param].n1 != t {
		return false
	}
	lo := &c.loans[l]
	if len(lo.tag) > 0 {
		return false
	}
	if lo.place == noPath {
		return true
	}
	steps := c.paths.get(lo.place).steps
	return len(steps) > 0 && steps[len(steps)-1].kind == stDeref
}

// derefInsideParam reports whether a deref through loan l, a loan of all of
// the struct t's parameter points at (paramStructLoan), lands on a value of
// another type than that struct, ref (the type after the deref): the
// reference points inside the struct, at a place the loan does not name
// (`ri := mut q.inner`, a result of InnerOf(q), `mut self.inner`), so a
// write through it lands at no known path in the parameter.
func (c *checker) derefInsideParam(l loanID, t rootID, ref types.TypeID) bool {
	if !c.paramStructLoan(l, t, 0) {
		return false
	}
	b, ok := c.paramPathType(t, nil)
	return !ok || b != c.unwrapStepContainer(ref)
}

// writeArgType is the type of argument p of the call whose steps 3 and 4 run
// (flowCall), types.NoType when there is none or it is no place.
func (c *checker) writeArgType(p int) types.TypeID {
	if c.flowCall == 0 || int(c.flowCall-1) >= len(c.body.Blocks) {
		return types.NoType
	}
	t := &c.body.Blocks[c.flowCall-1].Term
	args := c.body.Args[t.Args.Start:t.Args.End()]
	if p < 0 || p >= len(args) {
		return types.NoType
	}
	switch op := args[p].Operand; op.Kind {
	case mir.OpCopy, mir.OpMove:
		return c.body.PlaceType(op.Place)
	}
	return types.NoType
}

// writeStepTypes is, for each step of a pathed write through an argument of
// type argTy, the type that step indexes: what the argument points at, then
// what each step's field holds (or points at), through ?T, E!T and
// references. An entry is types.NoType once a step names no field.
func (c *checker) writeStepTypes(argTy types.TypeID, path []uint32) []types.TypeID {
	out := make([]types.TypeID, len(path))
	cur := types.NoType
	if argTy != types.NoType {
		cur = c.unwrapStepContainer(argTy)
	}
	for i, s := range path {
		out[i] = cur
		if cur == types.NoType {
			continue
		}
		ft, ok := c.fieldTypeAt(cur, s)
		if !ok {
			cur = types.NoType
			continue
		}
		cur = c.unwrapStepContainer(ft)
	}
	return out
}

// inlinePlaceMaxDepth bounds the field paths inlinePlaceOf searches.
const inlinePlaceMaxDepth = 8

// inlinePlaceOf is the field path of the one place of type want held inline
// in a value of type b (through ?T and E!T, never through a reference:
// what a reference points at is another node's memory). ok is false when
// there is no such place, more than one, or b holds a value whose inline
// places are not field paths (an array, an enum, a view's rest, a type
// parameter), where one might be.
func (c *checker) inlinePlaceOf(b, want types.TypeID) (p []uint32, ok bool) {
	var found [][]uint32
	var walk func(t types.TypeID, at []uint32, depth int) bool
	walk = func(t types.TypeID, at []uint32, depth int) bool {
		for {
			k := c.tab.Kind(t)
			if k != types.KOptional && k != types.KErrorUnion {
				break
			}
			t = c.tab.Get(t).Elem
		}
		if t == want {
			found = append(found, slices.Clone(at))
			return len(found) == 1
		}
		switch c.tab.Kind(t) {
		case types.KInt, types.KIntPtr, types.KFloat, types.KBool, types.KChar, types.KVoid, types.KNever, types.KStr,
			types.KRef, types.KMut, types.KSlice, types.KMutSlice, types.KRawPtr, types.KFn, types.KErrorSet:
			return true
		case types.KNamed, types.KRecord:
		default:
			return false
		}
		if ty := c.tab.Get(t); ty.Kind == types.KNamed {
			d, isStruct := c.tab.Items().Get(ty.Item).Decl.(*types.StructDecl)
			if !isStruct || d.View {
				return false
			}
			if len(d.Fields) == 0 {
				return true
			}
		} else if len(ty.Fields) == 0 {
			return true
		}
		if depth >= inlinePlaceMaxDepth {
			return false
		}
		fs, _, isShape := c.shapeOf(t)
		if !isShape {
			return false
		}
		for i, ft := range fs {
			if !walk(ft, append(at, uint32(i)), depth+1) {
				return false
			}
		}
		return true
	}
	if c.unwrapStepContainer(b) == want {
		return nil, false
	}
	if !walk(c.unwrapStepContainer(b), nil, 0) || len(found) != 1 {
		return nil, false
	}
	return found[0], true
}
