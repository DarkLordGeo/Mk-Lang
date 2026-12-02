// Why: a constant record's fields are evaluated from Clang's AST, and each
// must hold the value C gives it: C converts and compares by its types'
// widths and signedness, rounds a float operation to float, and leaves
// some conversions and shifts undefined.
//
// What: numType and numOf, the arithmetic type of an AST node, and
// modeled, whether the evaluation computes in it; convertScalar, C's
// conversion of a value between those types; and binaryScalar, C's binary
// operators.
//
// How: integers are held as 64-bit patterns wrapped to their type's width
// (fitScalar), a pointer as its 64-bit address; a float as the float64 of
// its value, rounded to float32 for type float. An integer converts to a
// float through math/big, rounded once to the target's precision; a float
// operation of two floats is exact in float64 before its one rounding to
// float32. Undefined cases are refused, and so is any type numOf does not
// model (__int128, _BitInt, long double): no value passes through one.

package cimport

import (
	"math"
	"math/big"
)

// numKind is the arithmetic class of a C type.
type numKind uint8

const (
	numNone       numKind = iota // not modeled: a record, __int128, _BitInt, or unknown
	numInt                       // an integer, enum or _Bool
	numFloat                     // float or double
	numOtherFloat                // long double and the other floating types
	numPtr                       // a pointer, 64 bits on every target
)

// numType is a C arithmetic type: an integer's width (1 for _Bool) and
// signedness, or a float's width.
type numType struct {
	kind   numKind
	bits   int
	signed bool
	// char: plain char, whose signedness is the target's; its values are
	// held as unsigned bytes.
	char bool
}

// numOf is the arithmetic type of AST type jt.
func (e *emitter) numOf(jt *jtype) numType {
	if jt == nil {
		return numType{}
	}
	qt := jt.Desugared
	if qt == "" {
		qt = jt.QualType
	}
	t := e.resolve(parseType(qt))
	if t == nil {
		return numType{}
	}
	switch t.kind {
	case tBuiltin:
		switch t.name {
		case "float":
			return numType{kind: numFloat, bits: 32}
		case "double":
			return numType{kind: numFloat, bits: 64}
		case "long double", "_Float16", "__fp16", "__bf16", "__float128", "_Float128", "__ibm128":
			return numType{kind: numOtherFloat}
		}
		m, sz, ok := e.builtin(t.name)
		if !ok || sz == 0 {
			return numType{}
		}
		if m == "bool" {
			return numType{kind: numInt, bits: 1}
		}
		return numType{kind: numInt, bits: int(sz * 8), signed: m[0] == 'i', char: t.name == "char"}
	case tEnum:
		ed := e.tagDecl(t)
		if ed == nil {
			return numType{kind: numInt, bits: 32, signed: true}
		}
		if bits, signed, ok := typeWidthSignMk(e.enumInt(ed)); ok {
			return numType{kind: numInt, bits: bits, signed: signed}
		}
	case tPointer:
		return numType{kind: numPtr, bits: 64}
	}
	return numType{}
}

// modeled reports whether an operator's operand or result of type nt is
// one the evaluation computes in: an integer, float or double.
func (nt numType) modeled() bool { return nt.kind == numInt || nt.kind == numFloat }

// finite reports whether f is neither infinite nor NaN.
func finite(f float64) bool { return !math.IsInf(f, 0) && !math.IsNaN(f) }

// roundFloat rounds f to a float of bits (32 or 64) bits.
func roundFloat(f float64, bits int) float64 {
	if bits == 32 {
		return float64(float32(f))
	}
	return f
}

// intToFloat converts integer v to the nearest float of bits bits, ties to
// even, with one rounding.
func intToFloat(v constScalar, bits int) float64 {
	x := new(big.Float)
	if v.signed {
		x.SetInt64(int64(v.u))
	} else {
		x.SetUint64(v.u)
	}
	if bits == 32 {
		f, _ := x.Float32()
		return float64(f)
	}
	f, _ := x.Float64()
	return f
}

