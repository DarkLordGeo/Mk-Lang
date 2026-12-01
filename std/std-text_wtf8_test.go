// Why: std.text.wtf8 must round-trip arbitrary UTF-16 slices including unpaired
// surrogates, uphold WTF-8 surrogate-merging on Concat and Join, match ECMA-262
// surrogate isolation in NormalizeWtf8, and check cleanly on all targets.
//
// What: TestSTDTEXT_Wtf8Differential (Go oracle comparison for FromUtf16,
// ToUtf16, Concat, Join, Str, ToUtf8Lossy, Utf16Len) and TestSTDTEXT_Wtf8Targets.
//
// How: encodes deterministic UTF-16 test patterns (BMP, astral, lone highs, lone
// lows, reversed pairs, and boundary pairs) in both Go and compiled Mk binaries.

package std

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func goUtf16ToWtf8(units []uint16) []byte {
	var out []byte
	for i := 0; i < len(units); i++ {
		u := units[i]
		if u >= 0xD800 && u <= 0xDBFF && i+1 < len(units) && units[i+1] >= 0xDC00 && units[i+1] <= 0xDFFF {
			r := 0x10000 + ((rune(u) - 0xD800) << 10) + (rune(units[i+1]) - 0xDC00)
			out = utf8.AppendRune(out, r)
			i++
			continue
		}
		if u >= 0xD800 && u <= 0xDFFF {
			r := rune(u)
			out = append(out,
				byte(0xE0|(r>>12)),
				byte(0x80|((r>>6)&0x3F)),
				byte(0x80|(r&0x3F)),
			)
			continue
		}
		out = utf8.AppendRune(out, rune(u))
	}
	return out
}

func goWtf8ToLossy(w []byte) string {
	var out strings.Builder
	for i := 0; i < len(w); {
		if i+2 < len(w) && w[i] == 0xED && w[i+1] >= 0xA0 {
			out.WriteRune(utf8.RuneError)
			i += 3
			continue
		}
		r, sz := utf8.DecodeRune(w[i:])
		out.WriteRune(r)
		i += sz
	}
	return out.String()
}

func goWtf8Hex(bs []byte) string {
	var sb strings.Builder
	for _, b := range bs {
		fmt.Fprintf(&sb, "%02x", b)
	}
	return sb.String()
}

