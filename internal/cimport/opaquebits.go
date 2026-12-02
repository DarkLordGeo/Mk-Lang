// Why: an opaque record's bytes are a field safe code writes, and a union's
// getters all read the same bytes, so a getter that returned a C function
// pointer as a fn would hand safe code a callable value it forged, and one
// that returned a _Bool read raw would make a bool other than 0 or 1, which
// a bool load assumes never happens.
//
// What: getterKind, getterOf (the getter's type for a member), bitsSpelling,
// recordHoldsBool and isCBool.
//
// How: decided from the member's C type. A function pointer reads as its
// address, a uint (raw.FnFromAddr, which needs unsafe, makes it a fn again),
// also inside arrays; a _Bool, or an enum whose fixed type is _Bool, reads
// its byte compared with 0; one in an array reads as a u8; a struct that
// holds one, or an array of them, gets no getter (its setter stays). A
// struct holding a function pointer is returned whole: reading that field
// is E1101 in the checker. A union is opaque, so it holds no bool; a struct
// is assumed to have its fields, the safe side when it too was emitted
// opaque.

package cimport

import "strconv"

// getterKind is how an opaque record's getter reads a member.
type getterKind uint8

const (
	// getPlain: the getter returns its type, read as the member's bytes.
	getPlain getterKind = iota
	// getBool: the getter reads the member's byte and compares it with 0.
	getBool
	// getNone: no getter, only the setter.
	getNone
)

// getterOf is the getter's type and kind for member f of Mk type typ in
// import imp.
func (e *emitter) getterOf(f *field, typ string, imp int) (string, getterKind) {
	if f.anon != nil && (f.t == nil || f.t.kind != tArray && f.t.kind != tPointer) {
		if e.recordHoldsBool(f.anon, 0) {
			return "", getNone
		}
		return typ, getPlain
	}
	if e.isCBool(f.t, 0) {
		return "bool", getBool
	}
	s, changed, boolRecord := e.bitsSpelling(f.t, imp, 0)
	switch {
	case boolRecord:
		return "", getNone
	case changed:
		return s, getPlain
	}
	return typ, getPlain
}

// bitsSpelling spells C type t for a getter: a function pointer Mk spells
// as a fn is uint, a _Bool is u8, arrays of them likewise; changed reports
// a respelling, and boolRecord a struct holding a _Bool somewhere in t.
func (e *emitter) bitsSpelling(t *ctype, imp, depth int) (s string, changed, boolRecord bool) {
	mk := func() string {
		s, _ := e.mkType(t, imp)
		return s
	}
	r := e.resolve(t)
	if r == nil || depth > 64 {
		return mk(), false, false
	}
	if e.isCBool(r, depth) {
		return "u8", true, false
	}
	switch r.kind {
	case tPointer:
		if el := e.resolve(r.elem); el != nil && el.kind == tFunc {
			if _, why := e.fnType(el, imp); why == "" {
				return "uint", true, false
			}
		}
	case tArray:
		if r.n >= 0 {
			es, ch, br := e.bitsSpelling(r.elem, imp, depth+1)
			if ch || br {
				return "[" + strconv.FormatInt(r.n, 10) + "]" + es, ch, br
			}
		}
	case tRecord:
		if d := e.tagDecl(r); d != nil && e.recordHoldsBool(d, depth+1) {
			return mk(), false, true
		}
	}
	return mk(), false, false
}

// recordHoldsBool reports whether the struct d has a _Bool member, directly,
// in an array or in a nested struct. A union is opaque bytes; a bitfield is
// read as an integer.
func (e *emitter) recordHoldsBool(d *decl, depth int) bool {
	if d == nil || d.union || depth > 64 {
		return false
	}
	for i := range d.fields {
		f := &d.fields[i]
		if f.bits >= 0 {
			continue
		}
		if f.anon != nil && (f.t == nil || f.t.kind != tArray && f.t.kind != tPointer) {
			if e.recordHoldsBool(f.anon, depth+1) {
				return true
			}
			continue
		}
		if e.typeHoldsBool(f.t, depth+1) {
			return true
		}
	}
	return false
}

// typeHoldsBool reports whether a value of C type t holds a _Bool: it is
// one, an array of one, or a struct holding one.
func (e *emitter) typeHoldsBool(t *ctype, depth int) bool {
	r := e.resolve(t)
	if r == nil || depth > 64 {
		return false
	}
	if e.isCBool(r, depth) {
		return true
	}
	switch r.kind {
	case tArray:
		return e.typeHoldsBool(r.elem, depth+1)
	case tRecord:
		return e.recordHoldsBool(e.tagDecl(r), depth+1)
	}
	return false
}

// isCBool reports whether C type t binds as a Mk bool: _Bool, or an enum
// whose fixed type is one, through typedefs.
func (e *emitter) isCBool(t *ctype, depth int) bool {
	r := e.resolve(t)
	if r == nil || depth > 64 {
		return false
	}
	switch r.kind {
	case tBuiltin:
		m, _, _ := e.builtin(r.name)
		return m == "bool"
	case tEnum:
		if d := e.tagDecl(r); d != nil && d.fixed != nil {
			return e.isCBool(d.fixed, depth+1)
		}
	}
	return false
}
