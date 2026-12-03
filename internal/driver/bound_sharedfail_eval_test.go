// Why: compile-time evaluation instantiates generics through mono and can
// reach an impl whose Signature.SharedBeforeFail rejects a cell argument, or
// smuggle a forbidden generic fn value into runtime code.
// What: TestBoundSharedBeforeFail_EvalShapes,
// TestBoundSharedBeforeFail_EvalPolyRecursive and
// TestBoundSharedBeforeFail_EvalCacheAndFlip.
// How: checks and builds standalone and multi-module packages covering const
// and var initializers, fields loops, Box.Free release dispatch, smuggled fn
// values, generators, and warm cache invalidation on type and body edits.

package driver

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
)

const evalSharedBase = `import std.atomic

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok): int {
    Tok(id: _) := r
    return 1
}

export interface Drainer {
    Drain(&self): int
    Close(self): int
}

struct W {
    s: atomic.Spin[?Tok]
}

impl Drainer for W {
    Drain(&self): int {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }

    Close(self): int {
        W(s) := self
        match s.Into() {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }
}

struct N {
    s: atomic.Spin[i32]
}

impl Drainer for N {
    Drain(&self): int {
        var g := self.s.Lock()
        *g.Mut() = 0
        g.Unlock()
        return 0
    }

    Close(self): int {
        N(s: _) := self
        return 0
    }
}

MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

MakeN(): N {
    return N(s: atomic.Spin[i32].New(1))
}

Run[T: Drainer](x: T, acc: mut int): Full!void {
    *acc += x.Drain()
    fail Full
}

interface Putter {
    Put[T: Drainer](&self, x: T, acc: mut int)
}

struct P {
    n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T, acc: mut int) {
        Run(x, acc) else {
            *acc += x.Close()
        }
    }
}
`

func assertEvalE0411(t *testing.T, r Result, file, src, marker, callee, argType string) {
	t.Helper()
	want := []string{boundSharedLine(t, file, src, marker, "E0411")}
	if got := fileLineCodes(r); !slices.Equal(got, want) {
		t.Fatalf("diagnostics %q, want %q\n%s", got, want, r.Report.Text(r.Sources))
	}
	d := r.Report.Diags[0].Diag
	if got := fact(d, "callee"); got != callee {
		t.Errorf("callee fact %q, want %q", got, callee)
	}
	if got := fact(d, "type"); got != argType {
		t.Errorf("type fact %q, want %q", got, argType)
	}
	if got := fact(d, "instance"); got == "" {
		t.Errorf("missing instance fact on E0411")
	}
	if tr, ok := d.FactValue("trace"); !ok || len(tr.List) == 0 {
		t.Errorf("missing trace fact on E0411")
	}
}