func TestSTDTEXT_Wtf8Differential(t *testing.T) {
	rng := rand.New(rand.NewSource(20261201))
	palette := []uint16{
		0x0000, 0x0041, 0x00E9, 0x0301, 0x20AC, 0xFFFF,
		0xD800, 0xD83D, 0xDBFF,
		0xDC00, 0xDE00, 0xDFFF,
	}
	var samples [][]uint16
	samples = append(samples, nil)
	samples = append(samples, []uint16{0xD83D, 0xDE00})
	samples = append(samples, []uint16{0xD800, 0xDC00})
	samples = append(samples, []uint16{0xDBFF, 0xDFFF})
	samples = append(samples, []uint16{0xDFFF, 0xD800})
	samples = append(samples, []uint16{0xD800, 0x0041, 0xDC00})
	for k := 0; k < 40; k++ {
		n := rng.Intn(48) + 1
		u := make([]uint16, n)
		for i := range u {
			u[i] = palette[rng.Intn(len(palette))]
		}
		samples = append(samples, u)
	}

	var src strings.Builder
	var want strings.Builder
	src.WriteString("import std.simd\nimport std.text\nimport std.text.wtf8\n\n")
	src.WriteString("PushHexByte(t: mut Text, b: u8): OutOfMemory!void {\n")
	src.WriteString("    hex := \"0123456789abcdef\".AsBytes()\n")
	src.WriteString("    hi := Cast[int]((b >> u8(4)) & u8(0xF))\n")
	src.WriteString("    lo := Cast[int](b & u8(0xF))\n")
	src.WriteString("    try t.PushChar(Cast[char](hex[hi]))\n")
	src.WriteString("    try t.PushChar(Cast[char](hex[lo]))\n")
	src.WriteString("}\n\n")
	src.WriteString("HexStr(a: &Arena, bs: []u8): OutOfMemory!str from a {\n")
	src.WriteString("    var t := Text.New(a)\n")
	src.WriteString("    for b in bs {\n")
	src.WriteString("        try PushHexByte(mut t, b)\n")
	src.WriteString("    }\n")
	src.WriteString("    return t.Done()\n")
	src.WriteString("}\n\n")
	src.WriteString("export Main(sys: &System): WriteError!void {\n")
	src.WriteString("    var ar := Arena.New(sys.heap) else { return }\n")
	src.WriteString("    defer ar.Free()\n")
	src.WriteString("    dummy := [u16(0)]\n")
	src.WriteString("    empty16 := dummy[0..0]\n")

	for i, s := range samples {
		if len(s) == 0 {
			fmt.Fprintf(&src, "    s%d := empty16\n", i)
		} else {
			fmt.Fprintf(&src, "    s%d_arr: [%d]u16 = [", i, len(s))
			for j, v := range s {
				if j > 0 {
					src.WriteString(", ")
				}
				fmt.Fprintf(&src, "u16(%d)", v)
			}
			src.WriteString("]\n")
			fmt.Fprintf(&src, "    s%d := s%d_arr[..]\n", i, i)
		}
		fmt.Fprintf(&src, "    w%d := wtf8.FromUtf16(&ar, s%d) else { return }\n", i, i)
		fmt.Fprintf(&src, "    b%d := wtf8.ToUtf16(&ar, w%d) else { return }\n", i, i)
		fmt.Fprintf(&src, "    eq%d := simd.Equal16(s%d, b%d)\n", i, i, i)
		fmt.Fprintf(&src, "    hx%d := HexStr(&ar, w%d.AsBytes()) else { return }\n", i, i)
		fmt.Fprintf(&src, "    ls%d := w%d.ToUtf8Lossy(&ar) else { return }\n", i, i)
		fmt.Fprintf(&src, "    ls_hx%d := HexStr(&ar, ls%d.AsBytes()) else { return }\n", i, i)
		fmt.Fprintf(&src, "    ul%d := w%d.Utf16Len()\n", i, i)
		fmt.Fprintf(&src, "    is_utf8_%d := !w%d.Str().IsNone()\n", i, i)
		fmt.Fprintf(&src, "    try sys.Print(\"%d:{eq},{hx},{lshx},{ul},{is8}\\n\", (eq: eq%d, hx: hx%d, lshx: ls_hx%d, ul: ul%d, is8: is_utf8_%d))\n",
			i, i, i, i, i, i)

		wBytes := goUtf16ToWtf8(s)
		lossy := goWtf8ToLossy(wBytes)
		isUtf8 := utf8.Valid(wBytes)
		fmt.Fprintf(&want, "%d:true,%s,%s,%d,%t\n", i, goWtf8Hex(wBytes), goWtf8Hex([]byte(lossy)), len(s), isUtf8)
	}

	// Boundary Concat checks across random consecutive pairs.
	for i := 0; i+1 < len(samples); i++ {
		fmt.Fprintf(&src, "    cat%d := wtf8.Concat(&ar, w%d, w%d) else { return }\n", i, i, i+1)
		fmt.Fprintf(&src, "    cat_hx%d := HexStr(&ar, cat%d.AsBytes()) else { return }\n", i, i)
		fmt.Fprintf(&src, "    try sys.Print(\"c%d:{hx}\\n\", (hx: cat_hx%d))\n", i, i)

		combined16 := append(append([]uint16(nil), samples[i]...), samples[i+1]...)
		fmt.Fprintf(&want, "c%d:%s\n", i, goWtf8Hex(goUtf16ToWtf8(combined16)))
	}

	// Surrogate-preserving NormalizeWtf8 differential checks across Nfc/Nfd/Nfkc/Nfkd.
	normUnits := []uint16{0x0065, 0x0301, 0xD800, 0x00E9, 0xDC00, 0xFB01, 0x0065, 0xD83D, 0x0301}
	fmt.Fprintf(&src, "    norm_arr: [%d]u16 = [", len(normUnits))
	for j, v := range normUnits {
		if j > 0 {
			src.WriteString(", ")
		}
		fmt.Fprintf(&src, "u16(%d)", v)
	}
	src.WriteString("]\n")
	src.WriteString("    norm_in := wtf8.FromUtf16(&ar, norm_arr[..]) else { return }\n")
	for _, form := range []struct {
		name   string
		mkForm string
		want16 []uint16
	}{
		{"nfc", "text.Form.Nfc", []uint16{0x00E9, 0xD800, 0x00E9, 0xDC00, 0xFB01, 0x0065, 0xD83D, 0x0301}},
		{"nfd", "text.Form.Nfd", []uint16{0x0065, 0x0301, 0xD800, 0x0065, 0x0301, 0xDC00, 0xFB01, 0x0065, 0xD83D, 0x0301}},
		{"nfkc", "text.Form.Nfkc", []uint16{0x00E9, 0xD800, 0x00E9, 0xDC00, 0x0066, 0x0069, 0x0065, 0xD83D, 0x0301}},
		{"nfkd", "text.Form.Nfkd", []uint16{0x0065, 0x0301, 0xD800, 0x0065, 0x0301, 0xDC00, 0x0066, 0x0069, 0x0065, 0xD83D, 0x0301}},
	} {
		fmt.Fprintf(&src, "    nw_%s := wtf8.NormalizeWtf8(&ar, norm_in, %s) else { return }\n", form.name, form.mkForm)
		fmt.Fprintf(&src, "    nx_%s := HexStr(&ar, nw_%s.AsBytes()) else { return }\n", form.name, form.name)
		fmt.Fprintf(&src, "    try sys.Print(\"%s:{hx}\\n\", (hx: nx_%s))\n", form.name, form.name)
		fmt.Fprintf(&want, "%s:%s\n", form.name, goWtf8Hex(goUtf16ToWtf8(form.want16)))
	}
	src.WriteString("}\n")

	got := s8Run(t, nil, src.String(), false)
	if got != want.String() {
		t.Fatalf("WTF-8 differential mismatch:\ngot:\n%s\nwant:\n%s", got, want.String())
	}
}

