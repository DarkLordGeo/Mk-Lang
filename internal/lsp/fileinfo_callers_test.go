// Why: lexical requests must keep their answers without rescanning each item.
// What: regression tests for callers of the file index.
// How: pin observable results and inspect the lexical request bodies for
// calls to the scanners that would repeat work.

package lsp

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFileInfo_HotPathsAvoidRescans(t *testing.T) {
	for _, test := range []struct {
		file, fn string
		scans    []string
	}{
		{"semtok.go", "nameClasses", []string{"code", "items", "localDecl", "isParam", "matching"}},
		{"inlay.go", "inlayHints", []string{"code", "isDeclHead", "depthAt", "inBody", "itemOf"}},
		{"inlay.go", "typeHints", []string{"itemOf", "depthAt"}},
		{"completion.go", "scopeItems", []string{"code", "items", "itemOf", "localDecl"}},
		{"rename.go", "noLocalSpells", []string{"code", "items", "localDecl"}},
		{"decl.go", "localRefs", []string{"notLocalUse", "localDecl"}},
	} {
		t.Run(test.fn, func(t *testing.T) {
			fset := gotoken.NewFileSet()
			f, err := parser.ParseFile(fset, test.file, nil, parser.SkipObjectResolution)
			must(t, err)
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Name.Name != test.fn {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok {
						if id, ok := call.Fun.(*ast.Ident); ok && slices.Contains(test.scans, id.Name) {
							t.Errorf("%s: %s calls %s", fset.Position(id.Pos()), test.fn, id.Name)
						}
					}
					return true
				})
				return
			}
			t.Fatalf("%s not found in %s", test.fn, test.file)
		})
	}
}

func TestFileInfo_SemanticTokenBytes(t *testing.T) {
	for _, test := range []struct {
		name, text  string
		utf16, utf8 string
	}{
		{
			name: "nested scopes",
			text: `import u = util
impl I for C {
    export F(x: int) {
        f := fn(x: int) { _ = x }
        unsafe "é" { unsafe "inner" { y := u.Make[int](x) } }
    }
    G() { _ = x }
}
`,
			utf16: "[0,0,6,3,0,1,0,4,3,0,0,7,3,3,0,1,4,6,3,0,0,7,1,7,1,0,2,1,8,0,0,3,3,5,0,1,8,1,9,0,0,5,2,3,0,0,3,1,8,0,0,3,3,5,0,0,11,1,8,0," +
				"1,8,6,3,0,0,7,3,1,0,0,6,6,3,0,0,7,7,1,0,0,10,1,9,2,0,5,1,11,2,0,2,4,6,2,0,5,3,5,0,0,5,1,8,2,2,4,1,7,1,0,10,1,8,0]",
			utf8: "[0,0,6,3,0,1,0,4,3,0,0,7,3,3,0,1,4,6,3,0,0,7,1,7,1,0,2,1,8,0,0,3,3,5,0,1,8,1,9,0,0,5,2,3,0,0,3,1,8,0,0,3,3,5,0,0,11,1,8,0," +
				"1,8,6,3,0,0,7,4,1,0,0,7,6,3,0,0,7,7,1,0,0,10,1,9,2,0,5,1,11,2,0,2,4,6,2,0,5,3,5,0,0,5,1,8,2,2,4,1,7,1,0,10,1,8,0]",
		},
		{
			name: "incomplete text",
			text: `]
F[T: Plain](é: T) {
    unsafe "unfinished" { y := G[T](é
`,
			utf16: "[1,0,1,6,1,0,12,1,8,0,1,4,6,3,0,0,7,12,1,0,0,15,1,9,2,0,5,1,6,2,0,5,1,8,2]",
			utf8:  "[1,0,1,6,1,0,12,2,8,0,1,4,6,3,0,0,7,12,1,0,0,15,1,9,2,0,5,1,6,2,0,5,2,8,2]",
		},
	} {
		for _, enc := range []struct {
			name, bytes string
			utf8        bool
		}{{"UTF-16", test.utf16, false}, {"UTF-8", test.utf8, true}} {
			t.Run(test.name+"/"+enc.name, func(t *testing.T) {
				s := newServer(io.Discard, Options{})
				s.utf8.Store(enc.utf8)
				path := filepath.Join(t.TempDir(), "tokens.mk")
				d := s.docs.open(pathURI(path), path, 1, test.text)
				reply, err := s.semanticTokens(documentParams{TextDocument: textDocumentIdentifier{URI: d.uri}})
				if err != nil {
					t.Fatal(err)
				}
				got, marshalErr := json.Marshal(reply.(semanticTokens).Data)
				must(t, marshalErr)
				if string(got) != enc.bytes {
					t.Fatalf("token data\n got %s\nwant %s", got, enc.bytes)
				}
			})
		}
	}
}

