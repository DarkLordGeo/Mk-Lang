// Why: C headers define constants not only as #define macros, but also as
// static const variables (such as 64-bit Vulkan flags) and INITGUID
// DEFINE_GUID / static const UUID struct constants; binding them as Mk consts
// avoids linker dependencies and gives safe compile-time values.
//
// What: emitConstVar, evalConstInit, evalScalar and evalRecordInit, which
// evaluate top-level const VarDecl AST initializers from Clang's JSON AST.
//
// How: integer, bool, float, enum and transparent-struct initializers are
// evaluated recursively over the decoded AST nodes (literals, casts, unary and
// binary operators, InitListExpr with array_filler, and DeclRefExpr to earlier
// enumerators or const variables) by C's rules for the target (constnum.go).
// A constant binds only when Clang's probe of the variable folds it
// (constprobe.go): a scalar binds the probe's value, and only when the
// evaluation shows its initializer is defined C; a record binds the
// evaluation of its fields.

package cimport

import (
	"math"
	"strconv"
	"strings"
)

// constScalar is one evaluated scalar C constant.
type constScalar struct {
	u       uint64
	signed  bool
	isFloat bool
	f       float64
}

// emitConstVar emits a top-level const VarDecl with an initializer as an Mk
// const, returning false if its type or initializer cannot be bound as one.
func (e *emitter) emitConstVar(d *decl) bool {
	if d.vt == nil || d.initExpr == nil || d.name == "" {
		return false
	}
	rt := e.resolve(d.vt)
	if rt == nil {
		return false
	}
	switch rt.kind {
	case tBuiltin, tEnum:
	case tRecord:
		if rt.union {
			return false
		}
		rd := e.tagDecl(rt)
		if rd == nil || e.structFields[rd] == nil {
			return false
		}
	default:
		return false
	}
	mkTyp, why := e.mkType(d.vt, d.imp)
	if why != "" || mkTyp == "void" || strings.ContainsAny(mkTyp, "*[(") {
		return false
	}
	lit, sc, hasScalar, ok := e.evalConstInit(d.initExpr, d.vt, d.imp)
	if !ok {
		return false
	}
	// Clang folds the probe's copy of the variable only when the variable
	// is a constant: not weak (another definition may replace it at link
	// time) and not volatile.
	p := e.constProbe(d.name)
	if p == nil || !p.ok {
		return false
	}
	if hasScalar {
		// The value is Clang's, from the variable's probe; the evaluation
		// above only vouches that the initializer is defined C.
		if p.value == "" {
			return false
		}
		if sc, ok = scalarOfLit(p.value, e.scalarPrimMk(rt)); !ok {
			return false
		}
		lit = p.value
	}
	e.stats[d.imp].Decls++
	e.stats[d.imp].Direct++
	// C code that names the variable after its macro reads the macro, so a
	// macro of its name that binds in its import keeps the name it would
	// have alone, and the variable takes the next.
	if h := p.hider; h != nil && h.imp == d.imp && h.ok && h.value != "" && h.mkName == "" {
		h.mkName = e.scopes[d.imp].fresh(pascal(h.name), "Const")
	}
	mkName := e.scopes[d.imp].fresh(pascal(d.name), "Const")
	w := &e.mods[d.imp].items
	w.WriteString("\n// C: const " + d.name + "\n")
	w.WriteString("export const " + mkName + ": " + mkTyp + " = " + lit + "\n")
	if hasScalar {
		if d.id != "" {
			e.constVals[d.id] = sc
		}
		if d.extern {
			e.constValsByName[d.name] = sc
		}
	}
	return true
}

