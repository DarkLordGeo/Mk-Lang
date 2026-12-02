// Why: check and syntax each hold parseDecimalFloat, since check may not
// import syntax; a literal's range at the lexer and its value at check must
// come from one parser, so the two files must not drift apart.
//
// What: TestDecimalFloatCopiesAgree and TestDecimalFloatMatchesFloatValue.
//
// How: compares the two files' code after their package clauses byte for
// byte, and the two functions' results over boundary and random texts.

package check

import (
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mk/internal/syntax"
)

// codeAfterPackage is a Go file's text after its package clause.
func codeAfterPackage(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	_, after, ok := strings.Cut(s, "\npackage ")
	if !ok {
		t.Fatalf("%s: no package clause", path)
	}
	_, code, _ := strings.Cut(after, "\n")
	return code
}

// TestDecimalFloatCopiesAgree: check's decimalfloat.go is syntax's, but for
// the header and the package name.
func TestDecimalFloatCopiesAgree(t *testing.T) {
	t.Parallel()
	mine := codeAfterPackage(t, "decimalfloat.go")
	theirs := codeAfterPackage(t, filepath.Join("..", "syntax", "decimalfloat.go"))
	if mine != theirs {
		t.Fatal("internal/check/decimalfloat.go and internal/syntax/decimalfloat.go differ after the package clause; keep them identical")
	}
}

// TestDecimalFloatMatchesFloatValue: check's parser gives syntax.FloatValue's
// result for every text, at both widths, and the negation of it for the
// negated text.
func TestDecimalFloatMatchesFloatValue(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(13, 17))
	texts := []string{"0.0", "1e-400", "1e400", "16777217.0", "3.4028235677973366e38", "9007199254740993." + strings.Repeat("0", 801) + "1",
		"1." + strings.Repeat("0", 799) + "1", "1" + strings.Repeat("0", 799) + "1e-800", "16777217" + strings.Repeat("0", 5000) + "1e-5001",
		"9007199254740993" + strings.Repeat("0", 5000) + ".0e-5000", "0." + strings.Repeat("0", 5000) + "1" + strings.Repeat("0", 799) + "1e5001"}
	for i := 0; i < 200; i++ {
		var b strings.Builder
		b.WriteByte(byte('1' + r.IntN(9)))
		for j := 780 + r.IntN(400); j > 0; j-- {
			b.WriteByte(byte('0' + r.IntN(10)))
		}
		d := b.String()
		p := 1 + r.IntN(len(d)-1)
		texts = append(texts, d[:p]+"."+d[p:]+"e"+strconv.Itoa(r.IntN(1400)-1000))
	}
	for i := 0; i < 5000; i++ {
		texts = append(texts, strconv.FormatUint(r.Uint64()>>r.IntN(64), 10)+"."+strconv.Itoa(r.IntN(1000))+"e"+strconv.Itoa(r.IntN(800)-400))
	}
	for _, s := range texts {
		for _, bits := range []int{32, 64} {
			want, wok := syntax.FloatValue(s, bits)
			got, gok := parseDecimalFloat(s, bits)
			neg, nok := parseDecimalFloat("-"+s, bits)
			if gok != wok || nok != wok || wok && (math.Float64bits(got) != math.Float64bits(want) || math.Float64bits(neg) != math.Float64bits(-want)) {
				t.Fatalf("%q at %d bits: %g %v, -%g %v; FloatValue %g %v", s, bits, got, gok, neg, nok, want, wok)
			}
		}
	}
}
