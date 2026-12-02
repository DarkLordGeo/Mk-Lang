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
	"testing/fstest"
)

type exportSelector struct {
	file, function, expression string
}

type exportClassification struct {
	site             exportSelector
	category, reason string
}

func TestVisibility_ExportedSelectors(t *testing.T) {
	inventory := []exportClassification{
		{exportSelector{"check/bounds.go", "(*Checker).fieldsSatisfy", "f.Exported"}, "public-API", "Fields[B] constrains exported struct fields regardless of the caller."},
		{exportSelector{"check/cfnptr.go", "(*Checker).cFnFieldsField", "f.Exported"}, "outside-module", "Checks the C binding's exported fields for function pointers after excluding the binding itself."},
		{exportSelector{"check/cform.go", "(*CForms).Type", "it.Exported"}, "public-API", "C form requires an exported struct, even in its declaring module."},
		{exportSelector{"check/decl.go", "(*Module).declInterface", "it.Exported"}, "public-API", "Interface signatures inherit the interface's export bit."},
		{exportSelector{"check/destructure.go", "(*unit).recordPat", "f.Exported"}, "public-API", "Copies field metadata after structPat checks access."},
		{exportSelector{"check/errfmt.go", "(*Module).keepErrorFormat", "sig.Exported"}, "public-API", "Writes the export bit onto the synthesized signature."},
		{exportSelector{"check/errfmt.go", "(*Module).keepErrorFormat", "meth.Exported"}, "public-API", "Supplies the synthesized method's export bit to its signature."},
		{exportSelector{"check/exports.go", "(*Module).exportChecks", "it.Exported"}, "public-API", "Applies exported-signature and kind rules only to exported declarations."},
		{exportSelector{"check/exports.go", "(*Module).privateNames", "p.Exported"}, "public-API", "Rejects exposing a private type in a public signature even when the signature can name it locally."},
		{exportSelector{"check/exports.go", "(*Module).exportedKind", "f.Exported"}, "public-API", "Computes the public kind from exposed fields with the atomic-field rule."},
		{exportSelector{"check/expr_member.go", "(*unit).fieldUse", "f.Exported"}, "public-API", "Chooses the public or private field read set. The access check below uses canSeeField."},
		{exportSelector{"check/fieldflows.go", "(*Checker).perFieldFlows", "f.Exported"}, "outside-module", "A result clause applies field module privacy and checks sealing separately, without item package visibility."},
		{exportSelector{"check/fields.go", "(*unit).visibleFields", "f.Exported"}, "outside-module", "A fields loop projects exported fields except in a non-generic body in the declaring module."},
		{exportSelector{"check/flows.go", "(*preds).visible", "f.Exported"}, "public-API", "Automatic flow inference compares public and full field sets and can probe one extra field."},
		{exportSelector{"check/flows.go", "(*Checker).signatureFlows", "sig.Exported"}, "public-API", "Selects public-only flow inference for exported signatures."},
		{exportSelector{"check/flows.go", "(*Checker).automaticSources", "sig.Exported"}, "public-API", "Tests whether private fields would change the inferred public result sources."},
		{exportSelector{"check/flows.go", "(*Checker).privateFieldChanging", "f.Exported"}, "public-API", "Finds hidden fields that can change the inferred public contract."},
		{exportSelector{"check/format.go", "(*unit).formatFields", "f.Exported"}, "public-API", "Formatting projects only exported struct fields, matching Fields[B] even in the declaring module."},
		{exportSelector{"check/freebound.go", "(*unit).freeIface", "it.Exported"}, "public-API", "Recognizes the exported std.core.Free protocol, not a caller's access to a name."},
		{exportSelector{"check/fromfix.go", "(*Checker).fromClauseFix", "fn.sig.Exported"}, "public-API", "A fix to a public flow clause can affect callers and is not locally proven."},
		{exportSelector{"check/fromfix.go", "(*Checker).recordFieldClause", "j.sig.Exported"}, "public-API", "Preserves whether a proposed flow clause can affect callers."},
		{exportSelector{"check/members.go", "(*Module).memberPass", "f.Exported"}, "public-API", "Copies struct-field metadata into the member index."},
		{exportSelector{"check/members.go", "(*Module).memberPass", "it.Exported"}, "public-API", "Copies the enum's export bit into its variant index entries."},
		{exportSelector{"check/members.go", "(*Module).memberPass", "f.Exported"}, "public-API", "Copies error-payload field metadata into the member index."},
		{exportSelector{"check/members.go", "(*Module).placeMethod", "it.Exported"}, "public-API", "Copies method metadata into the member index without a caller."},
		{exportSelector{"check/open.go", "(*Module).openScanOf", "it.Exported"}, "public-API", "Only exported aliases promise openness to importers and contribute to the API hash."},
		{exportSelector{"check/privateflows.go", "(*Module).isEligiblePrivateFlow", "j.sig.Exported"}, "public-API", "An exported signature's flows must not depend on its body."},
		{exportSelector{"check/privateflows.go", "(*Module).isEligiblePrivateFlow", "j.it.Exported"}, "public-API", "An exported declaration is ineligible for body-derived flow inference."},
		{exportSelector{"check/sig.go", "(*Module).declSig", "it.Exported"}, "public-API", "Copies the declaration's export bit into the signature."},
		{exportSelector{"check/sig.go", "(*Module).declSig", "it.Exported"}, "public-API", "Checks the C ABI boundary of a defined public extern in a library."},
		{exportSelector{"check/sig.go", "(*Module).mainRules", "it.Exported"}, "public-API", "The entry-point signature must be exported even in its declaring module."},
		{exportSelector{"check/stage4.go", "exportedOnly", "f.Exported"}, "outside-module", "Projects the export metadata already collected for a generator viewing another module's fields."},
		{exportSelector{"check/stage4.go", "(*GenView).fromDecl", "it.Exported"}, "public-API", "Copies the item's export bit into the generator declaration view."},
		{exportSelector{"check/stage4.go", "(*GenView).fromDecl", "f.Exported"}, "public-API", "Copies the declared export bit into the generator field view."},
		{exportSelector{"check/stage4.go", "(*GenView).fromDecl", "gv.Fields[i].Exported"}, "public-API", "Writes the visible-variant field flag after constructing the generator field view."},
		{exportSelector{"check/stage4.go", "(*GenView).fromAST", "it.Exported"}, "public-API", "Copies the item's export bit into the generator view of its syntax."},
		{exportSelector{"check/stage4_funcs.go", "(*GenView).Func", "sig.Exported"}, "public-API", "Writes the export bit into the signature returned to the generator."},
		{exportSelector{"check/stage4_funcs.go", "(*GenView).Func", "it.Exported"}, "public-API", "Copies declaration metadata rather than deciding access in the generator view."},
		{exportSelector{"check/typeexpr.go", "(*tctx).fnType", "x.item.Exported"}, "public-API", "The enclosing item's export bit selects the function type's flow contract."},
		{exportSelector{"check/visible.go", "(*Checker).canSee", "it.Exported"}, "canSee", "This is the item visibility predicate's module-privacy check."},
		{exportSelector{"check/visible.go", "(*Checker).canSeeField", "f.Exported"}, "canSee", "This is the field visibility predicate's module-privacy check."},
		{exportSelector{"resolve/expr.go", "(*walker).member", "it.Exported"}, "outside-module", "Module-qualified lookup enforces the import boundary during name resolution, before checking."},
		{exportSelector{"resolve/expr.go", "(*walker).memberMiss", "it.Exported"}, "outside-module", "Name resolution suggests only exported spellings for a foreign module."},
		{exportSelector{"resolve/session.go", "(*Session).buildPrelude", "s.cfg.Items.Get(id).Exported"}, "public-API", "The prelude scope contains only its configured exported names and has no caller."},
	}
	for _, problem := range exportSelectorProblems(t, os.DirFS(".."), inventory) {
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

func TestVisibility_ExportedSelectorUses(t *testing.T) {
	const path = "check/errfmt.go"
	const function = "(*Module).keepErrorFormat"
	const assignment = "sig.Item, sig.Name, sig.Span, sig.Exported = meth.ID, meth.Name, meth.Span, meth.Exported"
	inventory := []exportClassification{
		{exportSelector{path, function, "sig.Exported"}, "public-API", "Writes the export bit onto the synthesized signature."},
		{exportSelector{path, function, "meth.Exported"}, "public-API", "Supplies the synthesized method's export bit to its signature."},
	}
	cases := []struct {
		name, body               string
		line                     int
		selector, oldUse, newUse string
	}{
		{name: "classified", body: assignment},
		{
			name: "write becomes guard read",
			body: "sig.Item, sig.Name, sig.Span = meth.ID, meth.Name, meth.Span\n\tif sig.Exported { _ = meth.Exported }",
			line: 5, selector: "sig.Exported", oldUse: "write", newUse: "read",
		},
		{
			name: "read becomes write",
			body: "sig.Exported = true\n\tmeth.Exported = true",
			line: 5, selector: "meth.Exported", oldUse: "read", newUse: "write",
		},
		{name: "parenthesized write", body: "((sig.Exported)) = meth.Exported"},
		{
			name: "index within assignment target is read",
			body: "flags[(sig.Exported)] = meth.Exported",
			line: 4, selector: "sig.Exported", oldUse: "write", newUse: "read",
		},
		{
			name: "receiver within assignment target is read",
			body: "sig.Exported.Flag = meth.Exported",
			line: 4, selector: "sig.Exported", oldUse: "write", newUse: "read",
		},
		{
			name: "compound assignment adds a read",
			body: "(sig.Exported) += meth.Exported",
			line: 4, selector: "sig.Exported", oldUse: "write", newUse: "read/write",
		},
		{
			name: "increment adds a read",
			body: "sig.Exported++\n\t_ = meth.Exported",
			line: 4, selector: "sig.Exported", oldUse: "write", newUse: "read/write",
		},
		{name: "range key write", body: "for (sig.Exported) = range flags { _ = meth.Exported }"},
		{name: "range value write", body: "for _, sig.Exported = range flags { _ = meth.Exported }"},
		{
			name: "range expression is read",
			body: "for range sig.Exported { _ = meth.Exported }",
			line: 4, selector: "sig.Exported", oldUse: "write", newUse: "read",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fstest.MapFS{
				path:      {Data: []byte("package check\n\nfunc (*Module) keepErrorFormat() {\n\t" + tc.body + "\n}\n")},
				"resolve": {Mode: fs.ModeDir},
			}
			var want string
			if tc.selector != "" {
				want = fmt.Sprintf("%s:%d: %s: unclassified selector %s (%s). Route access through canSee/canSeeField or classify it.\n"+
					"%s: %s: stale classification for %s (%s, 1 unused)",
					path, tc.line, function, tc.selector, tc.newUse, path, function, tc.selector, tc.oldUse)
			}
			if got := strings.Join(exportSelectorProblems(t, root, inventory), "\n"); got != want {
				t.Errorf("selector problems:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
