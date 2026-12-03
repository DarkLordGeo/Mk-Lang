// Why: an aligned attribute on a typedef gives every object of the typedef
// an alignment its type does not have: `typedef struct S4 V4T
// __attribute__((aligned(16)))` is 16-aligned while struct S4 is 4-aligned,
// and C code copies a V4T with instructions that fault on less. The
// attribute also lowers it (`typedef int UI __attribute__((aligned(1)))`
// is 1-aligned, so C reads a UI through a pointer of any alignment), on
// every target; only a record's member on the MSVC target keeps its type's
// alignment, which the record's own layout says. A Mk alias has its
// type's alignment, so such a typedef cannot be one.
// What: the layout trailer's typedef probes (typedefProbeNames,
// trailer.typedefs, typedefLayouts), filed as "typedef <name>"; the
// emitter's view of them: chainLayout, typedefShape, movedTypedef,
// alignedChain, stripAligned, typedefByValue, and alignedTypedef, which
// writes such a typedef as an `align(n) struct` (raised) or a
// `packed(n) struct` (lowered) holding its type as `value`.
// How: Clang gives a typedef's _Alignof and sizeof through a record
// `struct { char a[_Alignof(T)]; char s[sizeof(T)]; }`: s's offset is the
// alignment and the record's size less it the size. A typedef with no
// attribute of its own has its type's alignment, so the first attributed
// typedef down a chain gives it. A typedef whose alignment Mk cannot state
// (raised over 65,536, or over its size, as `typedef int I16
// __attribute__((aligned(16)))` is) is skipped, and a member of a record
// declared with it is read and written as the type below it; the record's
// layout is Clang's either way.

package cimport

import (
	"fmt"
	"strconv"
)

// typedefProbeNames are the names of the typedefs of u that an aligned
// attribute is written on, each once, in order: the trailer's probe i is
// the i-th.
func typedefProbeNames(u *unit) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range u.decls {
		if d.kind == dTypedef && d.aligned && !seen[d.name] {
			seen[d.name] = true
			out = append(out, d.name)
		}
	}
	return out
}

// typedefs adds a probe record per attributed typedef of u, each on one
// line with the sizeof that makes Clang lay it out. Its members are char
// arrays, so no #pragma pack in force moves them.
func (lt *trailer) typedefs(u *unit) {
	for i, n := range typedefProbeNames(u) {
		if !lt.undef[n] {
			lt.undef[n] = true
			lt.b.WriteString("#undef " + n + "\n")
		}
		k := strconv.Itoa(i)
		p := layoutPrefix
		fmt.Fprintf(&lt.b, "struct %st%s { char %sa[_Alignof(%s)]; char %ss[sizeof(%s)]; }; typedef char %sz%s[sizeof(struct %st%s) + 1];\n",
			p, k, p, n, p, n, p, k, p, k)
	}
}

// typedefLayouts files each probe's result in lay as "typedef <name>": the
// typedef's size and alignment, with no fields. A probe Clang rejected (an
// incomplete type) files nothing.
func typedefLayouts(u *unit, lay map[string]*recLayout) {
	for i, n := range typedefProbeNames(u) {
		k := "struct " + layoutPrefix + "t" + strconv.Itoa(i)
		l := lay[k]
		delete(lay, k)
		if l == nil || len(l.fields) != 2 {
			continue
		}
		a := l.fields[1].bit / 8
		if a <= 0 || l.size <= a {
			continue
		}
		lay["typedef "+n] = &recLayout{size: l.size - a, align: a}
	}
}

// chainLayout is the layout of typedef t from the first typedef down its
// chain that an aligned attribute is written on, and whether one is; the
// layout is nil when Clang gave that typedef none.
func (e *emitter) chainLayout(t *ctype) (*recLayout, bool) {
	for i := 0; t != nil && t.kind == tTypedef && i < 64; i++ {
		d := e.u.typedefs[t.name]
		if d == nil {
			return nil, false
		}
		if l := e.lay["typedef "+d.name]; l != nil {
			return l, true
		}
		if d.aligned {
			return nil, true
		}
		t = d.under
	}
	return nil, false
}

// tdShape is how a typedef binds: a struct packed to pack or aligned to
// raise holding its type, the reason it does not bind, or, all zero, an
// alias.
type tdShape struct {
	pack, raise int64
	why         string
}

// moved reports a typedef whose alignment is not its type's.
func (s tdShape) moved() bool { return s.pack != 0 || s.raise != 0 || s.why != "" }

// overAlignedTypedef and underAlignedTypedef are why a typedef whose
// alignment no Mk type has is skipped.
const (
	overAlignedTypedef  = "over-aligned typedef"
	underAlignedTypedef = "under-aligned typedef"
)

