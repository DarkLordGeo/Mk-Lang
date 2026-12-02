// Why: a float literal's value is fixed at compile time and must be the
// decimal text correctly rounded once at its width, as str.ParseFloat rounds
// the same text at run time, however long the text and however far its
// exponent.
//
// What: TestFloatValueBoundaries, TestFloatValueMatchesShortParse and
// TestFloatValueNearHalfway.
//
// How: boundary texts (more than 800 significant digits before the point,
// exact ties, subnormal and overflow edges, f32 double rounding, exponents
// past 10000) are built with math/big and compared with hand-written bits;
// random short texts and texts next to an exact halfway point are compared
// with strconv, which rounds texts of fewer than 800 digits correctly.

package syntax

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// floatCase is one literal text, the width it is read at, and the bits it
// must give (ok false: the value rounds past the width's largest finite).
type floatCase struct {
	name string
	raw  string
	bits int
	want uint64
	ok   bool
}

// pow5Digits is the decimal digits of k * 5^n.
func pow5Digits(k int64, n int) string {
	v := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(n)), nil)
	return v.Mul(v, big.NewInt(k)).String()
}

// twoPowDigits is the decimal digits of 2^a - 2^b + d (a > b).
func twoPowDigits(a, b uint, d int64) string {
	x := new(big.Int).Lsh(big.NewInt(1), a)
	x.Sub(x, new(big.Int).Lsh(big.NewInt(1), b))
	return x.Add(x, big.NewInt(d)).String()
}

// fractionDigits is the decimal digits N of an exact binary fraction
// num / 2^e written as N * 10^-e.
func fractionDigits(num *big.Int, e int) string {
	p := new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(e)), nil)
	return new(big.Int).Mul(num, p).String()
}

func boundaryCases() []floatCase {
	z800 := strings.Repeat("0", 801)
	z900 := strings.Repeat("0", 900)
	one := big.NewInt(1)
	// 1 + 2^-24 ± 2^-60: next to f32's halfway point between 1 and
	// 1 + 2^-23, closer than half an f64 ulp, so rounding through f64 first
	// lands on the tie and rounds to even.
	above := new(big.Int).Lsh(one, 60)
	above.Add(above, new(big.Int).Lsh(one, 36))
	below := new(big.Int).Sub(above, one)
	above.Add(above, one)
	return []floatCase{
		{"just above a tie, point first", "9007199254740993." + z800 + "1", 64, 0x4340000000000001, true},
		{"just above a tie, 900 digits before the point", "9007199254740993" + z900 + "1e-901", 64, 0x4340000000000001, true},
		{"a tie, 900 digits before the point", "9007199254740993" + z900 + "0e-901", 64, 0x4340000000000000, true},
		{"a tie past 800 digits with a point", "9007199254740993" + z900 + ".0e-900", 64, 0x4340000000000000, true},
		{"tie to even, down", "9007199254740993.0", 64, 0x4340000000000000, true},
		{"tie to even, up", "9007199254740995.0", 64, 0x4340000000000002, true},
		{"f32 just above a tie, point first", "16777217." + z800 + "1", 32, 0x4B800001, true},
		{"f32 just above a tie, 900 digits before the point", "16777217" + z900 + "1e-901", 32, 0x4B800001, true},
		{"f32 tie to even, down", "16777217.0", 32, 0x4B800000, true},
		{"f32 tie to even, up", "16777219.0", 32, 0x4B800002, true},
		{"f32 not through f64, above", fractionDigits(above, 60) + "e-60", 32, 0x3F800001, true},
		{"f32 not through f64, below", fractionDigits(below, 60) + "e-60", 32, 0x3F800000, true},
		{"f64 of the same text", fractionDigits(above, 60) + "e-60", 64, 0x3FF0000010000000, true},
		{"f64 half the least subnormal", pow5Digits(1, 1075) + "e-1075", 64, 0, true},
		{"f64 just above half the least subnormal", pow5Digits(1, 1075) + "1e-1076", 64, 1, true},
		{"f64 tie between subnormals 1 and 2", pow5Digits(3, 1075) + "e-1075", 64, 2, true},
		{"f64 tie at the least normal", fractionDigits(new(big.Int).Sub(new(big.Int).Lsh(one, 53), one), 1075) + "e-1075", 64, 0x0010000000000000, true},
		{"f32 half the least subnormal", pow5Digits(1, 150) + "e-150", 32, 0, true},
		{"f32 just above half the least subnormal", pow5Digits(1, 150) + "1e-151", 32, 1, true},
		{"f32 tie between subnormals 1 and 2", pow5Digits(3, 150) + "e-150", 32, 2, true},
		{"f64 overflow tie", twoPowDigits(1024, 970, 0) + ".0", 64, 0, false},
		{"f64 just below the overflow tie", twoPowDigits(1024, 970, -1) + ".0", 64, 0x7FEFFFFFFFFFFFFF, true},
		{"f32 overflow tie", twoPowDigits(128, 103, 0) + ".0", 32, 0, false},
		{"f32 just below the overflow tie", twoPowDigits(128, 103, -1) + ".0", 32, 0x7F7FFFFF, true},
		{"1e310 written with 1001 digits", "1" + strings.Repeat("0", 1000) + ".0e-690", 64, 0, false},
		{"1 written with 100001 digits", "1" + strings.Repeat("0", 100000) + ".0e-100000", 64, 0x3FF0000000000000, true},
		{"an exponent past 10000", "0." + strings.Repeat("0", 100000) + "1e100005", 64, 0x40C3880000000000, true},
		{"a huge exponent", "1e99999999999999999999", 64, 0, false},
		{"a huge negative exponent", "1e-99999999999999999999", 64, 0, true},
		{"zero with a huge exponent", "0.0e99999999999999999999", 64, 0, true},
		{"underscores", "1_000.000_5", 64, math.Float64bits(1000.0005), true},
	}
}