// evalConstInit evaluates AST initializer node n for C type targetType into an
// Mk constant expression string.
func (e *emitter) evalConstInit(n *jnode, targetType *ctype, imp int) (lit string, sc constScalar, hasScalar, ok bool) {
	// A typedef whose alignment is not its type's binds as a struct
	// holding its type, or not at all, so no literal of the type is its.
	if n == nil || targetType == nil || e.alignedChain(targetType) {
		return "", constScalar{}, false, false
	}
	rt := e.resolve(targetType)
	if rt == nil {
		return "", constScalar{}, false, false
	}
	switch rt.kind {
	case tBuiltin, tEnum:
		v, ok := e.evalScalar(n, 0)
		if !ok {
			return "", constScalar{}, false, false
		}
		mkTyp, why := e.mkType(targetType, imp)
		if why != "" || mkTyp == "void" {
			return "", constScalar{}, false, false
		}
		primTyp := e.scalarPrimMk(rt)
		if primTyp == "" {
			return "", constScalar{}, false, false
		}
		lit, ok := formatScalarMk(v, primTyp)
		if !ok {
			return "", constScalar{}, false, false
		}
		return lit, v, true, true
	case tArray:
		if rt.n < 0 {
			return "", constScalar{}, false, false
		}
		if n.Kind == "ImplicitValueInitExpr" {
			z := &jnode{Kind: "ImplicitValueInitExpr"}
			elemLit, _, _, ok := e.evalConstInit(z, rt.elem, imp)
			if !ok {
				return "", constScalar{}, false, false
			}
			elems := make([]string, rt.n)
			for i := range elems {
				elems[i] = elemLit
			}
			return "[" + strings.Join(elems, ", ") + "]", constScalar{}, false, true
		}
		if n.Kind != "InitListExpr" {
			return "", constScalar{}, false, false
		}
		elems := make([]string, rt.n)
		if fillers := n.fillerNodes(); len(fillers) > 0 {
			filler := &fillers[0]
			explicit := fillers[1:]
			for i := int64(0); i < rt.n; i++ {
				src := filler
				if int(i) < len(explicit) {
					src = &explicit[i]
				}
				el, _, _, ok := e.evalConstInit(src, rt.elem, imp)
				if !ok {
					return "", constScalar{}, false, false
				}
				elems[i] = el
			}
		} else {
			kids := n.children()
			z := &jnode{Kind: "ImplicitValueInitExpr"}
			for i := int64(0); i < rt.n; i++ {
				src := z
				if int(i) < len(kids) {
					src = &kids[i]
				}
				el, _, _, ok := e.evalConstInit(src, rt.elem, imp)
				if !ok {
					return "", constScalar{}, false, false
				}
				elems[i] = el
			}
		}
		return "[" + strings.Join(elems, ", ") + "]", constScalar{}, false, true
	case tRecord:
		if rt.union {
			return "", constScalar{}, false, false
		}
		rd := e.tagDecl(rt)
		if rd == nil {
			return "", constScalar{}, false, false
		}
		s, ok := e.evalRecordInit(n, rd, imp)
		return s, constScalar{}, false, ok
	}
	return "", constScalar{}, false, false
}

// evalRecordInit formats an InitListExpr or ImplicitValueInitExpr for
// transparent struct rd.
func (e *emitter) evalRecordInit(n *jnode, rd *decl, imp int) (string, bool) {
	sfs := e.structFields[rd]
	if sfs == nil || len(sfs) != len(rd.fields) {
		return "", false
	}
	recQual := e.qual(rd, imp)
	var kids []jnode
	if n.Kind == "InitListExpr" {
		kids = n.children()
		if len(kids) != len(rd.fields) {
			return "", false
		}
	} else if n.Kind != "ImplicitValueInitExpr" {
		return "", false
	}
	z := &jnode{Kind: "ImplicitValueInitExpr"}
	parts := make([]string, len(rd.fields))
	for i := range rd.fields {
		f := &rd.fields[i]
		src := z
		if kids != nil {
			src = &kids[i]
		}
		var flit string
		var ok bool
		if f.anon != nil && f.name == "" {
			flit, ok = e.evalRecordInit(src, f.anon, imp)
		} else {
			flit, _, _, ok = e.evalConstInit(src, f.t, imp)
		}
		if !ok {
			return "", false
		}
		parts[i] = sfs[i].name + ": " + flit
	}
	return recQual + "(" + strings.Join(parts, ", ") + ")", true
}

