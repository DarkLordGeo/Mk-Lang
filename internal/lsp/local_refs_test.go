// Why: local references should not analyze items outside the selected scope.
// What: reference locations and a bound on temporary item analysis.
// How: vary the siblings around a small item and check the warm request path.

package lsp

import (
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestFileInfo_LocalReferencesBounded(t *testing.T) {
	const selected = "F(p: int) { _ = p }\n"
	siblings := strings.Repeat("G() {}\n", 4096)
	for _, tt := range []struct{ name, text string }{
		{"alone", selected},
		{"trailing siblings", selected + siblings},
		{"leading siblings", siblings + selected},
		{"method between siblings", siblings + "impl I for T {\n" + selected + "M(p: int) { _ = p }\n}\n" + siblings},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ct := code(scan(tt.text))
			d := tokenIndex(ct, strings.Index(tt.text, "p:"))
			a, b := itemOf(tt.text, ct, d)
			u := tokenIndex(ct, strings.Index(tt.text, "_ = p")+4)
			want := []int{d, u}
			if d < 0 || u < 0 || b-a+1 != 11 {
				t.Fatalf("fixture must select an eleven-token item with two references: bounds [%d,%d], references %v", a, b, want)
			}
			// The budget allows for incidental allocations, but not bracket
			// tables for thousands of tokens. Measure only the fallback.
			const requests, bytesPerRequest = 16, 32 << 10
			var before, after runtime.MemStats
			var got []int
			runtime.ReadMemStats(&before)
			for range requests {
				got = localRefs(tt.text, ct, a, b, d)
			}
			runtime.ReadMemStats(&after)
			if !slices.Equal(got, want) {
				t.Errorf("references = %v, want %v", got, want)
			}
			if allocated := (after.TotalAlloc - before.TotalAlloc) / requests; allocated > bytesPerRequest {
				t.Errorf("allocated %d bytes per request for %d selected tokens in %d file tokens, budget %d", allocated, b-a+1, len(ct), bytesPerRequest)
			}
		})
	}
}

func TestFileInfo_LocalReferencesBoundaryContext(t *testing.T) {
	for _, text := range []string{"var\np = p\n", "for x,\np + p\n"} {
		t.Run(text[:strings.IndexByte(text, '\n')], func(t *testing.T) {
			ct := code(scan(text))
			d := tokenIndex(ct, strings.IndexByte(text, 'p'))
			u := tokenIndex(ct, strings.LastIndexByte(text, 'p'))
			a, b := itemOf(text, ct, d)
			if a != d || u != b {
				t.Fatalf("expected p at both item boundaries, got [%d,%d] for [%d,%d]", d, u, a, b)
			}
			if got, want := localRefs(text, ct, a, b, d), []int{d, u}; !slices.Equal(got, want) {
				t.Errorf("references = %v, want %v", got, want)
			}
		})
	}
}

func TestFileInfo_WarmLocalReferences(t *testing.T) {
	text := "F(p: int) { _ = p }\n" + strings.Repeat("G() {}\n", 4096)
	s := newServer(io.Discard, Options{})
	path := filepath.Join(t.TempDir(), "references.mk")
	uri := pathURI(path)
	d := s.docs.open(uri, path, 1, text)
	info := d.fileInfo()
	req := referenceParams{textDocumentPositionParams: textDocumentPositionParams{
		TextDocument: textDocumentIdentifier{URI: uri}, Position: Position{0, 2},
	}}
	req.Context.IncludeDeclaration = true
	want := []Location{
		{URI: uri, Range: Range{Start: Position{0, 2}, End: Position{0, 3}}},
		{URI: uri, Range: Range{Start: Position{0, 16}, End: Position{0, 17}}},
	}
	for i := range 2 {
		reply, err := s.references(req)
		if err != nil {
			t.Fatal(err)
		}
		if got := reply.([]Location); !slices.Equal(got, want) {
			t.Fatalf("request %d: references = %+v, want %+v", i+1, got, want)
		}
		if d.info != info {
			t.Fatalf("request %d replaced the snapshot index", i+1)
		}
	}
}
