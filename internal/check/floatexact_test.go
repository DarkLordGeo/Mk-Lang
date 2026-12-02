// Why: check records a float literal's value in Body.Consts at the literal's
// width, and that value is what every backend emits; it must be the text
// rounded once, exactly, whatever the text's length or exponent.
//
// What: TestFloatLiteralExactConsts and TestE0303_FloatLiteralEdges.
//
// How: checks small bodies whose literals are boundary texts built with
// math/big and compares each literal's const bits with hand-written ones;
// the edge cases compare diagnostic codes.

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
