// Why: ordinary visibility checks must share the access rules, while
// public API and cross-module projections sometimes need the export bit itself.
// What: TestVisibility_ExportedSelectors classifies direct Exported selectors.
// How: parse check and resolve, and match selectors by file, function and
// expression, counting repeated occurrences without depending on line numbers.

package check

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type exportSelector struct {
	file, function, expression string
}

type exportClassification struct {
	site             exportSelector
	category, reason string
}

func TestVisibility_ExportedSelectors(t *testing.T) {
	for _, problem := range exportSelectorProblems(t, os.DirFS(".."), nil) {
		t.Error(problem)
	}
}

func exportSelectorProblems(t *testing.T, root fs.FS, inventory []exportClassification) []string {
	t.Helper()
	remaining := make(map[exportSelector]int, len(inventory))
	for _, entry := range inventory {
		switch entry.category {
		case "canSee", "public-API", "outside-module":
		default:
			t.Fatalf("%+v: unknown classification %q", entry.site, entry.category)
		}
		if strings.TrimSpace(entry.reason) == "" {
			t.Fatalf("%+v: classification needs a reason", entry.site)
		}
		remaining[entry.site]++
	}

	var problems []string
	for _, dir := range []string{"check", "resolve"} {
		files, err := fs.ReadDir(root, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			name := file.Name()
			if file.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := dir + "/" + name
			src, err := fs.ReadFile(root, path)
			if err != nil {
				t.Fatal(err)
			}
			set := token.NewFileSet()
			tree, err := parser.ParseFile(set, path, src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			f := set.File(tree.Pos())
			spelling := func(n ast.Node) string {
				return string(src[f.Offset(n.Pos()):f.Offset(n.End())])
			}
			for _, decl := range tree.Decls {
				function := "<package scope>"
				if fn, ok := decl.(*ast.FuncDecl); ok {
					function = fn.Name.Name
					if fn.Recv != nil && len(fn.Recv.List) > 0 {
						function = "(" + spelling(fn.Recv.List[0].Type) + ")." + function
					}
				}
				ast.Inspect(decl, func(n ast.Node) bool {
					sel, ok := n.(*ast.SelectorExpr)
					if !ok || sel.Sel.Name != "Exported" {
						return true
					}
					expr := spelling(sel)
					site := exportSelector{path, function, expr}
					if remaining[site] > 0 {
						remaining[site]--
					} else {
						line := f.PositionFor(sel.Sel.Pos(), false).Line
						problems = append(problems, fmt.Sprintf("%s:%d: %s: unclassified selector %s. Route access through canSee/canSeeField or classify it.", path, line, function, expr))
					}
					return true
				})
			}
		}
	}
	for _, entry := range inventory {
		site := entry.site
		if n := remaining[site]; n > 0 {
			problems = append(problems, fmt.Sprintf("%s: %s: stale classification for %s (%d unused)", site.file, site.function, site.expression, n))
			delete(remaining, site)
		}
	}
	return problems
}

func TestVisibility_ExportedSelectorsRejectDrift(t *testing.T) {
	const checker = `package check

func (*view) inspect() {
	_ = field.Exported
	_ = func() bool { return method.Exported }
	_ = "quoted.Exported" // comment.Exported
	_ = info{Exported: true}
}

var exposed = item.Exported
`
	const resolver = `//go:build linux

package resolve

func lookup() {
	_ = item.Exported
}
`
	inventory := []exportClassification{
		{exportSelector{"check/access.go", "(*view).inspect", "field.Exported"}, "public-API", "Copies field metadata."},
		{exportSelector{"check/access.go", "(*view).inspect", "method.Exported"}, "public-API", "Copies method metadata."},
		{exportSelector{"check/access.go", "<package scope>", "item.Exported"}, "public-API", "Copies item metadata."},
		{exportSelector{"resolve/access.go", "lookup", "item.Exported"}, "outside-module", "Checks an imported name."},
	}
	cases := []struct {
		name, file, old, replacement, want string
	}{
		{name: "classified"},
		{
			name:        "new read in closure",
			file:        "check/access.go",
			old:         "return method.Exported",
			replacement: "return method.Exported && extra.Exported",
			want:        "check/access.go:5: (*view).inspect: unclassified selector extra.Exported. Route access through canSee/canSeeField or classify it.",
		},
		{
			name:        "duplicate read in resolver",
			file:        "resolve/access.go",
			old:         "_ = item.Exported",
			replacement: "_ = item.Exported\n\t_ = item.Exported",
			want:        "resolve/access.go:7: lookup: unclassified selector item.Exported. Route access through canSee/canSeeField or classify it.",
		},
		{
			name:        "removed package selector",
			file:        "check/access.go",
			old:         "var exposed = item.Exported",
			replacement: "var exposed = false",
			want:        "check/access.go: <package scope>: stale classification for item.Exported (1 unused)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, dir := range []string{"check", "resolve"} {
				if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, file := range []struct{ name, src string }{
				{"check/access.go", checker},
				{"check/access_test.go", "package check\nvar ignored = fixture.Exported\n"},
				{"resolve/access.go", resolver},
			} {
				src := file.src
				if file.name == tc.file {
					src = strings.Replace(src, tc.old, tc.replacement, 1)
				}
				if err := os.WriteFile(filepath.Join(root, file.name), []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := strings.Join(exportSelectorProblems(t, os.DirFS(root), inventory), "\n"); got != tc.want {
				t.Errorf("selector problems:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}