// convertScalar converts v, of type from, to type to as C does: an integer
// to or from a pointer keeps its 64-bit pattern (sign-extended from a
// signed integer), as Clang's conversion does. It refuses a type it does
// not model, a pointer to or from a float, a float whose integer part is
// out of to's range (undefined in C), a finite value that overflows a
// float, and a plain char with its top bit set converted to a wider
// integer, a pointer or a float (its value depends on the target's char
// signedness).
func convertScalar(v constScalar, from, to numType) (constScalar, bool) {
	if !from.modeled() && from.kind != numPtr || !to.modeled() && to.kind != numPtr ||
		(from.kind == numPtr || to.kind == numPtr) && (from.kind == numFloat || to.kind == numFloat) {
		return constScalar{}, false
	}
	if from.char && !v.isFloat && v.u&0x80 != 0 && (to.kind != numInt || to.bits > 8) {
		return constScalar{}, false
	}
	switch to.kind {
	case numPtr:
		return constScalar{u: v.u}, true
	case numFloat:
		f := v.f
		if !v.isFloat {
			f = intToFloat(v, to.bits)
		}
		f = roundFloat(f, to.bits)
		if !finite(f) {
			return constScalar{}, false
		}
		return constScalar{isFloat: true, f: f}, true
	case numInt:
		if !v.isFloat {
			return fitScalar(v.u, to.bits, to.signed, true), true
		}
		if to.bits == 1 {
			if v.f != 0 {
				return constScalar{u: 1}, true
			}
			return constScalar{}, true
		}
		t := math.Trunc(v.f)
		if to.signed {
			lim := math.Ldexp(1, to.bits-1)
			if !(t >= -lim && t < lim) {
				return constScalar{}, false
			}
			return fitScalar(uint64(int64(t)), to.bits, true, true), true
		}
		if !(t >= 0 && t < math.Ldexp(1, to.bits)) {
			return constScalar{}, false
		}
		return fitScalar(uint64(t), to.bits, false, true), true
	}
	return constScalar{}, false
}

// binaryScalar applies binary operator op to a and b, whose left operand
// has type lt, giving a value of type rt; both are modeled types. Clang's
// AST has already converted the operands to their common type, so a
// comparison's signedness is its operands' and an arithmetic one's its
// result's. It refuses division by zero and a shift by a negative count
// or by the promoted operand's width or more, all undefined in C.
func binaryScalar(op string, a, b constScalar, lt, rt numType) (constScalar, bool) {
	truth := func(v constScalar) bool { return v.isFloat && v.f != 0 || !v.isFloat && v.u != 0 }
	flag := func(c bool) (constScalar, bool) {
		if c {
			return constScalar{u: 1, signed: true}, true
		}
		return constScalar{signed: true}, true
	}
	switch op {
	case "&&":
		return flag(truth(a) && truth(b))
	case "||":
		return flag(truth(a) || truth(b))
	}
	if a.isFloat || b.isFloat {
		if !a.isFloat || !b.isFloat {
			return constScalar{}, false
		}
		return floatBinary(op, a.f, b.f, rt)
	}
	if lt.kind != numInt || rt.kind != numInt {
		return constScalar{}, false
	}
	opSigned, cmpSigned := rt.signed, lt.signed
	less := func(x, y uint64) bool {
		if cmpSigned {
			return int64(x) < int64(y)
		}
		return x < y
	}
	var out uint64
	switch op {
	case "+":
		out = a.u + b.u
	case "-":
		out = a.u - b.u
	case "*":
		out = a.u * b.u
	case "/", "%":
		if b.u == 0 {
			return constScalar{}, false
		}
		switch {
		case opSigned && op == "/":
			out = uint64(int64(a.u) / int64(b.u))
		case opSigned:
			out = uint64(int64(a.u) % int64(b.u))
		case op == "/":
			out = a.u / b.u
		default:
			out = a.u % b.u
		}
	case "<<", ">>":
		if b.signed && int64(b.u) < 0 || b.u >= uint64(rt.bits) {
			return constScalar{}, false
		}
		switch {
		case op == "<<":
			out = a.u << b.u
		case opSigned:
			out = uint64(int64(a.u) >> b.u)
		default:
			out = a.u >> b.u
		}
	case "&":
		out = a.u & b.u
	case "|":
		out = a.u | b.u
	case "^":
		out = a.u ^ b.u
	case "==":
		return flag(a.u == b.u)
	case "!=":
		return flag(a.u != b.u)
	case "<":
		return flag(less(a.u, b.u))
	case "<=":
		return flag(!less(b.u, a.u))
	case ">":
		return flag(less(b.u, a.u))
	case ">=":
		return flag(!less(a.u, b.u))
	default:
		return constScalar{}, false
	}
	return fitScalar(out, rt.bits, opSigned, true), true
}

// floatBinary applies op to floats a and b, giving a value of type rt: an
// arithmetic result is rounded to rt's precision (exact in float64 first
// for two floats), a comparison is an int.
func floatBinary(op string, a, b float64, rt numType) (constScalar, bool) {
	var r float64
	switch op {
	case "+":
		r = float64(a + b)
	case "-":
		r = float64(a - b)
	case "*":
		r = float64(a * b)
	case "/":
		if b == 0 {
			return constScalar{}, false
		}
		r = float64(a / b)
	case "==", "!=", "<", "<=", ">", ">=":
		var c bool
		switch op {
		case "==":
			c = a == b
		case "!=":
			c = a != b
		case "<":
			c = a < b
		case "<=":
			c = a <= b
		case ">":
			c = a > b
		default:
			c = a >= b
		}
		if c {
			return constScalar{u: 1, signed: true}, true
		}
		return constScalar{signed: true}, true
	default:
		return constScalar{}, false
	}
	if rt.kind != numFloat {
		return constScalar{}, false
	}
	r = roundFloat(r, rt.bits)
	if !finite(r) {
		return constScalar{}, false
	}
	return constScalar{isFloat: true, f: r}, true
}