func TestBoundSharedBeforeFail_EvalShapes(t *testing.T) {
	const file = "main.mk"

	t.Run("const-bound-call", func(t *testing.T) {
		src := evalSharedBase + `
Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeW(), acc)
}

Count(): int {
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
    return acc
}

const Spent: int = Count() // <- E0411

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
		assertEvalE0411(t, r, file, src, "// <- E0411", "Put", "W")
	})

	t.Run("const-bound-call-plain-safe", func(t *testing.T) {
		src := evalSharedBase + `
Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeN(), acc)
}

Count(): int {
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
    return acc
}

const Spent: int = Count()

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		out, status, _ := runDriverProgram(t, root, Config{Jobs: 2})
		if status != 0 || !strings.Contains(out, "spent 0") {
			t.Fatalf("exit %d, stdout %q, want spent 0", status, out)
		}
	})

	t.Run("var-global-init", func(t *testing.T) {
		src := evalSharedBase + `
Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeW(), acc)
}

Count(): int {
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
    return acc
}

var Spent: int = Count() // <- E0411

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
		assertEvalE0411(t, r, file, src, "// <- E0411", "Put", "W")
	})

	t.Run("fields-loop-const", func(t *testing.T) {
		src := evalSharedBase + `
struct Holder {
    export p: P
}

Walk[T: Fields[Putter] + Plain](x: T, acc: mut int) {
    for name, value in fields(&x) {
        value.Put(MakeW(), acc)
        _ = name
    }
}

Count(): int {
    var acc := 0
    Walk(Holder(p: P(n: 1)), mut acc)
    return acc
}

const Spent: int = Count() // <- E0411

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
		assertEvalE0411(t, r, file, src, "// <- E0411", "Put", "W")
	})

	t.Run("safe-box-free-const", func(t *testing.T) {
		src := evalSharedBase + `
struct K[U] {
    w: U
}

impl[U: Drainer] Free for K[U] {
    Free(self, a: &Alloc) {
        _ = a
        K(w) := self
        var acc := 0
        Run(w, mut acc) else {
            acc += w.Close()
        }
        _ = acc
    }
}

Count(ar: &Arena): int {
    b := Box[K[W]].New(ar.Alloc(), K[W](w: MakeW())).Must()
    b.Free(ar.Alloc())
    return 1
}

const Spent: int = Count(EvalArena()) // <- E0411

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
		assertEvalE0411(t, r, file, src, "// <- E0411", "Free", "W")
	})

	t.Run("const-fn-value-via-bound", func(t *testing.T) {
		src := evalSharedBase + `
interface Maker {
    Make[T: Drainer](&self): fn(T, mut int): Full!void
}

struct M {
    n: int
}

impl Maker for M {
    Make[T: Drainer](&self): fn(T, mut int): Full!void {
        return Run[T]
    }
}

Get[Q: Maker](q: &Q): fn(W, mut int): Full!void {
    return q.Make[W]()
}

MakeBadFn(): fn(W, mut int): Full!void {
    m := M(n: 1)
    return Get(&m)
}

const BadFn: fn(W, mut int): Full!void = MakeBadFn() // <- E0411

export Main(sys: &System): WriteError!void {
    var acc := 0
    w := MakeW()
    BadFn(w, mut acc) else {
        acc += w.Close()
    }
    try sys.Print("spent {n}\n", (n: acc))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
		assertEvalE0411(t, r, file, src, "// <- E0411", "Make", "W")

		var out bytes.Buffer
		rr, _, err := boundSharedSession(t, Config{Root: root, Jobs: 2}).Run(nil, RunIO{Stdout: &out})
		if err != nil {
			t.Fatal(err)
		}
		assertEvalE0411(t, rr, file, src, "// <- E0411", "Make", "W")
		if out.Len() != 0 {
			t.Fatalf("ran a rejected program: %q", out.String())
		}
	})

	t.Run("const-fn-literal-smuggled-to-runtime", func(t *testing.T) {
		src := evalSharedBase + `
MakeClosure[Q: Putter](): fn(&Q, W, mut int) {
    return fn(q: &Q, w: W, acc: mut int) {
        q.Put(w, acc) // <- E0411
    }
}

const BadFn: fn(&P, W, mut int) = MakeClosure[P]()

export Main(sys: &System): WriteError!void {
    var acc := 0
    p := P(n: 1)
    BadFn(&p, MakeW(), mut acc)
    try sys.Print("spent {n}\n", (n: acc))
}
`
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		var out bytes.Buffer
		r, _, err := boundSharedSession(t, Config{Root: root, Jobs: 2}).Run(nil, RunIO{Stdout: &out})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{boundSharedLine(t, file, src, "// <- E0411", "E0411")}
		if got := fileLineCodes(r); !slices.Equal(got, want) {
			t.Fatalf("diagnostics %q, want %q\n%s", got, want, r.Report.Text(r.Sources))
		}
		if out.Len() != 0 {
			t.Fatalf("ran a rejected program: %q", out.String())
		}
	})

	t.Run("gen-bound-call-matches-check-render", func(t *testing.T) {
		lib := `import std.atomic

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok): int {
    Tok(id: _) := r
    return 1
}

export interface Drainer {
    Drain(&self): int
    Close(self): int
}

struct W {
    s: atomic.Spin[?Tok]
}

impl Drainer for W {
    Drain(&self): int {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }

    Close(self): int {
        W(s) := self
        match s.Into() {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }
}

MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

Run[T: Drainer](x: T, acc: mut int): Full!void {
    *acc += x.Drain()
    fail Full
}

interface Putter {
    Put[T: Drainer](&self, x: T, acc: mut int)
}

struct P {
    n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T, acc: mut int) {
        Run(x, acc) else {
            *acc += x.Close()
        }
    }
}

Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeW(), acc)
}

export GenBad(g: mut Gen, t: Type) {
    _ = g
    _ = t
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
}
`
		mainSrc := `import src.lib

struct S {
    x: int
}

gen lib.GenBad(S)

export Main(sys: &System): WriteError!void {
    try sys.Print("ok\n", ())
}
`
		dir := writeTree(t, pkgFiles(map[string]string{
			"src/lib/lib.mk": lib,
			"src/main.mk":    mainSrc,
		}))
		r := check(t, Config{Root: dir, Jobs: 2})
		var gd *diag.Diagnostic
		for _, e := range r.Report.Diags {
			if e.Diag.Code == diag.E0411 && strings.HasPrefix(diag.Location(r.Sources, e.Diag.At), "src/main.mk:7:") {
				gd = e.Diag
			}
		}
		if gd == nil {
			t.Fatalf("no E0411 at gen line:\n%s", r.Report.Text(r.Sources))
		}
		var keys []string
		for _, f := range gd.Facts {
			keys = append(keys, f.Key)
		}
		if !slices.Equal(keys, []string{"callee", "type", "instance", "trace"}) {
			t.Errorf("gen E0411 facts %q, want [callee type instance trace]", keys)
		}
		if fact(gd, "callee") != "Put" || fact(gd, "type") != "W" {
			t.Errorf("callee=%q type=%q, want Put / W", fact(gd, "callee"), fact(gd, "type"))
		}
	})
}

