// Why: lexical analyses must agree even on unfinished editor text.
// What: corpus coverage and focused witnesses for file information.
// How: check token offsets against the declaration scan and log the coverage.

package lsp

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"mk/internal/source"
)

func TestFileInfo_CorpusParity(t *testing.T) {
	files, identifiers, lookups, resolved := 0, 0, 0, 0
	check := func(path, text string) {
		ct := code(scan(text))
		files++
		for _, tok := range ct {
			if tok.Kind == tIdent {
				identifiers++
			}
		}
		for _, r := range fileInfoOracleRanges(text, ct) {
			a, b := r[0], r[1]
			for k := a; k <= b; k++ {
				if !isIdent(ct, k) {
					continue
				}
				n := word(text, ct, k)
				for _, off := range [2]int{ct[k].Start, ct[k].End} {
					lookups++
					if at, ok := localDecl(text, ct, a, b, off, n); ok {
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
				t.Errorf("local at %d = (%d, %v), want (%d, %v)", off, got, ok, want, tt.want)
			}
		})
	}
}

func TestFileInfo_LargeItem(t *testing.T) {
	const uses = 2048
	text := "F(p: int) {\n" + strings.Repeat("    _ = p\n", uses) + "}\n"
	ct := code(scan(text))
	queries := 0
	for k, tok := range ct {
		if k > 6 && word(text, ct, k) == "p" {
			queries++
			if at, ok := localDecl(text, ct, 0, len(ct)-1, tok.End, "p"); !ok || at != 2 {
				t.Fatalf("local at %d = (%d, %v), want (2, true)", tok.End, at, ok)
			}
		}
	}
	if queries != uses {
		t.Fatalf("%d queries, want %d", queries, uses)
	}
	t.Logf("%d queries over %d item tokens (%d legacy loop visits)", queries, len(ct), queries*len(ct))
}
