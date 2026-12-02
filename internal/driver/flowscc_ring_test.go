// Why: a ring of private functions settles its inferred summaries only
// after a loan has travelled the whole ring; the SCC solver must reach the
// same settled summaries whatever order it visits the members in.
// What: TestFlowSCCRing: rings of seven and eight private functions that rotate
// their reference parameters (returned, or stored into a slot) before the
// last one returns or stores one, declared in ring order and in reverse;
// callers whose diagnostics depend on every member's settled summary.
// How: builds each package with frontCheck and compares the codes and
// their lines with the expected verdicts.

package driver

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

// ringSource is n private functions R0..R(n-1); Ri passes its parameters on
// to R(i+1) rotated by rot, and the last also returns (or stores) a and
// calls R0, which closes the ring. reverse declares them last first.
func ringSource(n int, params, rot string, store, reverse bool) string {
	var fns []string
	for i := range n {
		next := (i + 1) % n
		var body strings.Builder
		if store {
			fmt.Fprintf(&body, "R%d(s: mut Slot, %s, n: i32) {\n", i, params)
			if i == n-1 {
				body.WriteString("    if n == 0 {\n        *s.r = a\n        return\n    }\n")
			} else {
				body.WriteString("    if n == 0 {\n        return\n    }\n")
			}
			fmt.Fprintf(&body, "    R%d(s, %s, n - 1)\n}\n", next, rot)
		} else {
			fmt.Fprintf(&body, "R%d(%s, n: i32): &i32 {\n", i, params)
			if i == n-1 {
				body.WriteString("    if n == 0 {\n        return a\n    }\n")
			}
			fmt.Fprintf(&body, "    return R%d(%s, n - 1)\n}\n", next, rot)
		}
		fns = append(fns, body.String())
	}
	if reverse {
		slices.Reverse(fns)
	}
	return strings.Join(fns, "\n")
}

func TestFlowSCCRing(t *testing.T) {
	t.Parallel()
	const abc = "a: &i32, b: &i32, c: &i32"
	// A caller per parameter of R0: x is written while R0's result, made
	// of the parameter it was passed as, is still used.
	returnCallers := `
BadA() {
    var x: i32 = 1
    y: i32 = 2
    z: i32 = 3
    r := R0(&x, &y, &z, 5)
    x = 9
    _ = *r
}

BadB() {
    var x: i32 = 1
    y: i32 = 2
    z: i32 = 3
    r := R0(&y, &x, &z, 5)
    x = 9
    _ = *r
}

BadC() {
    var x: i32 = 1
    y: i32 = 2
    z: i32 = 3
    r := R0(&y, &z, &x, 5)
    x = 9
    _ = *r
}
`
	storeCallers := `
struct Slot {
    r: mut &i32
}

StoreA(cond: bool) {
    base: i32 = 0
    var tgt := &base
    var sl := Slot(r: mut tgt)
    keep: i32 = 1
    if cond {
        short: i32 = 7
        R0(mut sl, &short, &keep, &keep, 5)
    }
    _ = *sl.r
}

StoreB(cond: bool) {
    base: i32 = 0
    var tgt := &base
    var sl := Slot(r: mut tgt)
    keep: i32 = 1
    if cond {
        short: i32 = 7
        R0(mut sl, &keep, &short, &keep, 5)
    }
    _ = *sl.r
}

StoreC(cond: bool) {
    base: i32 = 0
    var tgt := &base
    var sl := Slot(r: mut tgt)
    keep: i32 = 1
    if cond {
        short: i32 = 7
        R0(mut sl, &keep, &keep, &short, 5)
    }
    _ = *sl.r
}
`
	for _, tc := range []struct {
		name    string
		n       int
		rot     string
		store   bool
		callers string
		want    []string // code:caller
	}{
		// a, b, c rotate: every parameter reaches the last one's a.
		{"returned, three rotate", 8, "b, c, a", false, returnCallers, []string{"E0502:BadA", "E0502:BadB", "E0502:BadC"}},
		// a and b swap: around an even ring R0's a comes back as R0's a,
		// so only R0's b reaches the last one's a; around an odd ring both
		// do. c is never returned.
		{"returned, two swap, even", 8, "b, a, c", false, returnCallers, []string{"E0502:BadB"}},
		{"returned, two swap, odd", 7, "b, a, c", false, returnCallers, []string{"E0502:BadA", "E0502:BadB"}},
		{"stored, three rotate", 8, "b, c, a", true, storeCallers, []string{"E0505:StoreA", "E0505:StoreB", "E0505:StoreC"}},
		{"stored, two swap, even", 8, "b, a, c", true, storeCallers, []string{"E0505:StoreB"}},
		{"stored, two swap, odd", 7, "b, a, c", true, storeCallers, []string{"E0505:StoreA", "E0505:StoreB"}},
	} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, reverse %v", tc.name, reverse), func(t *testing.T) {
				t.Parallel()
				src := ringSource(tc.n, abc, tc.rot, tc.store, reverse) + tc.callers
				res := frontCheck(t, Config{Root: writeTree(t, pkgFiles(map[string]string{"app/app.mk": src})), CacheDir: t.TempDir(), Target: types.X86_64Windows})
				if got := ringVerdicts(res); !slices.Equal(got, tc.want) {
					t.Fatalf("verdicts %q, want %q\n%s", got, tc.want, res.Report.Text(res.Sources))
				}
			})
		}
	}
}

// ringVerdicts is each diagnostic as code:caller, the caller being the
// function whose body holds the diagnostic's line, sorted.
func ringVerdicts(res Result) []string {
	var out []string
	for _, e := range res.Report.Diags {
		d := e.Diag
		fn := "?"
		if f := res.Sources.File(d.At.File); f != nil {
			lines := strings.Split(string(f.Text), "\n")
			for i := int(f.LineCol(d.At.Start).Line) - 1; i >= 0 && i < len(lines); i-- {
				if l := lines[i]; l != "" && l[0] != ' ' && l[0] != '}' && strings.Contains(l, "(") {
					fn = l[:strings.Index(l, "(")]
					break
				}
			}
		}
		out = append(out, d.Code.String()+":"+fn)
	}
	slices.Sort(out)
	return out
}