func TestBoundSharedBeforeFail_EvalPolyRecursive(t *testing.T) {
	bins := `[pkg.Bin(name: "p", root: "src", link_script: "", cpu: "", subsystem: "console")]`

	for _, tc := range []struct {
		name         string
		unsafeModule bool
		src          string
		want         string
	}{
		{
			name: "phantom-poly-wrapper",
			src: evalSharedBase + `
struct Phantom[X] {
    n: int
}

struct Poly[T] {
    next: Phantom[Poly[?T]]
}

impl[T] Drainer for Poly[T] {
    Drain(&self): int {
        return self.next.n
    }

    Close(self): int {
        return self.next.n
    }
}

Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(Poly[int](next: Phantom[Poly[?int]](n: 3)), acc)
}

Count(): int {
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
    return acc
}

const Spent: int = Count()

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`,
			want: "spent 6",
		},
		{
			name:         "rawptr-poly-wrapper",
			unsafeModule: true,
			src: "import std.raw\n" + evalSharedBase + `
struct Wrap[X] {
    p: *X
}

struct Poly[T] {
    next: Wrap[Poly[?T]]
}

impl[T] Drainer for Poly[T] {
    Drain(&self): int {
        if raw.IsNull(self.next.p) {
            return 4
        }
        return 0
    }

    Close(self): int {
        if raw.IsNull(self.next.p) {
            return 5
        }
        return 0
    }
}

Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(Poly[int](next: Wrap[Poly[?int]](p: raw.Null[Poly[?int]]())), acc)
}

Count(): int {
    var acc := 0
    p := P(n: 1)
    Go(&p, mut acc)
    return acc
}

const Spent: int = Count()

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`,
			want: "spent 9",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var root string
			if tc.unsafeModule {
				root = writeTree(t, map[string]string{
					"pkg.mk":      manifest(map[string]string{"bins": bins, "unsafe_modules": `["src"]`}),
					"src/main.mk": tc.src,
				})
			} else {
				const file = "main.mk"
				root = filepath.Join(writeTree(t, map[string]string{file: tc.src}), file)
			}
			r := boundSharedSession(t, Config{Root: root, Jobs: 2}).Check()
			if got := fileLineCodes(r); len(got) != 0 {
				t.Fatalf("check diagnostics %q, want none\n%s", got, r.Report.Text(r.Sources))
			}
			out, status, _ := runDriverProgram(t, root, Config{Jobs: 2})
			if status != 0 || !strings.Contains(out, tc.want) {
				t.Fatalf("exit %d, stdout %q, want %q", status, out, tc.want)
			}
		})
	}
}

