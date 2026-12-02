// Why: str.ToUpper and str.ToLower map the 2-byte UTF-8 scalars
// U+0080..U+07FF through flat delta tables, not the CaseTable search; a delta
// the table cannot hold yields bytes that are not UTF-8.
// What: TestCaseMap2ByteScalars, every scalar of U+0080..U+07FF natively at
// dev, at release and with the native backend; TestCaseMap2ByteAtCompileTime,
// the same scalars in the evaluator.
// How: each scalar alone on a line, then all of them on one line; every output
// must be valid UTF-8 and equal UnicodeData.txt's simple mapping read from
// $MK_EVIDENCE/ucd (needSimpleCase).

package std

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// case2ByteScalars is U+0080..U+07FF, the 1,920 scalars of 2-byte UTF-8.
func case2ByteScalars() []rune {
	out := make([]rune, 0, 0x800-0x80)
	for r := rune(0x80); r < 0x800; r++ {
		out = append(out, r)
	}
	return out
}

// TestCaseMap2ByteScalars: stdin holds each scalar alone on a line, then all
// of them on one line (so mappings that lengthen the text grow it many
// times); the program prints each line's ToLower and ToUpper. Every output
// line must be valid UTF-8 and equal the UCD's simple mapping.
func TestCaseMap2ByteScalars(t *testing.T) {
	t.Parallel()
	sc := needSimpleCase(t)
	rs := case2ByteScalars()
	if len(rs) != 1920 {
		t.Fatalf("%d scalars, want 1920", len(rs))
	}
	var in strings.Builder
	var lines []string
	for _, r := range rs {
		in.WriteString(string(r) + "\n")
		lines = append(lines, string(r))
	}
	in.WriteString(string(rs) + "\n")
	lines = append(lines, string(rs))
	src := caseProgram(sc).src
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		r := runNative(t, buildNative(t, nil, src, flags...), in.String())
		if r.code != 0 {
			t.Fatalf("%v: exit %d\n%s", flags, r.code, r.stderr)
		}
		got := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
		if len(got) != 2*len(lines) {
			t.Fatalf("%v: %d output lines, want %d", flags, len(got), 2*len(lines))
		}
		bad := 0
		for k, s := range lines {
			for j, upper := range []bool{false, true} {
				g, w := got[2*k+j], sc.mapString(s, upper)
				if utf8.ValidString(g) && g == w {
					continue
				}
				bad++
				if bad > 10 {
					continue
				}
				what := "ToLower"
				if upper {
					what = "ToUpper"
				}
				subject := fmt.Sprintf("U+%04X", []rune(s)[0])
				if len([]rune(s)) > 1 {
					subject = "all 1920 scalars"
				}
				t.Errorf("%v: %s of %s: valid UTF-8 %v, got %+q, want %+q", flags, what, subject, utf8.ValidString(g), g, w)
			}
		}
		if bad > 0 {
			t.Errorf("%v: %d of %d mappings wrong", flags, bad, 2*len(lines))
		}
	}
}

// TestCaseMap2ByteAtCompileTime maps the same scalars, 64 to a string,
// through an arena over evaluation memory, and compares each ToLower and
// ToUpper with the UCD's simple mapping (equal to a valid UTF-8 text, so
// valid itself).
func TestCaseMap2ByteAtCompileTime(t *testing.T) {
	t.Parallel()
	sc := needSimpleCase(t)
	rs := case2ByteScalars()
	var in, lo, up []string
	for i := 0; i < len(rs); i += 64 {
		s := string(rs[i:min(i+64, len(rs))])
		in = append(in, mkString(s))
		lo = append(lo, mkString(sc.mapString(s, false)))
		up = append(up, mkString(sc.mapString(s, true)))
	}
	n := len(in)
	fixture := probeHeap + fmt.Sprintf(`
const Case2In: [%[1]d]str = [%[2]s]
const Case2Lo: [%[1]d]str = [%[3]s]
const Case2Up: [%[1]d]str = [%[4]s]

Case2Check(from: int, to: int): int {
    var mem: [16384]u8 = [0; 16384]
    unsafe "fixture" {
        heap := MakeHeap(raw.DataMut(mut mem[..]), raw.Of(&ProbeHeapTable))
        var a := Arena.New(&heap) else { return 90 }
        var bad := 0
        for k in from..to {
            l := Case2In[k].ToLower(&a) else {
                a.Free()
                return 91
            }
            if l != Case2Lo[k] {
                bad += 1
            }
            u := Case2In[k].ToUpper(&a) else {
                a.Free()
                return 92
            }
            if u != Case2Up[k] {
                bad += 1
            }
            a.Reset()
        }
        a.Free()
        return bad
    }
}

`, n, strings.Join(in, ", "), strings.Join(lo, ", "), strings.Join(up, ", "))
	// One const per two strings: each evaluation has its own fuel.
	var parts []string
	for k := 0; k < n; k += 2 {
		fixture += fmt.Sprintf("const Case2Part%d: int = Case2Check(%d, %d)\n", k, k, min(k+2, n))
		parts = append(parts, fmt.Sprintf("Case2Part%d", k))
	}
	fixture += "\nconst Case2Ok = [0; 1][" + strings.Join(parts, " + ") + "]\n"
	expectClean(t, "case2byte", fixture)
}
