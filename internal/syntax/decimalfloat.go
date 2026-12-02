// Why: a float literal's value is decided at compile time and must be the
// decimal text rounded once, exactly, at the literal's width, as
// str.ParseFloat rounds the same text at run time, for any text length and
// any exponent. The lexer (range) and check (value, f32 range) both read it,
// and check may not import syntax, so internal/check/decimalfloat.go holds
// this same code; TestDecimalFloatCopiesAgree keeps the two identical.
//
// What: parseDecimalFloat.
//
// How: the significant digits and a decimal exponent (saturated far past
// any text length) are read once; a value at least 10^309 overflows and one
// below 10^-326 is a signed zero at either width; a short text takes
// Clinger's exact f64 path; every other is rounded from the exact rational
// by math/big, whose Float32 and Float64 round to nearest, ties to even, once.

package syntax

import (
	"math"
	"math/big"
)

// decimalExpCap is where a written exponent stops growing: far past the
// length of any text, so the scaled exponent stays exact in an int.
const decimalExpCap = 1 << 48

// decimalPow10 holds the powers of ten an f64 represents exactly.
var decimalPow10 = [...]float64{1e0, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10,
	1e11, 1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20, 1e21, 1e22}

// parseDecimalFloat is the value of s, an optional sign, digits with at
// most one point, then an optional exponent (e or E, an optional sign,
// digits), rounded once to nearest, ties to even, at bits (32 or 64); a
// 32-bit value is returned widened, exactly. ok is false for a text not in
// that form and for a value that rounds past the width's largest finite. A
// value too small for the width is a zero with the text's sign.
func parseDecimalFloat(s string, bits int) (v float64, ok bool) {
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg = s[0] == '-'
		s = s[1:]
	}
	// The value is sig * 10^exp: sig the digits without leading zeros.
	var sig []byte
	exp := 0
	seen, point := false, false
	i := 0
	for ; i < len(s); i++ {
		c := s[i]
		if c == '.' && !point {
			point = true
			continue
		}
		if c < '0' || c > '9' {
			break
		}
		seen = true
		if point {
			exp--
		}
		if c != '0' || len(sig) > 0 {
			sig = append(sig, c)
		}
	}
	if !seen {
		return 0, false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		esign := 1
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			if s[i] == '-' {
				esign = -1
			}
			i++
		}
		start, e := i, 0
		for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			if e < decimalExpCap {
				e = e*10 + int(s[i]-'0')
			}
		}
		if i == start {
			return 0, false
		}
		exp += esign * e
	}
	if i != len(s) {
		return 0, false
	}
	for len(sig) > 0 && sig[len(sig)-1] == '0' {
		sig = sig[:len(sig)-1]
		exp++
	}
	zero := 0.0
	if neg {
		zero = math.Copysign(0, -1)
	}
	n := len(sig)
	switch {
	case n == 0 || n+exp <= -326:
		// Below 10^-326, under half the least f64 (and f32) subnormal.
		return zero, true
	case n-1+exp >= 309:
		// At least 10^309, past the largest f64 (and f32).
		return 0, false
	}
	if bits == 64 && n <= 15 && exp >= -22 && exp <= 22 {
		// Clinger: an exact integer below 2^53 times or over an exact power
		// of ten rounds once.
		var m uint64
		for _, c := range sig {
			m = m*10 + uint64(c-'0')
		}
		f := float64(m)
		if exp >= 0 {
			f *= decimalPow10[exp]
		} else {
			f /= decimalPow10[-exp]
		}
		if neg {
			f = -f
		}
		return f, true
	}
	num, _ := new(big.Int).SetString(string(sig), 10)
	pow := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exp, -exp))), nil)
	r := new(big.Rat)
	if exp >= 0 {
		r.SetInt(num.Mul(num, pow))
	} else {
		r.SetFrac(num, pow)
	}
	var f float64
	if bits == 32 {
		f32, _ := r.Float32()
		f = float64(f32)
	} else {
		f, _ = r.Float64()
	}
	if math.IsInf(f, 0) {
		return 0, false
	}
	if f == 0 {
		return zero, true
	}
	if neg {
		f = -f
	}
	return f, true
}