// TestFloatValueBoundaries: each boundary text gives exactly its bits.
func TestFloatValueBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range boundaryCases() {
		v, ok := FloatValue(tc.raw, tc.bits)
		if ok != tc.ok {
			t.Errorf("%s: ok %v, want %v (value %g)", tc.name, ok, tc.ok, v)
			continue
		}
		if !ok {
			continue
		}
		got := math.Float64bits(v)
		if tc.bits == 32 {
			got = uint64(math.Float32bits(float32(v)))
		}
		if got != tc.want {
			t.Errorf("%s: bits %#x (%g), want %#x", tc.name, got, v, tc.want)
		}
	}
}

// checkAgainstStrconv compares FloatValue with strconv.ParseFloat on a text
// of fewer than 800 digits.
func checkAgainstStrconv(t *testing.T, raw string, bits int) {
	t.Helper()
	want, err := strconv.ParseFloat(raw, bits)
	over := math.IsInf(want, 0)
	if err != nil && !over {
		t.Fatalf("strconv rejects %q: %v", raw, err)
	}
	got, ok := FloatValue(raw, bits)
	if ok == over {
		t.Fatalf("%q at %d bits: ok %v, strconv %g", raw, bits, ok, want)
	}
	if ok && math.Float64bits(got) != math.Float64bits(want) {
		t.Fatalf("%q at %d bits: %g (%#x), strconv %g (%#x)", raw, bits, got, math.Float64bits(got), want, math.Float64bits(want))
	}
}

// TestFloatValueMatchesShortParse: random texts in every literal form, at
// both widths, agree with strconv.
func TestFloatValueMatchesShortParse(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(7, 11))
	digits := func(n int) string {
		var b strings.Builder
		b.WriteByte(byte('1' + r.IntN(9)))
		for i := 1; i < n; i++ {
			b.WriteByte(byte('0' + r.IntN(10)))
		}
		return b.String()
	}
	for i := 0; i < 20000; i++ {
		var raw string
		switch r.IntN(3) {
		case 0:
			raw = digits(1+r.IntN(25)) + "." + digits(1+r.IntN(25))
		case 1:
			raw = digits(1+r.IntN(40)) + "e" + strconv.Itoa(r.IntN(700)-350)
		default:
			raw = "0." + strings.Repeat("0", r.IntN(30)) + digits(1+r.IntN(30)) + "e" + strconv.Itoa(r.IntN(700)-350)
		}
		checkAgainstStrconv(t, raw, 64)
		checkAgainstStrconv(t, raw, 32)
	}
}

// halfwayText is the exact decimal text N e-E of the point halfway between
// the positive float bits b and its successor, at the given width.
func halfwayText(b uint64, bits int) string {
	mantBits, bias := 52, 1075
	if bits == 32 {
		mantBits, bias = 23, 150
	}
	exp := int(b >> mantBits)
	m := b & (1<<mantBits - 1)
	if exp != 0 {
		m |= 1 << mantBits
	} else {
		exp = 1
	}
	// value = m * 2^(exp-bias); halfway = (2m + 1) * 2^(exp-bias-1).
	num := new(big.Int).SetUint64(2*m + 1)
	e := exp - bias - 1
	if e >= 0 {
		return num.Lsh(num, uint(e)).String() + ".0"
	}
	return fractionDigits(num, -e) + "e-" + strconv.Itoa(-e)
}

// TestFloatValueNearHalfway: the exact halfway point between two adjacent
// floats, and the texts one unit above and below it in a further digit,
// agree with strconv at both widths.
func TestFloatValueNearHalfway(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(3, 5))
	for i := 0; i < 2000; i++ {
		bits := 64
		b := r.Uint64() & 0x7FEFFFFFFFFFFFFF
		if i%2 == 1 {
			bits = 32
			b = uint64(r.Uint32() & 0x7F7FFFFF)
		}
		h := halfwayText(b, bits)
		mant, exp, _ := strings.Cut(h, "e")
		if exp == "" {
			mant, exp = strings.TrimSuffix(mant, ".0"), "0"
		}
		e, _ := strconv.Atoi(exp)
		texts := []string{mant + "e" + strconv.Itoa(e), mant + "1e" + strconv.Itoa(e-1)}
		if len(mant) > 1 {
			// The last digit dropped: just below the halfway point.
			texts = append(texts, mant[:len(mant)-1]+"e"+strconv.Itoa(e+1))
		}
		for _, raw := range texts {
			if len(raw) < 790 {
				checkAgainstStrconv(t, raw, bits)
			}
		}
	}
}