// evalScalar evaluates a scalar constant AST expression by C's rules for
// the target (constnum.go): integers wrap to their type's width, a value
// of type float is rounded to float, a comparison is unsigned when its
// operands are and a conversion to _Bool tests for non-zero. It refuses
// what C leaves undefined, what depends on plain char's signedness, and an
// operator whose operand or result is of a type it does not model
// (pointer arithmetic, __int128, _BitInt, floating types other than float
// and double); a cast passes a pointer's address through.
func (e *emitter) evalScalar(n *jnode, depth int) (constScalar, bool) {
	if n == nil || depth > 64 {
		return constScalar{}, false
	}
	nt := e.numOf(n.Type)
	bits, signed, hasType := nt.bits, nt.signed, nt.kind == numInt
	switch n.Kind {
	case "ConstantExpr":
		if vs := n.valueStr(); vs != "" && hasType {
			if u, ok := parseIntValue(vs); ok {
				return fitScalar(u, bits, signed, true), true
			}
		}
		if kids := n.children(); len(kids) == 1 {
			return e.evalScalar(&kids[0], depth+1)
		}
	case "IntegerLiteral", "CharacterLiteral":
		if u, ok := parseIntValue(n.valueStr()); ok && hasType {
			return fitScalar(u, bits, signed, true), true
		}
	case "CXXBoolLiteralExpr", "BoolLiteral":
		if n.valueStr() == "true" {
			return constScalar{u: 1, signed: false}, true
		}
		return constScalar{u: 0, signed: false}, true
	case "FloatingLiteral":
		if nt.kind == numFloat {
			// Clang writes the literal's value with enough digits to read
			// back exactly at its own type's precision.
			f, err := strconv.ParseFloat(n.valueStr(), nt.bits)
			if err == nil && finite(f) {
				return constScalar{isFloat: true, f: f}, true
			}
		}
	case "ImplicitValueInitExpr":
		if nt.kind == numFloat {
			return constScalar{isFloat: true}, true
		}
		return constScalar{signed: signed}, true
	case "ParenExpr":
		if kids := n.children(); len(kids) == 1 {
			return e.evalScalar(&kids[0], depth+1)
		}
	case "ImplicitCastExpr", "CStyleCastExpr":
		if n.CastKind == "NullToPointer" {
			return constScalar{}, true
		}
		kids := n.children()
		if len(kids) != 1 {
			return constScalar{}, false
		}
		v, ok := e.evalScalar(&kids[0], depth+1)
		if !ok {
			return constScalar{}, false
		}
		return convertScalar(v, e.numOf(kids[0].Type), nt)
	case "UnaryOperator":
		kids := n.children()
		if len(kids) != 1 || !nt.modeled() || !e.numOf(kids[0].Type).modeled() {
			return constScalar{}, false
		}
		v, ok := e.evalScalar(&kids[0], depth+1)
		if !ok {
			return constScalar{}, false
		}
		if v.isFloat {
			switch n.Opcode {
			case "+":
				return v, true
			case "-":
				return constScalar{isFloat: true, f: -v.f}, true
			case "!":
				if v.f == 0 {
					return constScalar{u: 1, signed: true}, true
				}
				return constScalar{u: 0, signed: true}, true
			}
			return constScalar{}, false
		}
		switch n.Opcode {
		case "+":
			return fitScalar(v.u, bits, signed, true), true
		case "-":
			return fitScalar(uint64(-int64(v.u)), bits, signed, true), true
		case "~":
			return fitScalar(^v.u, bits, signed, true), true
		case "!":
			if v.u == 0 {
				return constScalar{u: 1, signed: true}, true
			}
			return constScalar{u: 0, signed: true}, true
		}
	case "BinaryOperator":
		kids := n.children()
		if len(kids) != 2 {
			return constScalar{}, false
		}
		lt := e.numOf(kids[0].Type)
		if !nt.modeled() || !lt.modeled() || !e.numOf(kids[1].Type).modeled() {
			return constScalar{}, false
		}
		a, okA := e.evalScalar(&kids[0], depth+1)
		b, okB := e.evalScalar(&kids[1], depth+1)
		if !okA || !okB {
			return constScalar{}, false
		}
		return binaryScalar(n.Opcode, a, b, lt, nt)
	case "ConditionalOperator":
		kids := n.children()
		if len(kids) != 3 || !nt.modeled() || !e.numOf(kids[0].Type).modeled() {
			return constScalar{}, false
		}
		cond, ok := e.evalScalar(&kids[0], depth+1)
		if !ok {
			return constScalar{}, false
		}
		if (!cond.isFloat && cond.u != 0) || (cond.isFloat && cond.f != 0) {
			return e.evalScalar(&kids[1], depth+1)
		}
		return e.evalScalar(&kids[2], depth+1)
	case "DeclRefExpr":
		if n.ReferencedDecl == nil {
			return constScalar{}, false
		}
		switch n.ReferencedDecl.Kind {
		case "EnumConstantDecl":
			if v, ok := e.u.enumVals[n.ReferencedDecl.ID]; ok && hasType {
				return fitScalar(uint64(v), bits, signed, true), true
			}
		case "VarDecl":
			if v, ok := e.constVals[n.ReferencedDecl.ID]; ok {
				return v, true
			}
			if v, ok := e.constValsByName[n.ReferencedDecl.Name]; ok {
				return v, true
			}
		}
	}
	return constScalar{}, false
}

