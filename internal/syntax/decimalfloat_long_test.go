// Why: a float literal may be millions of digits long; reading it must stay
// linear in its length and still round exactly, so the digits past those
// that can decide the rounding are folded into one sticky digit without
// moving the value across any halfway point.
//
// What: TestDecimalFloatBoundedWork, TestDecimalFloatStickyPlacement and
// TestDecimalFloatLongMatchesExact.
//
// How: the bytes a parse allocates are measured for a text of a million
// digits; long texts at and next to every kind of halfway point (the
// 768-digit subnormal one, the overflow ones, both widths) with the point in
// front of, inside and after the dropped digits are compared with the exact
// rational of the whole text rounded by math/big.

package syntax

import (
	"math"
	"math/big"
	"math/rand/v2"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// allocBytes is the bytes f allocates.
func allocBytes(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestDecimalFloatBoundedWork: the parse of a million-digit text allocates
// a bounded amount, not memory (and big-number work) growing with its
// length; FloatValue adds only the copy of the text.
func TestDecimalFloatBoundedWork(t *testing.T) {
	long := "2." + strings.Repeat("7", 1_000_000) + "e-5"
	for _, bits := range []int{32, 64} {
		var v float64
		var ok bool
		n := allocBytes(func() { v, ok = parseDecimalFloat(long, bits) })
		if !ok || v == 0 {
			t.Fatalf("%d bits: %g %v", bits, v, ok)
		}
		if n > 64<<10 {
			t.Errorf("parseDecimalFloat of %d digits at %d bits allocated %d bytes", len(long), bits, n)
		}
		n = allocBytes(func() { v, ok = FloatValue(long, bits) })
		if !ok || v == 0 {
			t.Fatalf("FloatValue at %d bits: %g %v", bits, v, ok)
		}
		if n > 4*uint64(len(long)) {
			t.Errorf("FloatValue of %d digits at %d bits allocated %d bytes", len(long), bits, n)
		}
	}
}

// exactValue is the text rounded from its exact rational by math/big; ok
// is false when that rounds past the width's largest finite.
func exactValue(t *testing.T, raw string, bits int) (float64, bool) {
	t.Helper()
	r, ok := new(big.Rat).SetString(strings.ReplaceAll(raw, "_", ""))
	if !ok {
		t.Fatalf("big.Rat rejects %q", raw)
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
	return f, true
}

// sameAsExact fails unless parseDecimalFloat gives raw's exact rounding.
func sameAsExact(t *testing.T, raw string, bits int) {
	t.Helper()
	want, wok := exactValue(t, raw, bits)
	got, ok := parseDecimalFloat(raw, bits)
	if ok != wok || ok && math.Float64bits(got) != math.Float64bits(want) {
		show := raw
		if len(show) > 60 {
			show = show[:30] + "..." + show[len(show)-30:]
		}
		t.Fatalf("%q (%d chars) at %d bits: %g %v, exact %g %v", show, len(raw), bits, got, ok, want, wok)
	}
}

// pointAt writes the value D * 10^E with the point after p digits of D
// ("0.D" for p 0).
func pointAt(d string, e, p int) string {
	switch {
	case p <= 0:
		return "0." + d + "e" + strconv.Itoa(e+len(d))
	case p >= len(d):
		return d + ".0e" + strconv.Itoa(e)
	}
	return d[:p] + "." + d[p:] + "e" + strconv.Itoa(e+len(d)-p)
}

// halfwayDE is the halfway point after the float bits b as its digits D
// and exponent E (value D * 10^E).
func halfwayDE(b uint64, bits int) (string, int) {
	h := halfwayText(b, bits)
	mant, exp, _ := strings.Cut(h, "e")
	if exp == "" {
		return strings.TrimSuffix(mant, ".0"), 0
	}
	e, _ := strconv.Atoi(exp)
	return mant, e
}

// nearTexts is D * 10^E itself and, for each total digit count q, the
// value one unit above and one unit below it in digit q, each written with
// the point at several places in front of, inside and after the digits
// past the 800th.
func nearTexts(d string, e int, qs []int) []string {
	type de struct {
		d string
		e int
	}
	vals := []de{{d, e}}
	dm1 := new(big.Int)
	dm1.SetString(d, 10)
	dm1.Sub(dm1, big.NewInt(1))
	for _, q := range qs {
		if q <= len(d) {
			continue
		}
		pad := q - len(d)
		vals = append(vals,
			de{d + strings.Repeat("0", pad-1) + "1", e - pad},
			de{dm1.String() + strings.Repeat("9", pad), e - pad})
	}
	var out []string
	for _, v := range vals {
		for _, p := range []int{0, 1, 400, 799, 800, 801, 900, len(v.d) - 1, len(v.d)} {
			if p >= 0 && p <= len(v.d) {
				out = append(out, pointAt(v.d, v.e, p))
			}
		}
	}
	return out
}

// TestDecimalFloatStickyPlacement: a non-zero digit just past the 800th
// counts as a tiny excess over the first 800, wherever the point is, and
// leading zeros do not count toward the 800.
func TestDecimalFloatStickyPlacement(t *testing.T) {
	t.Parallel()
	z := strings.Repeat("0", 799)
	cases := []struct {
		raw  string
		bits int
		want float64
	}{
		{"1." + z + "1", 64, 1},
		{"1." + z + "1", 32, 1},
		{"1" + z + "1e-800", 64, 1},
		{"1" + z + ".1e-799", 64, 1},
		{"1" + z[:400] + "." + z[400:] + "1e-400", 64, 1},
		{"1." + z[:798] + "1", 64, 1 + 1e-799},
		{"0." + strings.Repeat("0", 5000) + "1" + z + "1e5001", 64, 1},
		{"0." + strings.Repeat("0", 5000) + "1" + z + "1e5001", 32, 1},
	}
	for _, tc := range cases {
		got, ok := parseDecimalFloat(tc.raw, tc.bits)
		if !ok || got != tc.want {
			t.Errorf("%d chars at %d bits: %g %v, want %g", len(tc.raw), tc.bits, got, ok, tc.want)
		}
		sameAsExact(t, tc.raw, tc.bits)
	}
	// 2^-1075, half the least f64 subnormal, written after 323 zeros: a
	// tie that rounds to zero; any excess rounds up to the least subnormal.
	p5 := pow5Digits(1, 1075)
	half := "0." + strings.Repeat("0", 1075-len(p5)) + p5
	for raw, want := range map[string]uint64{
		half:                                   0,
		half + strings.Repeat("0", 2000) + "1": 1,
	} {
		got, ok := parseDecimalFloat(raw, 64)
		if !ok || math.Float64bits(got) != want {
			t.Errorf("2^-1075 form of %d chars: %#x %v, want %#x", len(raw), math.Float64bits(got), ok, want)
		}
	}
	// A dropped region of only zeros keeps an exact tie.
	got, ok := parseDecimalFloat("9007199254740993"+strings.Repeat("0", 2000)+".0e-2000", 64)
	if !ok || math.Float64bits(got) != 0x4340000000000000 {
		t.Errorf("tie with 2000 zeros: %#x %v", math.Float64bits(got), ok)
	}
}

// TestDecimalFloatLongMatchesExact: long texts at, just above and just
// below halfway points (the f64 subnormal one with the most digits, both
// overflow ones, random ones, at both widths) round as their exact value.
func TestDecimalFloatLongMatchesExact(t *testing.T) {
	t.Parallel()
	qs := []int{800, 801, 802, 850, 1000}
	type mid struct {
		b    uint64
		bits int
	}
	mids := []mid{
		{0, 64}, {1, 64}, {0x000FFFFFFFFFFFFE, 64}, {0x000FFFFFFFFFFFFF, 64},
		{0x3FF0000000000000, 64}, {0x433FFFFFFFFFFFFF, 64}, {0x7FEFFFFFFFFFFFFF, 64},
		{0, 32}, {1, 32}, {0x007FFFFF, 32}, {0x3F800000, 32}, {0x7F7FFFFF, 32},
	}
	r := rand.New(rand.NewPCG(19, 23))
	for i := 0; i < 24; i++ {
		mids = append(mids, mid{r.Uint64() & 0x7FEFFFFFFFFFFFFF, 64}, mid{uint64(r.Uint32() & 0x7F7FFFFF), 32})
	}
	for _, m := range mids {
		d, e := halfwayDE(m.b, m.bits)
		for _, raw := range nearTexts(d, e, qs) {
			sameAsExact(t, raw, m.bits)
		}
	}
	// The midpoint between the largest f64 subnormal and the least normal
	// has 768 significant digits, the most of any; past it, a digit at
	// position 100000 still decides the rounding.
	d, e := halfwayDE(0x000FFFFFFFFFFFFF, 64)
	if len(d) != 768 {
		t.Fatalf("the subnormal midpoint has %d digits, want 768", len(d))
	}
	for _, raw := range nearTexts(d, e, []int{100_000}) {
		sameAsExact(t, raw, 64)
	}
	// Random long digit strings with random exponents, both widths.
	for i := 0; i < 300; i++ {
		var b strings.Builder
		b.WriteByte(byte('1' + r.IntN(9)))
		n := 780 + r.IntN(400)
		for j := 1; j < n; j++ {
			if r.IntN(4) == 0 {
				b.WriteByte(byte('0' + r.IntN(10)))
			} else {
				b.WriteByte('0')
			}
		}
		raw := pointAt(b.String(), r.IntN(1400)-1150, r.IntN(n+1))
		sameAsExact(t, raw, 64)
		sameAsExact(t, raw, 32)
	}
	// Long texts reach FloatValue with underscores.
	v, ok := FloatValue("9_007_199_254_740_993."+strings.Repeat("0", 2000)+"1", 64)
	if !ok || math.Float64bits(v) != 0x4340000000000001 {
		t.Errorf("long underscored literal: %#x %v", math.Float64bits(v), ok)
	}
}
