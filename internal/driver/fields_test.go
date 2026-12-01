// Why: fields(mut x) and lockstep fields(&a, &b) span resolve, check, lower,
// mono, borrow checking and native codegen, so end-to-end driver checks and
// native runs must verify borrow errors, cache verification and field updates.
//
// What: TestFields_BorrowRules (E0501, E0504, E0507, E0508 and disjoint
// places) and TestFields_MutAndLockstepRun (concrete, record and generic mut
// and lockstep programs compiled, run and cache-verified).
//
// How: checks small single-module and multi-file packages through Session and
// executes a compiled binary via buildProgram and runExe.

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestFields_BorrowRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "non-var mut E0508",
			src: `struct P {
    x: int
}

F() {
    p := P(x: 1)
    for _, v in fields(mut p) {
        *v = 2
    }
}
`,
			want: []string{"E0508"},
		},
		{
			name: "shared ref mut E0507",
			src: `struct P {
    x: int
}

F(p: &P) {
    for _, v in fields(mut p) {
        *v = 2
    }
}
`,
			want: []string{"E0507"},
		},
		{
			name: "same local double mut E0501",
			src: `struct P {
    x: int
}

F(var a: P) {
    for _, x, y in fields(mut a, mut a) {
        *x = *y
    }
}
`,
			want: []string{"E0501"},
		},
		{
			name: "same local mut and shared E0504",
			src: `struct P {
    x: int
}

F(var a: P) {
    for _, x, y in fields(mut a, &a) {
        *x += *y
    }
}
`,
			want: []string{"E0504"},
		},
		{
			name: "same local shared and mut E0501",
			src: `struct P {
    x: int
}

F(var a: P) {
    for _, x, y in fields(&a, mut a) {
        *y += *x
    }
}
`,
			want: []string{"E0501"},
		},
		{
			name: "same local double shared ok",
			src: `struct P {
    x: int
}

F(a: &P): int {
    var sum := 0
    for _, x, y in fields(&a, &a) {
        sum += *x + *y
    }
    return sum
}
`,
			want: nil,
		},
		{
			name: "disjoint struct fields double mut ok",
			src: `struct Pair {
    x: int
    y: int
}

struct Both {
    left: Pair
    right: Pair
}

F(var b: Both) {
    for _, l, r in fields(mut b.left, mut b.right) {
        *l += *r
    }
}
`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{
				"pkg.mk": manifest(nil),
				"a/a.mk": tc.src,
			})
			cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), CacheVerify: true}
			res := frontCheck(t, cfg)
			got := codes(res)
			if len(tc.want) == 0 {
				clean(t, res)
			} else if !slices.Equal(got, tc.want) {
				t.Fatalf("codes = %q, want %q\n%s", got, tc.want, res.Report.Text(res.Sources))
			}
		})
	}
}

func TestFields_MutAndLockstepRun(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "main.mk")
	text := `interface Bump {
    Bump(mut self)
}

impl Bump for int {
    Bump(mut self) {
        *self += 10
    }
}

struct Vec2 {
    export x: int
    export y: int
}

BumpAll[A: Fields[Bump] + Plain](v: mut A) {
    for _, f in fields(mut v) {
        f.Bump()
    }
}

ShowTwo[A: Fields[Format] + Plain](w: mut Writer, a: mut A, b: &A): WriteError!void {
    for name, af, bf in fields(mut a, &b) {
        try w.Str(name)
        try w.Str(":")
        try af.Format(w)
        try w.Str(",")
        try bf.Format(w)
        try w.Str(";")
    }
}

export Main(sys: &System): WriteError!void {
    var a := Vec2(x: 1, y: 2)
    b := Vec2(x: 3, y: 4)
    for _, af, bf in fields(mut a, &b) {
        *af += *bf
    }
    var r := (k: 5, m: 6)
    BumpAll(mut r)
    BumpAll(mut a)
    var p := Vec2(x: 7, y: 8)
    for _, pf, bf in fields(&b, mut p) {
        *bf += *pf
    }
    var w := sys.Stdout()
    try ShowTwo(mut w, mut a, &b)
    try sys.Print(" r={rk},{rm} p={px},{py}\n", (rk: r.k, rm: r.m, px: p.x, py: p.y))
}
`
	if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	host := HostTarget()
	exe := buildProgram(t, src, host, types.Dev, t.TempDir())
	wantOut := "x:14,3;y:16,4; r=15,16 p=10,12\n"
	if out, errOut, code := runExe(t, host, exe, ""); code != 0 || out != wantOut {
		t.Fatalf("exit %d, stdout %q, stderr %q; want %q", code, out, errOut, wantOut)
	}
}
