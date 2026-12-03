// Why: lexical analyses must agree even on unfinished editor text.
// What: corpus coverage and focused witnesses for file information.
// How: check token offsets against the declaration scan and log the coverage.

package lsp

import (
	"io/fs"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"mk/internal/source"
)

func TestFileInfo_CorpusParity(t *testing.T) {
	t.Parallel()
	files, identifiers, lookups, resolved := 0, 0, 0, 0
	check := func(path, text string) {
		toks := scan(text)
		ct := code(toks)
		f := newFileInfo(text, toks)
		if !slices.Equal(f.ct, ct) {
			t.Fatalf("%s: code tokens differ", path)
		}
		var indexed []*fileItem
		for i := range f.items {
			indexed = append(indexed, &f.items[i])
		}
		for i := range f.items {
			for j := range f.items[i].methods {
				indexed = append(indexed, &f.items[i].methods[j])
			}
		}
		ranges := fileInfoOracleRanges(text, ct)
		if len(indexed) != len(ranges) {
			t.Fatalf("%s: %d indexed ranges, want %d", path, len(indexed), len(ranges))
		}
		files++
		for _, tok := range ct {
			if tok.Kind == tIdent {
				identifiers++
			}
		}
		for i, r := range ranges {
			a, b := r[0], r[1]
			item := indexed[i]
			if item.first != a || item.last != b {
				t.Fatalf("%s: range %d is [%d,%d], want %v", path, i, item.first, item.last, r)
			}
			for k := a; k <= b; k++ {
				if !isIdent(ct, k) {
					continue
				}
				n := word(text, ct, k)
				for _, off := range [2]int{ct[k].Start, ct[k].End} {
					lookups++
					at, ok := localDecl(text, ct, a, b, off, n)
					if got, found := f.localDecl(item, off, n, nil); got != at || found != ok {
						t.Fatalf("%s:%d: local %q = (%d, %v), want (%d, %v), item [%d,%d]", path, off, n, got, found, at, ok, a, b)
					}
					if ok {
						resolved++
						if i := tokenIndex(ct, at); i < a || i > b || word(text, ct, i) != n {
							t.Fatalf("%s:%d: local %q points outside its declarations at %d", path, off, n, at)
						}
					}
				}
			}
		}
	}
	stdFiles := 0
	for _, root := range []string{"testdata", filepath.Join("..", "..", "std")} {
		err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
			if err != nil || ent.IsDir() || filepath.Ext(path) != ".mk" {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			check(path, source.Normalize(raw))
			if root != "testdata" {
				stdFiles++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []struct{ name, text string }{
		{"manifest", fixtureManifest}, {"main", fixtureMain}, {"util", fixtureUtil},
		{"scope", scopeFixture}, {"semantic tokens", semFixture},
	} {
		check(fixture.name, fixture.text)
	}
	if stdFiles == 0 || identifiers == 0 || lookups < 2*identifiers || resolved == 0 {
		t.Fatalf("incomplete corpus: %d std files, %d identifiers, %d lookups, %d resolved", stdFiles, identifiers, lookups, resolved)
	}
	t.Logf("%d files (%d std), %d identifiers, %d lookups, %d resolved", files, stdFiles, identifiers, lookups, resolved)
}

func fileInfoOracleRanges(text string, ct []token) [][2]int {
	top := items(text, ct)
	out := append([][2]int(nil), top...)
	for _, r := range top {
		d, ok := itemDecl(text, ct, r[0], r[1])
		if !ok || (d.Detail != "impl" && d.Detail != "interface") {
			continue
		}
		for _, ch := range d.Children {
			a := tokenIndex(ct, ch.Start)
			b := sort.Search(len(ct), func(k int) bool { return ct[k].Start >= ch.End }) - 1
			if ch.Kind == symMethod && a >= 0 && b >= a {
				out = append(out, [2]int{a, b})
			}
		}
	}
	return out
}

func TestFileInfo_LocalScopeBoundaries(t *testing.T) {
	for _, tt := range []struct {
		name, marked string
		want         bool
	}{
		{"forward parameter", "F(x: mut Arena into |st, @st: mut Out) {}", true},
		{"forward generic parameter", "F[T: |U, @U: Plain](x: T) {}", true},
		{"brace stops forward parameter", "F() { |p\n    if yes {}\n    call(fn(p: int) {})\n}", false},
		{"literal parameter", "F() {\n    f := fn(@p: int) { return |p }\n}", true},
		{"literal parameter expired", "F() {\n    f := fn(p: int) {}\n    _ = |p\n}", false},
		{"typed binding", "F() {\n    @p: int = 1\n    _ = |p\n}", true},
		{"destructuring", "F() {\n    Pair(@p, q) := a\n    _ = |p\n}", true},
		{"match payload", "F() {\n    match value {\n        err(cli.Unknown(@p)) { _ = |p }\n    }\n}", true},
		{"sibling loop", "F() {\n    for p in xs { _ = p }\n    for @p in ys { _ = |p }\n}", true},
		{"nested name expires", "F() {\n    @p := 1\n    if yes { p := 2 }\n    _ = |p\n}", true},
		{"first future declaration is not a parameter", "F() {\n    |p\n    p := 1\n    f := fn(p: int) {}\n}", false},
		{"named argument", "F() {\n    call(|p: 1)\n}", false},
		{"unclosed loop", "F() {\n    for @p in xs {\n        _ = |p\n", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text := strings.ReplaceAll(tt.marked, "@", "")
			off := strings.IndexByte(text, '|')
			text = strings.ReplaceAll(text, "|", "")
			want := -1
			if tt.want {
				want = strings.IndexByte(strings.ReplaceAll(tt.marked, "|", ""), '@')
			}
			ct := code(scan(text))
			k := tokenIndex(ct, off)
			if k < 0 {
				t.Fatalf("no token at %d", off)
			}
			a, b := itemOf(text, ct, k)
			if got, ok := localDecl(text, ct, a, b, off, word(text, ct, k)); got != want || ok != tt.want {
				t.Errorf("legacy local at %d = (%d, %v), want (%d, %v)", off, got, ok, want, tt.want)
			}
			f := newFileInfo(text, scan(text))
			if got, ok := f.localDecl(f.itemOf(k), off, word(text, ct, k), nil); got != want || ok != tt.want {
				t.Errorf("indexed local at %d = (%d, %v), want (%d, %v)", off, got, ok, want, tt.want)
			}
		})
	}
}

func TestFileInfo_LargeItem(t *testing.T) {
	const uses = 2048
	text := "F(p: int) {\n" + strings.Repeat("    _ = p\n", uses) + "}\n"
	f := newFileInfo(text, scan(text))
	ct := f.ct
	item := f.itemOf(0)
	queries, probes := 0, 0
	for k, tok := range ct {
		if k > 6 && word(text, ct, k) == "p" {
			queries++
			probes += checkLocalLookupProbes(t, f, item, tok.End, "p", 2, 1)
			probes += checkLocalLookupProbes(t, f, item, tok.End, "absent", -1, 1)
		}
	}
	if queries != uses {
		t.Fatalf("%d queries, want %d", queries, uses)
	}
	t.Logf("%d hits and %d misses over %d item tokens used %d probes", queries, queries, len(ct), probes)
}

func TestFileInfo_LocalLookupProbeBound(t *testing.T) {
	const half = 1024
	const sites = 2*half + 1
	bindings := strings.Repeat("    p := 1\n", half)
	literals := strings.Repeat("    _ = fn(p: int) {}\n", half)
	for _, tt := range []struct {
		name, body, use string
		maxProbes       int
	}{
		{
			"repeated bindings", bindings + "    p := 2\n    _ = p // use\n" + bindings, "p // use",
			1 + bits.Len(uint(sites)),
		},
		{
			"forward parameter", literals + "    _ = fn(x: mut Arena into p, p: mut Out) {}\n" + literals, "p, p: mut Out",
			// At most two visibility steps per site, and one brace per literal plus the enclosing function.
			1 + bits.Len(uint(2*sites)) + bits.Len(uint(sites)) + bits.Len(uint(sites+1)),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			text := "F() {\n" + tt.body + "}\n"
			off := strings.Index(text, tt.use)
			f := newFileInfo(text, scan(text))
			item := f.itemOf(tokenIndex(f.ct, off))
			if item == nil {
				t.Fatal("use is not in an item")
			}
			want, ok := localDecl(text, f.ct, item.first, item.last, off, "p")
			if !ok {
				t.Fatal("oracle did not find a declaration")
			}
			probes := checkLocalLookupProbes(t, f, item, off, "p", want, tt.maxProbes)
			t.Logf("lookup used %d probes, budget %d", probes, tt.maxProbes)
		})
	}
}

func checkLocalLookupProbes(t *testing.T, f *fileInfo, item *fileItem, off int, name string, want, maxProbes int) int {
	t.Helper()
	probes := 0
	if got, ok := f.localDecl(item, off, name, &probes); got != want || ok != (want >= 0) {
		t.Fatalf("local %q at %d = (%d, %v), want (%d, %v)", name, off, got, ok, want, want >= 0)
	}
	if probes < 1 || probes > maxProbes {
		t.Fatalf("local %q at %d used %d probes, want 1..%d", name, off, probes, maxProbes)
	}
	return probes
}

func TestFileInfo_VisibilityTransitions(t *testing.T) {
	// In unfinished text the same name can be declared in overlapping scopes.
	// Two expire together below, exposing the earliest declaration again.
	text := `F() {
    p := 0
    if yes {
        p := 1
        if yes { p := 2 }
        p := 3
    }
    for p in xs { _ = p }
    _ = p
}
`
	ct := code(scan(text))
	f := newFileInfo(text, scan(text))
	item := f.itemOf(0)
	for off := 0; off <= len(text)+1; off++ {
		want, found := localDecl(text, ct, 0, len(ct)-1, off, "p")
		if got, ok := f.localDecl(item, off, "p", nil); got != want || ok != found {
			t.Fatalf("local at %d = (%d, %v), want (%d, %v)", off, got, ok, want, found)
		}
	}
	end := strings.Index(text, "}\n    for") + 1
	for _, tt := range []struct {
		off  int
		decl string
	}{{end, "p := 3"}, {end + 1, "p := 0"}} {
		if at, ok := f.localDecl(item, tt.off, "p", nil); !ok || at != strings.Index(text, tt.decl) {
			t.Errorf("local at %d = (%d, %v), want %s", tt.off, at, ok, tt.decl)
		}
	}
}

func TestFileInfo_TokenStructure(t *testing.T) {
	for _, tt := range []struct{ name, text string }{
		{"empty", "// comment"},
		{"continuations", "F(p: int): int\nrequires p > 0\n{ return p }\nG()\nsection \"hot\"\n{ }\n"},
		{"methods", "export interface I[T] {\n    F(v: T): T\n}\nimpl I[int] for T {\n    export\n    F(v: int) { _ = v }\n    G() {}\n}\n"},
		{"unsafe blocks", "F() {\n    unsafe \"outer\" { unsafe \"inner\" { _ = p } }\n    _ = q\n    unsafe \"other\" { _ = r }\n}\nunsafe F() {}\n"},
		{"incomplete brackets", "]\nF() {\n    unsafe \"unfinished\" { f([here)\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ct := code(scan(tt.text))
			f := newFileInfo(tt.text, scan(tt.text))
			if !slices.Equal(ct, f.ct) {
				t.Fatal("code tokens differ")
			}
			for k := 0; k <= len(ct); k++ {
				if got, want := f.depth[k], depthAt(tt.text, ct, k); got != want {
					t.Fatalf("depth before %d = %d, want %d", k, got, want)
				}
				if k < len(ct) {
					a, b := itemOf(tt.text, ct, k)
					if item := f.itemOf(k); item.first != a || item.last != b {
						t.Fatalf("item at %d = [%d,%d], want [%d,%d]", k, item.first, item.last, a, b)
					}
				}
			}
			var ranges [][2]int
			for k := 0; k+2 < len(ct); k++ {
				if word(tt.text, ct, k) == "unsafe" && ct[k+1].Kind == tString && word(tt.text, ct, k+2) == "{" {
					ranges = append(ranges, [2]int{ct[k].Start, ct[matching(tt.text, ct, k+2)].End})
				}
			}
			for off := 0; off <= len(tt.text); off++ {
				want := slices.ContainsFunc(ranges, func(r [2]int) bool { return r[0] <= off && off < r[1] })
				if got := f.inUnsafe(off); got != want {
					t.Fatalf("unsafe at %d = %v, want %v", off, got, want)
				}
			}
		})
	}
}