func TestBoundSharedBeforeFail_EvalCacheAndFlip(t *testing.T) {
	libCell := `import std.atomic

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok): int {
    Tok(id: _) := r
    return 1
}

export interface Drainer {
    Drain(&self): int
    Close(self): int
}

struct W {
    s: atomic.Spin[?Tok]
}

impl Drainer for W {
    Drain(&self): int {
        var g := self.s.Lock()
        v := Replace(g.Mut(), none)
        g.Unlock()
        match v {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }

    Close(self): int {
        W(s) := self
        match s.Into() {
            some(r) {
                return Spend(r)
            }
            none {
                return 0
            }
        }
    }
}

MakeW(): W {
    return W(s: atomic.Spin[?Tok].New(some(Tok(id: 1))))
}

Run[T: Drainer](x: T, acc: mut int): Full!void {
    *acc += x.Drain()
    fail Full
}

export interface Putter {
    Put[T: Drainer](&self, x: T, acc: mut int)
}

export struct P {
    export n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T, acc: mut int) {
        Run(x, acc) else {
            *acc += x.Close()
        }
    }
}

export Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeW(), acc)
}
`
	libPlainField := `import std.atomic

error Full

linear struct Tok {
    id: int
}

Spend(r: Tok): int {
    Tok(id: _) := r
    return 1
}

export interface Drainer {
    Drain(&self): int
    Close(self): int
}

struct W {
    s: atomic.Spin[i32]
}

impl Drainer for W {
    Drain(&self): int {
        var g := self.s.Lock()
        *g.Mut() = 0
        g.Unlock()
        return 0
    }

    Close(self): int {
        W(s: _) := self
        return 0
    }
}

MakeW(): W {
    return W(s: atomic.Spin[i32].New(1))
}

Run[T: Drainer](x: T, acc: mut int): Full!void {
    *acc += x.Drain()
    fail Full
}

export interface Putter {
    Put[T: Drainer](&self, x: T, acc: mut int)
}

export struct P {
    export n: int
}

impl Putter for P {
    Put[T: Drainer](&self, x: T, acc: mut int) {
        Run(x, acc) else {
            *acc += x.Close()
        }
    }
}

export Go[Q: Putter](q: &Q, acc: mut int) {
    q.Put(MakeW(), acc)
}
`
	libPlainTok := strings.Replace(libCell, "linear struct Tok {", "struct Tok {", 1)
	libNoDrain := strings.Replace(libCell, "    *acc += x.Drain()\n", "", 1)

	mainSrc := `import src.lib

Count(): int {
    var acc := 0
    p := lib.P(n: 1)
    lib.Go(&p, mut acc)
    return acc
}

const Spent: int = Count()

export Main(sys: &System): WriteError!void {
    try sys.Print("spent {n}\n", (n: Spent))
}
`
	atSpent := []string{"src/main.mk:10:7:E0411"}

	t.Run("cold-warm-hit", func(t *testing.T) {
		cache := t.TempDir()
		dir := writeTree(t, pkgFiles(map[string]string{
			"src/lib/lib.mk": libCell,
			"src/main.mk":    mainSrc,
		}))
		for step := range 2 {
			r := check(t, Config{Root: dir, CacheDir: cache, Jobs: 2})
			if got := lines(r); !slices.Equal(got, atSpent) {
				t.Fatalf("step %d: got %q, want %q\n%s", step, got, atSpent, r.Report.Text(r.Sources))
			}
			if step == 1 && !slices.Contains(r.Trace.ModulesFromCache, "src") {
				t.Fatalf("step 1: modules from cache %q, not stored %q, want src served from cache",
					r.Trace.ModulesFromCache, r.Trace.NotStored)
			}
		}
	})

	for _, tc := range []struct {
		name  string
		steps []struct {
			lib    string
			reject bool
		}
	}{
		{
			name: "field-flip-cell-to-plain-and-back",
			steps: []struct {
				lib    string
				reject bool
			}{
				{libCell, true},
				{libPlainField, false},
				{libCell, true},
			},
		},
		{
			name: "private-token-kind-flip",
			steps: []struct {
				lib    string
				reject bool
			}{
				{libCell, true},
				{libPlainTok, false},
				{libCell, true},
			},
		},
		{
			name: "callee-body-flip",
			steps: []struct {
				lib    string
				reject bool
			}{
				{libCell, true},
				{libNoDrain, false},
				{libCell, true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			dir := writeTree(t, pkgFiles(map[string]string{
				"src/lib/lib.mk": tc.steps[0].lib,
				"src/main.mk":    mainSrc,
			}))
			for i, st := range tc.steps {
				writeFileAt(t, dir, "src/lib/lib.mk", st.lib)
				var want []string
				if st.reject {
					want = atSpent
				}
				for _, cfg := range []Config{{Root: dir, CacheDir: cache, Jobs: 2}, {Root: dir, NoCache: true, Jobs: 2}} {
					r := check(t, cfg)
					if got := lines(r); !slices.Equal(got, want) {
						t.Fatalf("step %d (noCache=%v): got %q, want %q\n%s", i, cfg.NoCache, got, want, r.Report.Text(r.Sources))
					}
				}
			}
		})
	}
}