// typedefShape is how d binds, from its attribute's layout against its
// type's: equal, an alias; raised, an `align(n) struct` when n is in
// range and divides the size; lowered, a `packed(n) struct`.
func (e *emitter) typedefShape(d *decl) tdShape {
	if s, ok := e.tdShapes[d]; ok {
		return s
	}
	var s tdShape
	if d.aligned {
		l := e.lay["typedef "+d.name]
		ns, na, ok := e.sizeAlign(d.under)
		switch {
		case l == nil:
			if ok {
				s.why = overAlignedTypedef
			}
		case !ok || l.size != ns:
			s.why = overAlignedTypedef
		case l.align > na:
			if alignable(l) {
				s.raise = l.align
			} else {
				s.why = overAlignedTypedef
			}
		case l.align < na:
			if l.align&(l.align-1) == 0 && l.size%l.align == 0 {
				s.pack = l.align
			} else {
				s.why = underAlignedTypedef
			}
		}
	}
	if e.tdShapes == nil {
		e.tdShapes = map[*decl]tdShape{}
	}
	e.tdShapes[d] = s
	return s
}

// movedTypedef is the shape of the first typedef down t's chain whose
// alignment is not its type's, and whether there is one.
func (e *emitter) movedTypedef(t *ctype) (tdShape, bool) {
	for i := 0; t != nil && t.kind == tTypedef && i < 64; i++ {
		d := e.u.typedefs[t.name]
		if d == nil {
			break
		}
		if s := e.typedefShape(d); s.moved() {
			return s, true
		}
		t = d.under
	}
	return tdShape{}, false
}

// alignedChain reports whether t, through typedefs and arrays, names a
// typedef whose alignment is not its type's.
func (e *emitter) alignedChain(t *ctype) bool {
	for i := 0; t != nil && i < 64; i++ {
		switch t.kind {
		case tTypedef:
			if _, ok := e.movedTypedef(t); ok {
				return true
			}
			d := e.u.typedefs[t.name]
			if d == nil {
				return false
			}
			t = d.under
		case tArray:
			t = t.elem
		default:
			return false
		}
	}
	return false
}

// stripAligned is t below the last typedef of its chain that is skipped
// for its alignment or lowered, the type a member of that typedef is read
// as; t itself when there is none.
func (e *emitter) stripAligned(t *ctype) *ctype {
	out := t
	for i := 0; t != nil && t.kind == tTypedef && i < 64; i++ {
		d := e.u.typedefs[t.name]
		if d == nil {
			break
		}
		if s := e.typedefShape(d); s.why != "" || s.pack != 0 {
			out = d.under
		}
		t = d.under
	}
	return out
}

// typedefByValue is why a parameter or result of type t does not cross a
// call by value for its typedef's alignment, "" when that is not why: where
// each target's C convention places a value whose alignment its type does
// not have is not one Mk's by-value passing is known to match.
func (e *emitter) typedefByValue(t *ctype) string {
	s, ok := e.movedTypedef(t)
	switch {
	case !ok || s.why != "":
		return ""
	case s.pack != 0:
		return underAlignedTypedef + ", by value"
	}
	return overAlignedTypedef + ", by value"
}

// alignedTypedef writes d, a typedef whose alignment is not its type's, as
// a struct of that alignment holding its type, or skips it with its reason.
// It reports whether d was such a typedef.
func (e *emitter) alignedTypedef(d *decl, name string) bool {
	s := e.typedefShape(d)
	if !s.moved() {
		return false
	}
	st := &e.stats[d.imp]
	why := s.why
	var t string
	if why == "" {
		t, why = e.mkType(d.under, d.imp)
		if why == "" && t == "void" {
			why = "void typedef"
		}
	}
	if why != "" {
		delete(e.mkName, d)
		e.skip[d] = why
		e.skippedDecl(d.imp, "typedef", d.name, why)
		return true
	}
	l := e.lay["typedef "+d.name]
	_, na, _ := e.sizeAlign(d.under)
	how := "over"
	if s.pack != 0 {
		how = "under"
	}
	w := &e.mods[d.imp].items
	fmt.Fprintf(w, "\n// C: typedef %s %s\n// %d bytes, align %d, %s its type's %d: a struct holding the type\n", d.under, d.name, l.size, l.align, how, na)
	w.WriteString(structHead(s.pack, s.raise, name))
	fmt.Fprintf(w, "    export value: %s\n}\n", t)
	st.Direct++
	return true
}

// loweredIn reports whether t, through typedefs and arrays, names a typedef
// lowered below its type's alignment.
func (e *emitter) loweredIn(t *ctype) bool {
	for i := 0; t != nil && i < 64; i++ {
		switch t.kind {
		case tTypedef:
			if s, ok := e.movedTypedef(t); ok && s.pack != 0 {
				return true
			}
			d := e.u.typedefs[t.name]
			if d == nil {
				return false
			}
			t = d.under
		case tArray:
			t = t.elem
		default:
			return false
		}
	}
	return false
}
