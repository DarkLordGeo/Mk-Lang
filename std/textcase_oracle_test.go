// Why: str.ToLower and str.ToUpper must give Unicode's simple case mapping
// for every scalar, as valid UTF-8, wherever the scalar sits: alone, inside
// ASCII runs the vector path copies, and in one text long enough to grow the
// output many times.
// What: TestTextCaseOracle_EveryScalar, which runs a program over every
// scalar U+0000..U+10FFFF but the surrogates natively at dev, at release and
// with the native backend, and TestTextCaseOracle_ContextAtCompileTime, the
// in-ASCII-run case in the evaluator.
// How: the reference is UnicodeData.txt 18.0.0 from $MK_EVIDENCE/ucd
// (needSimpleCase), the version CaseTable is generated from, checked first
// against goCase (Go's unicode, 17.0.0 here, with the pinned 18.0.0 changes)
// and against the documented cases. The program makes its own input, so no
// scalar is left out, and writes its results back to back; each record is
// compared at its expected length.

package std

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// caseOraclePre and caseOraclePost are the ASCII text around each scalar in
// the program's context records: 33 bytes before it and 41 after, so the
// record is longer than 64 bytes and the scalar sits inside the first vector
// block whatever the vector width.
const (
	caseOraclePre  = "The Quick Brown Fox Jumps Over 01"
	caseOraclePost = "23456789 the lazy DOG, @[`{~ jumped AGAIN"
)

// caseOracleDocumented are the special cases std's documentation names, as
// literal scalars: the simple mapping is one scalar to one, the same in every
// locale, without context.
var caseOracleDocumented = []struct {
	c, lo, up rune
	why       string
}{
	{0x0130, 0x0069, 0x0130, "dotted capital I lowercases to i, no combining dot"},
	{0x0131, 0x0131, 0x0049, "dotless i uppercases to I"},
	{0x00DF, 0x00DF, 0x00DF, "sharp s has no simple uppercase"},
	{0x1E9E, 0x00DF, 0x1E9E, "capital sharp s lowercases to sharp s"},
	{0x03A3, 0x03C3, 0x03A3, "capital sigma lowercases to sigma, never final sigma"},
	{0x03C2, 0x03C2, 0x03A3, "final sigma uppercases to capital sigma"},
	{0x01C5, 0x01C6, 0x01C4, "titlecase digraph"},
	{0x212A, 0x006B, 0x212A, "Kelvin sign lowercases to k: 3 bytes to 1"},
	{0x017F, 0x017F, 0x0053, "long s uppercases to S: 2 bytes to 1"},
	{0x023A, 0x2C65, 0x023A, "2 bytes to 3"},
	{0x2C7E, 0x023F, 0x2C7E, "3 bytes to 2"},
	{0x019B, 0x019B, 0xA7DC, "lambda with stroke: 2 bytes to 3 (Unicode 16.0)"},
	{0x0277, 0x0277, 0xA7DD, "closed omega uppercases (Unicode 18.0)"},
	{0x1E900, 0x1E922, 0x1E900, "4-byte scalar"},
}

// caseOracleRef is needSimpleCase's mapping after the checks the header
// names.
func caseOracleRef(t *testing.T) *simpleCase {
	t.Helper()
	sc := needSimpleCase(t)
	if sc.version != "18.0.0" {
		t.Fatalf("the UCD in $MK_EVIDENCE/ucd is %s, CaseTable's is 18.0.0", sc.version)
	}
	g := goCase()
	for c := rune(0); c <= unicode.MaxRune; c++ {
		for _, upper := range []bool{false, true} {
			if a, b := sc.to(c, upper), g.to(c, upper); a != b {
				t.Fatalf("U+%04X upper=%v: UnicodeData.txt %04X, Go's unicode %s with the 18.0.0 changes %04X", c, upper, a, unicode.Version, b)
			}
		}
	}
	for _, d := range caseOracleDocumented {
		if sc.to(d.c, false) != d.lo || sc.to(d.c, true) != d.up {
			t.Fatalf("U+%04X (%s): the UCD maps it to %04X and %04X, the documentation to %04X and %04X", d.c, d.why, sc.to(d.c, false), sc.to(d.c, true), d.lo, d.up)
		}
	}
	t.Logf("reference: UnicodeData.txt %s; Go's unicode is %s", sc.version, unicode.Version)
	return sc
}

