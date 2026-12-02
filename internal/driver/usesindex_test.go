// Why: repeated reference queries must reuse work without changing their sites.
// What: tests for UsesOf reuse, exact sites, standard-library browsing and
// lifetime across checks.
// How: check small packages and a stand-in std, then compare source positions
// and count the work that subsequent queries request.

package driver

import (
	goast "go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"mk/internal/source"
)

func usesTestConfig(t *testing.T) Config {
	t.Helper()
	std := fakeStdFiles()
	std["core/uses.mk"] = `export str.Len(self): int

export TextSize(text: str): int {
    return text.Len()
}
`
	return Config{
		StdDir: writeTree(t, std), KeepSyntax: true, NoCache: true, CacheDir: t.TempDir(),
		Root: writeTree(t, map[string]string{
			"pkg.mk": manifest(nil),
			"app/a.mk": `import lib

Read(s: &str, p: &lib.Sample[int], xs: []int): int {
    return s.Len() + p.Len() + xs.Len() + *p.Read()
}
`,
			"app/b.mk": `import lib

Make(): lib.Sample[int] {
    return lib.Sample[int].New(3)
}

Size(s: str): int {
    return s.Len() + s.Len()
}
`,
			"lib/data.mk": `export struct Sample[T] {
    value: T
}

export Sample[T].New(x: T): Sample[T] {
    return Sample[T](value: x)
}

export Sample[T].Len(&self): int {
    return 1
}

export Sample[T].Read(&self): &T from self {
    return self.Hidden()
}

Sample[T].Hidden(&self): &T from self {
    return &self.value
}

Sample[T].Unused(&self): int {
    return 0
}
`,
		}),
	}
}

func checkUsesTest(t *testing.T, s *Session) Result {
	t.Helper()
	r := s.Check()
	if len(r.Report.Diags) != 0 {
		t.Fatalf("check:\n%s", r.Report.Text(r.Sources))
	}
	return r
}

func newUsesTestSession(t *testing.T, cfg Config) (*Session, Result) {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s, checkUsesTest(t, s)
}

func expectUseSites(t *testing.T, s *Session, name string, want ...string) {
	t.Helper()
	got := s.UsesOf(name)
	if got == nil {
		t.Errorf("UsesOf(%q) = nil, want %q", name, want)
		return
	}
	positions := make([]string, len(got))
	for i, p := range got {
		positions[i] = p.String()
	}
	if !slices.Equal(positions, want) {
		t.Errorf("UsesOf(%q) = %q, want %q", name, positions, want)
	}
}

func TestUsesOf_IndexesBodiesOnce(t *testing.T) {
	s, _ := newUsesTestSession(t, usesTestConfig(t))
	if got := s.UsesOf("Sample"); len(got) == 0 {
		t.Fatal("no resolver sites for Sample")
	}
	mm := s.memo()
	if len(mm.bodies) != 0 {
		t.Fatal("top-level query checked typed bodies")
	}
	builds := 0
	mm.onUseIndexBuild = func() { builds++ }
	queries := []struct {
		name string
		want []string
	}{
		{"Sample.Len", []string{"app/a.mk:4:24"}},
		{"Sample.New", []string{"app/b.mk:4:28"}},
		{"Sample.Read", []string{"app/a.mk:4:46"}},
		{"Sample.Hidden", []string{"lib/data.mk:14:17"}},
		{"str.Len", []string{"app/a.mk:4:14", "app/b.mk:8:14", "app/b.mk:8:24"}},
	}
	sweeps := 0
	for _, q := range queries {
		expectUseSites(t, s, q.name, q.want...)
		if len(mm.bodies) != 0 {
			sweeps++
			// Evict typed bodies so another traversal must request them again.
			clear(mm.bodies)
		}
	}
	if sweeps != 1 {
		t.Errorf("%d owned queries requested typed bodies in %d sweeps, want 1", len(queries), sweeps)
	}
	if builds != 1 {
		t.Errorf("%d owned queries started %d index builds, want 1", len(queries), builds)
	}
}

func TestUsesOf_PreservesSites(t *testing.T) {
	cfg := usesTestConfig(t)
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.UsesOf("Sample.New"); got != nil {
		t.Fatalf("UsesOf before Check = %v, want nil", got)
	}
	checkUsesTest(t, s)
	if got := s.UsesOf("Sample.Missing"); got != nil {
		t.Errorf("UsesOf unknown name = %v, want nil", got)
	}
	expectUseSites(t, s, "Sample.Unused")
	expectUseSites(t, s, "lib.Sample", "app/a.mk:3:23", "app/b.mk:3:13", "app/b.mk:4:16",
		"lib/data.mk:5:8", "lib/data.mk:5:29", "lib/data.mk:6:12", "lib/data.mk:9:8", "lib/data.mk:13:8",
		"lib/data.mk:17:1", "lib/data.mk:21:1")
	expectUseSites(t, s, "lib.Sample.New", "app/b.mk:4:28")
}

