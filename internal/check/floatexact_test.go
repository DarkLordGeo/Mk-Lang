// Why: check records a float literal's value in Body.Consts at the literal's
// width, and that value is what every backend emits; it must be the text
// rounded once, exactly, whatever the text's length or exponent.
//
// What: TestFloatLiteralExactConsts, TestE0303_FloatLiteralEdges,
// TestFloatLitFitsF32 and TestE0303_F32ConversionOfLongLiteral.
//
// How: checks small bodies whose literals are boundary texts built with
// math/big and compares each literal's const bits with hand-written ones;
// the edge cases and the `f32(x)` conversions of long literals compare
// diagnostic codes.

package check

import (
	"math/big"
	"strings"
	"testing"

	"mk/internal/ast"
	"mk/internal/types"
)

// floatLitBits is the const bits of each float literal of F, in source
// order, "-" for a literal with no value.
func floatLitBits(t *testing.T, src string) []uint64 {
	t.Helper()
	w := newWorld(t, true)
	b := checkBody(t, w, "", src)
	body := w.c.Check(b.m, b.item("F"))
	var got []uint64
	ast.Inspect(body.Node, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok && l.Kind == ast.TokFloat {
			k := types.NoConst
			if body.Consts != nil {
				k = body.Consts[body.slot(l.ID())]
			}
			if k == types.NoConst {
				t.Errorf("literal %.40s has no value", l.Raw)
				got = append(got, 0)
				return true
			}
			v := w.tab.Consts().Get(k)
			got = append(got, types.LoadUint(v.Bytes, len(v.Bytes)))
		}
		return n != nil
	})
	return got
}

// TestFloatLiteralExactConsts: literals with more than 800 significant
// digits before the point, exact ties and an exponent past 10000 have their
// correctly rounded bits, f32 and f64.
func TestFloatLiteralExactConsts(t *testing.T) {
	t.Parallel()
	z := strings.Repeat("0", 900)
	lits := []struct {
		typ, raw string
		want     uint64
	}{
		{"f64", "9007199254740993" + z + "1e-901", 0x4340000000000001},
		{"f64", "9007199254740993." + strings.Repeat("0", 801) + "1", 0x4340000000000001},
		{"f64", "9007199254740993.0", 0x4340000000000000},
		{"f64", "0." + strings.Repeat("0", 100000) + "1e100005", 0x40C3880000000000},
		{"f32", "16777217" + z + "1e-901", 0x4B800001},
		{"f32", "16777217.0", 0x4B800000},
		{"f32", "16777219.0", 0x4B800002},
		{"f32", new(big.Int).Exp(big.NewInt(5), big.NewInt(150), nil).String() + "1e-151", 1},
	}
	var src strings.Builder
	src.WriteString("F() {\n")
	for i, l := range lits {
		src.WriteString("\tx" + string(rune('a'+i)) + ": " + l.typ + " = " + l.raw + "\n")
		src.WriteString("\t_ = x" + string(rune('a'+i)) + "\n")
	}
	src.WriteString("}\n")
	got := floatLitBits(t, src.String())
	if len(got) != len(lits) {
		t.Fatalf("%d float literals, want %d", len(got), len(lits))
	}
	for i, l := range lits {
		if got[i] != l.want {
			t.Errorf("%s literal %.30s…: bits %#x, want %#x", l.typ, l.raw, got[i], l.want)
		}
	}
}

// TestE0303_FloatLiteralEdges: an f32 literal is E0303 exactly when it rounds
// past f32's largest finite, ties included; a negated one likewise.
func TestE0303_FloatLiteralEdges(t *testing.T) {
	t.Parallel()
	// 2^128 - 2^103 is halfway between f32's largest finite and 2^128, so
	// it rounds to even, past the largest; one less rounds down to it.
	tie := new(big.Int).Lsh(big.NewInt(1), 128)
	tie.Sub(tie, new(big.Int).Lsh(big.NewInt(1), 103))
	below := new(big.Int).Sub(tie, big.NewInt(1))
	runBodyCases(t, []bodyCase{
		{"f32 overflow tie", "F(): f32 {\n\treturn " + tie.String() + ".0\n}\n", "E0303@2:9"},
		{"f32 negated overflow tie", "F(): f32 {\n\treturn -" + tie.String() + ".0\n}\n", "E0303@2:10"},
		{"f32 just below the tie", "F(): f32 {\n\treturn " + below.String() + ".0\n}\n", ""},
		{"f32 1 with 100001 digits", "F(): f32 {\n\treturn 1" + strings.Repeat("0", 100000) + ".0e-100000\n}\n", ""},
	})
}

// f32ConvTexts are float literal texts whose f64 value is or is not exactly
// an f32; the long ones have more than 800 significant digits before the
// point or a 100001-digit significand.
var f32ConvTexts = []struct {
	name, raw string
	fits      bool
}{
	// 2^53 + 1 and a little: f64 rounds it up to 2^53 + 2, which f32 rounds.
	{"just above 2^53+1, 1317 digits before the point", "9007199254740993" + strings.Repeat("0", 1300) + "1e-1301", false},
	{"2^53+2", "9007199254740994.0", false},
	{"1 written with 100001 digits", "1" + strings.Repeat("0", 100000) + ".0e-100000", true},
	// Just below 2^64 + 2^11, which f64 rounds to 2^64.
	{"just below 2^64+2^11, 920 digits", "18446744073709553663" + strings.Repeat("9", 900) + "e-900", true},
	{"2^64", "18446744073709551616.0", true},
	{"separators", "1_000.5", true},
}

// TestFloatLitFitsF32: a float literal's f64 value is judged exactly an f32
// or not by the text's exact rounding, however long the text.
func TestFloatLitFitsF32(t *testing.T) {
	t.Parallel()
	texts := append([]struct {
		name, raw string
		fits      bool
	}{{"past f64", "1e400", false}}, f32ConvTexts...)
	for _, c := range texts {
		if got := floatLitFitsF32(c.raw); got != c.fits {
			t.Errorf("%s: floatLitFitsF32 %v, want %v", c.name, got, c.fits)
		}
	}
}

// TestE0303_F32ConversionOfLongLiteral: `f32(x)` of a float literal is E0303
// exactly when the literal's f64 value is not an f32, however long its text.
func TestE0303_F32ConversionOfLongLiteral(t *testing.T) {
	t.Parallel()
	var cases []bodyCase
	for _, c := range f32ConvTexts {
		want := "E0303@2:9"
		if c.fits {
			want = ""
		}
		cases = append(cases, bodyCase{c.name, "F(): f32 {\n\treturn f32(" + c.raw + ")\n}\n", want})
		cases = append(cases, bodyCase{c.name + ", negated", "F(): f32 {\n\treturn f32(-" + c.raw + ")\n}\n", want})
	}
	runBodyCases(t, cases)
}