func parseIntValue(s string) (uint64, bool) {
	if s == "" {
		return 0, false
	}
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		return u, true
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return uint64(n), true
	}
	return 0, false
}

func fitScalar(u uint64, bits int, signed, hasType bool) constScalar {
	if !hasType || bits <= 0 || bits > 64 {
		return constScalar{u: u, signed: signed}
	}
	if bits == 1 {
		if u != 0 {
			return constScalar{u: 1, signed: false}
		}
		return constScalar{u: 0, signed: false}
	}
	if bits < 64 {
		mask := (uint64(1) << uint(bits)) - 1
		u &= mask
		if signed && (u&(uint64(1)<<uint(bits-1))) != 0 {
			u |= ^mask
		}
	}
	return constScalar{u: u, signed: signed}
}

func (e *emitter) scalarPrimMk(rt *ctype) string {
	if rt == nil {
		return ""
	}
	switch rt.kind {
	case tBuiltin:
		m, _, ok := e.builtin(rt.name)
		if ok && m != "void" {
			return m
		}
	case tEnum:
		if ed := e.tagDecl(rt); ed != nil {
			return e.enumInt(ed)
		}
		return "i32"
	}
	return ""
}

func typeWidthSignMk(mk string) (bits int, signed, ok bool) {
	switch mk {
	case "bool":
		return 1, false, true
	case "i8":
		return 8, true, true
	case "u8":
		return 8, false, true
	case "i16":
		return 16, true, true
	case "u16":
		return 16, false, true
	case "i32":
		return 32, true, true
	case "u32":
		return 32, false, true
	case "i64", "int":
		return 64, true, true
	case "u64", "uint":
		return 64, false, true
	}
	return 0, false, false
}

func formatScalarMk(v constScalar, mk string) (string, bool) {
	if v.isFloat || mk == "f32" || mk == "f64" {
		if mk != "f32" && mk != "f64" {
			return "", false
		}
		bits := 64
		if mk == "f32" {
			bits = 32
		}
		f := v.f
		if !v.isFloat {
			f = intToFloat(v, bits)
		}
		f = roundFloat(f, bits)
		if !finite(f) {
			return "", false
		}
		// The shortest decimal that reads back as the same float64; for an
		// f32 that float64 is the float's value, so it reads back exactly.
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if len(s) > 64 {
			return "", false
		}
		if !strings.Contains(s, ".") {
			s += ".0"
		}
		return s, true
	}
	if mk == "bool" {
		if v.u == 0 {
			return "false", true
		}
		return "true", true
	}
	bits, signed, ok := typeWidthSignMk(mk)
	if !ok {
		return "", false
	}
	fit := fitScalar(v.u, bits, signed, true)
	if !signed {
		return strconv.FormatUint(fit.u, 10), true
	}
	sv := int64(fit.u)
	if sv == math.MinInt64 {
		return "-9223372036854775807 - 1", true
	}
	return strconv.FormatInt(sv, 10), true
}