func TestUsesOf_GenericChainSpanWork(t *testing.T) {
	const prefix = `struct Token {}

struct Wrap {}

Token.Wrap[T](self): Token {
    _ = SizeOf[T]()
    return self
}

Token.Pin(self): int {
    return 1
}

Probe(p: Token): int {
    return p.Pin()
}

Chain(p: Token): Token {
    return p`
	const path = "app/chain.mk"
	for _, arg := range []string{"int", "Wrap"} {
		t.Run(arg, func(t *testing.T) {
			step := ".Wrap[" + arg + "]()"
			shortVisits := 0
			for _, calls := range []int{80, 160} {
				t.Run(itoaQ(calls), func(t *testing.T) {
					cfg := Config{
						StdDir: fakeStd(t), KeepSyntax: true, NoCache: true, CacheDir: t.TempDir(),
						Root: writeTree(t, map[string]string{
							"pkg.mk": manifest(nil),
							path:     prefix + strings.Repeat(step, calls) + "\n}\n",
						}),
					}
					s, res := newUsesTestSession(t, cfg)
					visits := 0
					s.memo().onUseSpanVisit = func() { visits++ }
					expectUseSites(t, s, "Token.Pin", "app/chain.mk:15:14")
					if visits != 0 {
						t.Errorf("unrelated query visited %d nodes for %d calls, want 0", visits, calls)
					}

					f, ok := res.Sources.ByPath(path)
					if !ok {
						t.Fatalf("Check omitted %s", path)
					}
					var want []string
					for i := range calls {
						off := len(prefix) + i*len(step) + 1
						want = append(want, f.Position(uint32(off)).String())
						if arg == "Wrap" {
							// The fallback picks the last matching spelling in the callee.
							want = append(want, f.Position(uint32(off+len("Wrap["))).String())
						}
					}
					// Measure the chained member as the first query as well.
					s.lsp = nil
					s.memo().onUseSpanVisit = func() { visits++ }
					visits = 0
					expectUseSites(t, s, "Token.Wrap", want...)
					t.Logf("%d calls, %d recursive visits for Token.Wrap", calls, visits)
					if visits > 8*calls || calls == 160 && visits > 2*shortVisits {
						t.Errorf("%d recursive visits for %d calls exceed linear work (80 calls: %d)", visits, calls, shortVisits)
					}
					shortVisits = visits
				})
			}
		})
	}
}

func TestLSPMemo_UsesSerialSessionOwnership(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "lspapi.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range f.Imports {
		if imp.Path.Value == `"sync"` {
			t.Errorf("%s: the LSP memo is owned by a single-goroutine Session and needs no lock", fset.Position(imp.Pos()))
		}
	}
	goast.Inspect(f, func(n goast.Node) bool {
		if sel, ok := n.(*goast.SelectorExpr); ok && sel.Sel.Name == "siteMu" {
			t.Errorf("%s: the world source-site lock must not guard Session queries", fset.Position(sel.Pos()))
		}
		return true
	})
}

func TestUsesOf_ConcurrentFirstQueries(t *testing.T) {
	s, _ := newUsesTestSession(t, usesTestConfig(t))
	var builds atomic.Int32
	const n = 12
	var got [n][]source.Position
	var memos [n]*lspMemo
	var hook sync.Once
	ready := make(chan struct{}, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := source.Guard("concurrent use query", source.Span{}, func() {
				ready <- struct{}{}
				<-start
				mm := s.memo()
				memos[i] = mm
				hook.Do(func() { mm.onUseIndexBuild = func() { builds.Add(1) } })
				got[i] = s.UsesOf("str.Len")
			}); err != nil {
				t.Errorf("query %d: %v", i, err)
			}
		}()
	}
	for range n {
		<-ready
	}
	close(start)
	wg.Wait()
	if count := builds.Load(); count != 1 {
		t.Errorf("%d concurrent queries started %d index builds, want 1", n, count)
	}
	if len(got[0]) != 3 {
		t.Fatalf("first result has %d sites, want 3: %v", len(got[0]), got[0])
	}
	for i, uses := range got[1:] {
		if memos[i+1] != memos[0] {
			t.Errorf("query %d did not share the first memo", i+1)
		}
		if !slices.Equal(uses, got[0]) {
			t.Errorf("query %d = %v, want %v", i+1, uses, got[0])
		}
	}
}

func TestUsesOf_BrowseStd(t *testing.T) {
	cfg := usesTestConfig(t)
	for _, tc := range []struct {
		name   string
		browse bool
		std    []string
	}{
		{name: "package"},
		{name: "package-and-std", browse: true, std: []string{"std/core/uses.mk:4:17"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.BrowseStd = tc.browse
			s, _ := newUsesTestSession(t, cfg)
			want := append([]string{"app/a.mk:4:14", "app/b.mk:8:14", "app/b.mk:8:24"}, tc.std...)
			expectUseSites(t, s, "str.Len", want...)
		})
	}
}

func TestUsesOf_RebuildsAfterCheck(t *testing.T) {
	cfg := usesTestConfig(t)
	s, res := newUsesTestSession(t, cfg)
	expectUseSites(t, s, "str.Len", "app/a.mk:4:14", "app/b.mk:8:14", "app/b.mk:8:24")
	f, ok := res.Sources.ByPath("app/b.mk")
	if !ok {
		t.Fatal("Check omitted app/b.mk")
	}
	updated := strings.Replace(f.Text, "    return s.Len() + s.Len()", "\n    return s.Len()", 1)
	if err := os.WriteFile(filepath.Join(cfg.Root, filepath.FromSlash(f.Path)), []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	checkUsesTest(t, s)
	expectUseSites(t, s, "str.Len", "app/a.mk:4:14", "app/b.mk:9:14")
}
