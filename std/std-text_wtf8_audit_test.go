// Why: WTF-8 conversion must form an exact bijection over arbitrary UTF-16 code
// unit sequences (including lone and boundary surrogates across 16/32-byte SIMD
// edges), and NormalizeWtf8 must uphold NFC/NFD/NFKC/NFKD invariants.
//
// What: TestStdTextAudit_Wtf8Bijection1200, TestStdTextAudit_Wtf8NormalizeInvariants,
// and TestStdTextAudit_Wtf8PropCLI.
//
// How: executes >= 1,200 arbitrary u16 cases in release native builds, verifies
// normalization idempotence & surrogate isolation, and runs `mk test --prop`.

package std

import (
	"strings"
	"testing"
)

func TestStdTextAudit_Wtf8Bijection1200(t *testing.T) {
	t.Parallel()
	src := `import std.simd
import std.text.wtf8

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

HasUnpaired(u: []u16): bool {
    var i := 0
    for i < u.Len() {
        c := u[i]
        if c >= 0xD800 && c <= 0xDBFF {
            if i + 1 < u.Len() && u[i + 1] >= 0xDC00 && u[i + 1] <= 0xDFFF {
                i += 2
                continue
            }
            return true
        }
        if c >= 0xDC00 && c <= 0xDFFF {
            return true
        }
        i += 1
    }
    return false
}

export Main(sys: &System): OutOfMemory!void {
    var rng: u64 = 0xDEADBEEF12345678
    // Test 1,200 arbitrary u16 sequences + targeted 16/32-byte SIMD lane boundary patterns
    lane_edges: [14]int = [0, 1, 7, 8, 9, 15, 16, 17, 31, 32, 33, 63, 64, 65]
    for iter in 0..1250 {
        var sub := try sys.arena.Sub()
        defer sub.Free()
        var n := 0
        if iter < 50 {
            n = lane_edges[iter % 14] + (iter / 14)
        } else {
            n = Cast[int](StepRng(mut rng) % 135)
        }
        units := try sub.Slice[u16](n)
        for i in 0..n {
            pick := StepRng(mut rng) % 8
            if pick == 0 {
                units[i] = 0xD800 + Trunc[u16](StepRng(mut rng) % 0x400) // high surrogate
            } else if pick == 1 {
                units[i] = 0xDC00 + Trunc[u16](StepRng(mut rng) % 0x400) // low surrogate
            } else if pick == 2 && i + 1 < n {
                units[i] = 0xD83D
                // reversed on half of cases
                if (iter & 1) == 0 { units[i] = 0xDC00 }
            } else if pick == 3 {
                units[i] = Trunc[u16](StepRng(mut rng) & 0x7F) // ASCII
            } else if pick == 4 {
                units[i] = 0x00E9 // 2-byte UTF-8
            } else if pick == 5 {
                units[i] = 0x20AC // 3-byte UTF-8
            } else {
                units[i] = Trunc[u16](StepRng(mut rng) & 0xFFFF) // completely arbitrary u16
            }
        }
        // Also place surrogate straddling 16-unit and 32-unit SIMD boundaries explicitly on early cases
        if iter < 50 && n >= 18 {
            units[15] = 0xD83D
            units[16] = 0xDE00
            if n >= 34 {
                units[31] = 0xDC01
                units[32] = 0xD802
            }
        }

        w := try wtf8.FromUtf16(&sub, units[..])
        Assert(simd.ValidWtf8(w.AsBytes()))
        Assert(w.Utf16Len() == n)
        Assert(w.Str().IsSome() == !HasUnpaired(units[..]))
        rt := try wtf8.ToUtf16(&sub, w)
        Assert(simd.Equal16(rt, units[..]))
        _ = try w.ToUtf8Lossy(&sub)
    }
}
`
	out := collRun(t, src, "--release")
	if out != "" {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestStdTextAudit_Wtf8NormalizeInvariants(t *testing.T) {
	t.Parallel()
	src := `import std.simd
import std.text
import std.text.wtf8

StepRng(s: mut u64): u64 {
    var z := *s +% 0x9E3779B97F4A7C15
    *s = z
    z = (z ^ (z >> 30)) *% 0xBF58476D1CE4E5B9
    z = (z ^ (z >> 27)) *% 0x94D049BB133111EB
    return z ^ (z >> 31)
}

export Main(sys: &System): OutOfMemory!void {
    a := sys.arena
    forms: [4]text.Form = [text.Form.Nfc, text.Form.Nfd, text.Form.Nfkc, text.Form.Nfkd]

    // 1. Surrogate barrier invariant: lone surrogate separates base & combining mark.
    barrier_u16: [3]u16 = [0x0065, 0xD800, 0x0301] // 'e', U+D800, U+0301
    bw := try wtf8.FromUtf16(a, barrier_u16[..])
    for f in forms {
        norm := try wtf8.NormalizeWtf8(a, bw, f)
        out_u16 := try wtf8.ToUtf16(a, norm)
        // Must remain 3 code units: 0x0065, 0xD800, 0x0301 (no canonical merge across barrier!)
        Assert(simd.Equal16(out_u16, barrier_u16[..]))
    }

    // 2. Composed/decomposed equivalence on both sides of lone surrogates + ligature NFKC/NFKD
    mixed_u16: [7]u16 = [0x0065, 0x0301, 0xDC00, 0xFB01, 0xD801, 0x0041, 0x030A]
    mw := try wtf8.FromUtf16(a, mixed_u16[..])
    n_nfc := try wtf8.NormalizeWtf8(a, mw, text.Form.Nfc)
    u_nfc := try wtf8.ToUtf16(a, n_nfc)
    want_nfc: [5]u16 = [0x00E9, 0xDC00, 0xFB01, 0xD801, 0x00C5]
    Assert(simd.Equal16(u_nfc, want_nfc[..]))

    n_nfkc := try wtf8.NormalizeWtf8(a, mw, text.Form.Nfkc)
    u_nfkc := try wtf8.ToUtf16(a, n_nfkc)
    want_nfkc: [6]u16 = [0x00E9, 0xDC00, 0x0066, 0x0069, 0xD801, 0x00C5]
    Assert(simd.Equal16(u_nfkc, want_nfkc[..]))

    // 3. Idempotence across 400 arbitrary surrogate-interleaved inputs for all 4 forms
    var rng: u64 = 0x5555AAAA11119999
    vocab: [12]u16 = [0x0065, 0x0301, 0x00E9, 0xD800, 0xDC00, 0xD83D, 0xDE00, 0xFB03, 0x212B, 0x00C5, 0x030A, 0x0041]
    for _ in 0..400 {
        var sub := try a.Sub()
        defer sub.Free()
        n := 1 + Cast[int](StepRng(mut rng) % 30)
        us := try sub.Slice[u16](n)
        for i in 0..n {
            us[i] = vocab[Cast[int](StepRng(mut rng) % 12)]
        }
        w := try wtf8.FromUtf16(&sub, us[..])
        for f in forms {
            once := try wtf8.NormalizeWtf8(&sub, w, f)
            twice := try wtf8.NormalizeWtf8(&sub, once, f)
            Assert(simd.ValidWtf8(once.AsBytes()))
            Assert(simd.Equal(once.AsBytes(), twice.AsBytes()))
        }
    }
}
`
	out := collRun(t, src, "--release")
	if out != "" {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestStdTextAudit_Wtf8PropCLI(t *testing.T) {
	t.Parallel()
	r := newDynRoot(t, nil)
	propSrc := `import std.simd
import std.text.wtf8

PropStrToWtf8RoundTrip(s: str): bool
    ensures result
{
    w := wtf8.Wtf8.FromStr(s)
    if !simd.ValidWtf8(w.AsBytes()) {
        return false
    }
    if back := w.Str() {
        return back == s && w.Len() == s.Len() && w.IsEmpty() == (s.Len() == 0)
    }
    return false
}

PropUtf16UnitSearch(xs: []u16, target: u16): bool
    ensures result
{
    pos := simd.IndexUnit16(xs, target)
    cnt := simd.Count16(xs, target)
    if i := pos {
        if i < 0 || i >= xs.Len() || xs[i] != target || cnt <= 0 {
            return false
        }
        for j in 0..i {
            if xs[j] == target {
                return false
            }
        }
        return true
    }
    return cnt == 0
}
`
	r.write(t, "wtf8_prop.mk", propSrc)
	out, st := r.mk(t, "test", "--prop", "wtf8_prop.mk")
	if st != 0 || !strings.Contains(out, "2 passed, 0 failed") {
		t.Fatalf("mk test --prop failed (exit %d):\n%s", st, out)
	}
}