func TestFileInfo_RequestSnapshot(t *testing.T) {
	s := newServer(io.Discard, Options{})
	path := filepath.Join(t.TempDir(), "version.mk")
	uri := pathURI(path)
	const diskText = "F(disk: int) {}\n"
	must(t, writeFile(path, diskText))
	old := s.docs.open(uri, path, 1, "F(old: int) {}\r\n")
	read := func() srcFile {
		t.Helper()
		f, err := s.fileForURI(uri)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	before := read()
	if old.info != nil {
		t.Fatal("reading tokens alone built the index")
	}
	next := s.docs.open(uri, path, 2, "F(newer: int) {}\n")
	after := read()
	s.docs.close(path)
	disk := read()
	for _, snap := range []struct {
		name string
		file srcFile
		doc  *document
	}{
		{"old", before, old},
		{"newer", after, next},
		{"disk", disk, nil},
	} {
		t.Run(snap.name, func(t *testing.T) {
			text := snap.file.text.s
			if want := "F(" + snap.name + ": int) {}\n"; text != want {
				t.Fatalf("snapshot text %q, want %q", text, want)
			}
			got := decodeTokens(s.semanticData(snap.file))[[2]int{0, 2}]
			if want := [3]int{len(snap.name), int(classParameter), 0}; got != want {
				t.Errorf("parameter token = %v, want %v", got, want)
			}
			if snap.doc == nil {
				return
			}
			info := snap.doc.info
			if info == nil {
				t.Fatal("request did not use its open document's index")
			}
			off := strings.Index(text, snap.name)
			k := tokenIndex(info.ct, off)
			if k < 0 || word(text, info.ct, k) != snap.name || !slices.Equal(info.ct, code(snap.file.toks)) {
				t.Fatal("request's text, tokens and index do not describe the same snapshot")
			}
			s.semanticData(snap.file)
			if snap.doc.info != info {
				t.Fatal("a second request did not reuse the snapshot's index")
			}
		})
	}
}

func TestFileInfo_InlayItemBounds(t *testing.T) {
	const text = `]
Pass(value: int): int { return value }
interface I {
    F(v: int)
}
impl I for Thing {
    F(v: int) {
        if true {
            x := 1
            Pass(2)
        }
        y := "open"
        z := (
`
	s := newServer(io.Discard, Options{})
	path := filepath.Join(t.TempDir(), "hints.mk")
	uri := pathURI(path)
	s.docs.open(uri, path, 1, text)
	l := newLines(text)
	req := inlayHintParams{TextDocument: textDocumentIdentifier{URI: uri}, Range: Range{End: l.endPos(false)}}
	reply, err := s.inlayHints(req)
	if err != nil {
		t.Fatal(err)
	}
	want := []inlayHint{
		{Position: l.pos(strings.Index(text, "Pass(2)")+5, false), Label: "value:", Kind: inlayParameter, PaddingRight: true},
		{Position: l.pos(strings.Index(text, "x :=")+1, false), Label: ": int", Kind: inlayType},
		{Position: l.pos(strings.Index(text, "y :=")+1, false), Label: ": str", Kind: inlayType},
	}
	if got := reply.([]inlayHint); !slices.Equal(got, want) {
		t.Errorf("hints = %+v, want %+v", got, want)
	}
}

func TestFileInfo_OrderedScopeItems(t *testing.T) {
	const text = `impl I for C {
    F[S, T: Plain](z: T) {
        beta := 1
        for a in xs { _ = a }
        if yes {
            alpha := 2
            _ = alpha
        }
        _ = beta
    }
}
`
	s := newServer(io.Discard, Options{})
	path := filepath.Join(t.TempDir(), "scope.mk")
	s.docs.open(pathURI(path), path, 1, text)
	f, err := s.fileForURI(pathURI(path))
	if err != nil {
		t.Fatal(err)
	}
	r := s.rootOfPath(path)
	for _, test := range []struct {
		prefix string
		want   []string
	}{
		{"alpha", []string{"T", "z", "beta"}},
		{"alpha :=", []string{"T", "z", "beta", "alpha"}},
		{"_ = alpha", []string{"T", "z", "beta", "alpha"}},
		{"_ = beta", []string{"T", "z", "beta"}},
	} {
		t.Run(test.prefix, func(t *testing.T) {
			off := strings.Index(text, test.prefix) + len(test.prefix)
			var got []string
			for _, item := range s.scopeItems(r, f, off).Items {
				if item.Detail == "local" {
					got = append(got, item.Label)
				}
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("locals at %q = %v, want %v", test.prefix, got, test.want)
			}
		})
	}
}

func TestFileInfo_NoLocalSpells(t *testing.T) {
	s := newServer(io.Discard, Options{})
	dir := t.TempDir()
	must(t, writeFile(filepath.Join(dir, "pkg.mk"), fixtureManifest))
	first, second := filepath.Join(dir, "a.mk"), filepath.Join(dir, "z.mk")
	const uses = "F() { Call(x: x) }\n"
	must(t, writeFile(first, uses))
	must(t, writeFile(second, "G() { for x in xs { _ = x } }\n"))
	r := s.rootOfPath(first)
	check := func(want string) {
		t.Helper()
		got := ""
		if err := s.noLocalSpells(r, "x"); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("collision error = %q, want %q", got, want)
		}
	}
	check("cannot rename x: a local in z.mk spells the same name")
	s.docs.open(pathURI(first), first, 1, "H(x: int) {}\n")
	check("cannot rename x: a local in a.mk spells the same name")
	s.docs.open(pathURI(first), first, 2, uses)
	s.docs.open(pathURI(second), second, 1, uses)
	check("")
}

func TestFileInfo_LocalReferences(t *testing.T) {
	const text = `G(v: int) {}
impl I for C {
    F(x: int) {
        _ = P(x: x) + p.x + 0..x
        for x in xs { _ = x }
        for x in ys { _ = x }
        _ = x
    }
}
`
	ct := code(scan(text))
	for _, test := range []struct {
		decl string
		want []Position
	}{
		{"x: int", []Position{{2, 6}, {3, 17}, {3, 31}, {6, 12}}},
		{"x in xs", []Position{{4, 12}, {4, 26}}},
		{"x in ys", []Position{{5, 12}, {5, 26}}},
	} {
		t.Run(test.decl, func(t *testing.T) {
			d := tokenIndex(ct, strings.Index(text, test.decl))
			a, b := itemOf(text, ct, d)
			l := newLines(text)
			var got []Position
			for _, k := range localRefs(text, ct, a, b, d) {
				got = append(got, l.pos(ct[k].Start, false))
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("references = %v, want %v", got, test.want)
			}
		})
	}
}