// caseOracleScalars is every Unicode scalar in order.
func caseOracleScalars() []rune {
	out := make([]rune, 0, 0x110000-0x800)
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if utf8.ValidRune(r) {
			out = append(out, r)
		}
	}
	return out
}

// caseOracleContext reports whether the program writes a context record for
// r: every 2-byte scalar and every 251st above.
func caseOracleContext(r rune) bool {
	return r >= 0x80 && (r < 0x800 || r%251 == 0)
}

// caseOracleRecords is what the program writes, record by record, each with
// a label for a failure.
func caseOracleRecords(sc *simpleCase) (recs, labels []string) {
	rs := caseOracleScalars()
	for _, r := range rs {
		recs = append(recs, string(sc.to(r, false))+string(sc.to(r, true)))
		labels = append(labels, fmt.Sprintf("U+%04X alone", r))
	}
	for _, r := range rs {
		if !caseOracleContext(r) {
			continue
		}
		s := caseOraclePre + string(r) + caseOraclePost
		recs = append(recs, sc.mapString(s, false)+sc.mapString(s, true))
		labels = append(labels, fmt.Sprintf("U+%04X between ASCII runs", r))
	}
	all := string(rs)
	recs = append(recs, sc.mapString(all, false)+sc.mapString(all, true))
	labels = append(labels, "every scalar in one text")
	return recs, labels
}

// caseOracleSrc is the program: the alone records, the context records,
// then the one text, each as its ToLower then its ToUpper.
const caseOracleSrc = `// Enc writes v's UTF-8 encoding into b and returns its length.
Enc(b: mut []u8, v: u32): int {
    if v < 0x80 {
        b[0] = Trunc[u8](v)
        return 1
    }
    if v < 0x800 {
        b[0] = Trunc[u8](0xC0 | (v >> 6))
        b[1] = Trunc[u8](0x80 | (v & 0x3F))
        return 2
    }
    if v < 0x10000 {
        b[0] = Trunc[u8](0xE0 | (v >> 12))
        b[1] = Trunc[u8](0x80 | ((v >> 6) & 0x3F))
        b[2] = Trunc[u8](0x80 | (v & 0x3F))
        return 3
    }
    b[0] = Trunc[u8](0xF0 | (v >> 18))
    b[1] = Trunc[u8](0x80 | ((v >> 12) & 0x3F))
    b[2] = Trunc[u8](0x80 | ((v >> 6) & 0x3F))
    b[3] = Trunc[u8](0x80 | (v & 0x3F))
    return 4
}

Scalar(v: u32): bool {
    return v < 0xD800 || (v > 0xDFFF && v <= 0x10FFFF)
}

Context(v: u32): bool {
    return v >= 0x80 && (v < 0x800 || v % 251 == 0)
}

Both(out: mut Writer, a: &Arena, s: str): OutOfMemory|WriteError!void {
    lo := try s.ToLower(a)
    up := try s.ToUpper(a)
    try Print(out, "{lo}{up}", (lo, up))
}

export Main(sys: &System): OutOfMemory|WriteError!void {
    var out := sys.Stdout()
    var a := try Arena.New(sys.heap)
    defer a.Free()
    var buf: [96]u8 = [0; 96]
    pre := "` + caseOraclePre + `"
    post := "` + caseOraclePost + `"
    var total := 0
    var v: u32 = 0
    for v <= 0x10FFFF {
        if Scalar(v) {
            n := Enc(mut buf[..], v)
            total += n
            s := str.From(buf[0..n]) else { Panic("encode") }
            try Both(mut out, &a, s)
            a.Reset()
        }
        v += 1
    }
    v = 0
    for v <= 0x10FFFF {
        if Scalar(v) && Context(v) {
            for k in 0..pre.Len() {
                buf[k] = pre.Byte(k)
            }
            n := Enc(mut buf[pre.Len()..], v)
            for k in 0..post.Len() {
                buf[pre.Len() + n + k] = post.Byte(k)
            }
            s := str.From(buf[0..pre.Len() + n + post.Len()]) else { Panic("encode") }
            try Both(mut out, &a, s)
            a.Reset()
        }
        v += 1
    }
    all := try a.Slice[u8](total)
    var o := 0
    v = 0
    for v <= 0x10FFFF {
        if Scalar(v) {
            o += Enc(mut all[o..], v)
        }
        v += 1
    }
    s := str.From(all[..]) else { Panic("encode") }
    try Both(mut out, &a, s)
    try out.Flush()
}
`