func TestFileInfo_DocumentVersion(t *testing.T) {
	s := newStore()
	path := filepath.Join(t.TempDir(), "version.mk")
	uri := pathURI(path)
	old := s.open(uri, path, 1, "F() {\r\n    x := 1\r\n    _ = x\r\n}\r\n")
	if old.info != nil {
		t.Fatal("analysis must be lazy")
	}
	var indexes [8]*fileInfo
	t.Run("concurrent reads", func(t *testing.T) {
		for i := range indexes {
			t.Run("snapshot", func(t *testing.T) {
				t.Parallel()
				if i%2 == 0 {
					old.scan()
				}
				indexes[i] = old.fileInfo()
			})
		}
	})
	f := indexes[0]
	for i, index := range indexes {
		if index == nil || index != f {
			t.Fatalf("read %d did not reuse the index", i)
		}
	}
	newDoc := s.open(uri, path, 2, "// edit\nF() {\n    y := 1\n    _ = y\n}\n")
	newInfo := newDoc.fileInfo()
	if s.get(path) != newDoc || newInfo == f || old.fileInfo() != f {
		t.Fatal("replacing a document must give it a separate analysis")
	}
	for _, snap := range []struct {
		doc   *document
		index *fileInfo
		name  string
	}{{old, f, "x"}, {newDoc, newInfo, "y"}} {
		text := snap.doc.text.s
		off := strings.LastIndex(text, snap.name)
		k := tokenIndex(snap.index.ct, off)
		if k < 0 {
			t.Fatalf("version %d has no token at %d", snap.doc.version, off)
		}
		at, ok := snap.index.localDecl(snap.index.itemOf(k), off, snap.name, nil)
		if want := strings.Index(text, snap.name); !ok || at != want {
			t.Fatalf("version %d: %q = (%d, %v), want (%d, true)", snap.doc.version, snap.name, at, ok, want)
		}
	}
}