func TestSTDTEXT_Wtf8Targets(t *testing.T) {
	mainSrc := `import std.text
import std.text.wtf8

export Main(sys: &System): WriteError!void {
    var ar := Arena.New(sys.heap) else { return }
    defer ar.Free()
    w := wtf8.FromUtf16(&ar, [u16(0xD83D), u16(0xDE00), u16(0xD800)][..]) else { return }
    _ = wtf8.NormalizeWtf8(&ar, w, text.Form.Nfc) else { return }
    try sys.Print("ok", ())
}
`
	freeSrc := `import std.text.wtf8

export extern MkEntry() {
    _ = wtf8.Wtf8.FromStr("a").Utf16Len()
}
`
	check := func(t *testing.T, src, target string) (string, int) {
		root := t.TempDir()
		stdDir := copyStd(t, root, nil)
		if err := os.WriteFile(filepath.Join(root, "main.mk"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return mkCmd(t, root, stdDir, "check", "--target", target, "main.mk")
	}

	for _, tc := range []struct {
		target string
		src    string
	}{
		{"x86_64-windows", mainSrc},
		{"x86_64-linux", mainSrc},
		{"aarch64-linux", mainSrc},
		{"x86_64-freestanding", freeSrc},
	} {
		t.Run(tc.target, func(t *testing.T) {
			t.Parallel()
			if out, status := check(t, tc.src, tc.target); status != 0 {
				t.Errorf("mk check --target %s: exit %d\n%s", tc.target, status, out)
			}
		})
	}
}