// caseOracleCompare checks stdout against recs: valid UTF-8, then record by
// record at each record's expected length.
func caseOracleCompare(t *testing.T, label, stdout string, recs, labels []string) {
	t.Helper()
	if !utf8.ValidString(stdout) {
		i := 0
		for i < len(stdout) {
			r, n := utf8.DecodeRuneInString(stdout[i:])
			if r == utf8.RuneError && n == 1 {
				break
			}
			i += n
		}
		t.Errorf("%s: output is not UTF-8 at byte %d of %d", label, i, len(stdout))
	}
	off, bad := 0, 0
	for k, w := range recs {
		end := min(off+len(w), len(stdout))
		if g := stdout[off:end]; g != w {
			bad++
			if bad <= 10 {
				t.Errorf("%s: %s: got %+q, want %+q", label, labels[k], g, w)
			}
		}
		off += len(w)
	}
	if off != len(stdout) {
		t.Errorf("%s: %d bytes of output, want %d", label, len(stdout), off)
	}
	if bad > 0 {
		t.Errorf("%s: %d of %d records wrong", label, bad, len(recs))
	}
}

// TestTextCaseOracle_EveryScalar runs caseOracleSrc at dev, at release and
// with the native backend and compares each run with the UCD.
func TestTextCaseOracle_EveryScalar(t *testing.T) {
	t.Parallel()
	sc := caseOracleRef(t)
	recs, labels := caseOracleRecords(sc)
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		label := strings.Join(flags, " ")
		if label == "" {
			label = "dev"
		}
		r := runNative(t, buildNative(t, nil, caseOracleSrc, flags...), "")
		if r.code != 0 {
			t.Fatalf("%s: exit %d\n%s", label, r.code, r.stderr)
		}
		caseOracleCompare(t, label, r.stdout, recs, labels)
	}
}

// TestTextCaseOracle_ContextAtCompileTime maps a scalar of each encoded
// length between the same ASCII runs in the evaluator.
func TestTextCaseOracle_ContextAtCompileTime(t *testing.T) {
	t.Parallel()
	sc := goCase()
	var in, lo, up []string
	for _, r := range []rune{0xC0, 0x023A, 0x2C7E, 0x212A, 0xA7DC, 0x1E900, 0x10400} {
		s := caseOraclePre + string(r) + caseOraclePost
		in = append(in, mkString(s))
		lo = append(lo, mkString(sc.mapString(s, false)))
		up = append(up, mkString(sc.mapString(s, true)))
	}
	fixture := probeHeap + fmt.Sprintf(`
const CoIn: [%[1]d]str = [%[2]s]
const CoLo: [%[1]d]str = [%[3]s]
const CoUp: [%[1]d]str = [%[4]s]

CoCheck(k: int): int {
    var mem: [16384]u8 = [0; 16384]
    unsafe "fixture" {
        heap := MakeHeap(raw.DataMut(mut mem[..]), raw.Of(&ProbeHeapTable))
        var a := Arena.New(&heap) else { return 90 }
        var bad := 0
        l := CoIn[k].ToLower(&a) else {
            a.Free()
            return 91
        }
        if l != CoLo[k] {
            bad += 1
        }
        u := CoIn[k].ToUpper(&a) else {
            a.Free()
            return 92
        }
        if u != CoUp[k] {
            bad += 1
        }
        a.Free()
        return bad
    }
}

`, len(in), strings.Join(in, ", "), strings.Join(lo, ", "), strings.Join(up, ", "))
	var parts []string
	for k := range in {
		fixture += fmt.Sprintf("const Co%d: int = CoCheck(%d)\n", k, k)
		parts = append(parts, fmt.Sprintf("Co%d", k))
	}
	fixture += "\nconst CoOk = [0; 1][" + strings.Join(parts, " + ") + "]\n"
	expectClean(t, "casecontext", fixture)
}
