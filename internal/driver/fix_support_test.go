// Why: the fix loop and verifier must agree on which edits they can try
// and whether a trial made progress.
//
// What: tests for report comparison, editable paths, overlap filtering,
// and the overlay's edit and rollback behavior.
//
// How: use small reports and source maps with in-memory file reads, then
// check the exact candidate order and the text seen by each recheck.

package driver

import (
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
)

func TestFixProgress_RejectsNewInternalErrors(t *testing.T) {
	report := func(phase diag.Phase, codes ...diag.Code) diag.Report {
		r := diag.Report{Phase: phase, HasPhase: len(codes) > 0}
		for _, code := range codes {
			r.Diags = append(r.Diags, diag.Emitted{Diag: &diag.Diagnostic{Code: code}})
		}
		return r
	}
	parse := report(diag.PhaseParse, diag.E0101, diag.E0101)
	types := report(diag.PhaseTypes, diag.E0301, diag.E0301)
	oneICE := report(diag.PhaseParse, diag.E0000, diag.E0101, diag.E0101)
	twoICEs := report(diag.PhaseTypes, diag.E0000, diag.E0000, diag.E0301)
	for _, tc := range []struct {
		name          string
		before, after diag.Report
		want          bool
	}{
		{"clean", parse, diag.Report{}, true},
		{"later phase", parse, types, true},
		{"earlier phase", types, report(diag.PhaseParse, diag.E0101), false},
		{"fewer diagnostics", parse, report(diag.PhaseParse, diag.E0101), true},
		{"unchanged", parse, parse, false},
		{"first internal error", parse, report(diag.PhaseTypes, diag.E0000, diag.E0301), false},
		{"more internal errors", oneICE, twoICEs, false},
		{"same internal count", oneICE, report(diag.PhaseParse, diag.E0000, diag.E0101), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := better(tc.after, tc.before); got != tc.want {
				t.Errorf("better = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestFixPath_RestrictsEditsToReadSubject(t *testing.T) {
	pkgDir, stdDir := t.TempDir(), t.TempDir()
	pkg := &Session{root: rootInfo{dir: pkgDir, prefix: "project/"}}
	std := &Session{cfg: Config{StdDir: stdDir, StdTests: "std.hash"}}
	embedded := &Session{cfg: Config{StdTests: "std.hash"}}
	for _, tc := range []struct {
		name    string
		s       *Session
		srcPath string
		read    string
		want    string
	}{
		{"package read", pkg, "project/app/main.mk", filepath.Join(pkgDir, "app", "main.mk"), filepath.Join(pkgDir, "app", "main.mk")},
		{"package unread", pkg, "project/app/unread.mk", "", ""},
		{"outside package prefix", pkg, "elsewhere/main.mk", filepath.Join(pkgDir, "elsewhere", "main.mk"), ""},
		{"no source file", pkg, "", "", ""},
		{"selected std", std, "std/hash/hash.mk", filepath.Join(stdDir, "hash", "hash.mk"), filepath.Join(stdDir, "hash", "hash.mk")},
		{"unselected std", std, "std/text/text.mk", filepath.Join(stdDir, "text", "text.mk"), ""},
		{"selected std unread", std, "std/hash/unread.mk", "", ""},
		{"non-std path in std session", std, "hash/hash.mk", filepath.Join(stdDir, "hash", "hash.mk"), ""},
		{"embedded std", embedded, "std/hash/hash.mk", filepath.Join(stdDir, "hash", "hash.mk"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sm := source.NewSourceMap()
			id := source.NoFile
			if tc.srcPath != "" {
				id = sm.Add(tc.srcPath, nil).ID
			}
			ov := &overlay{files: map[string]string{}, base: func(string) ([]byte, error) { return nil, nil }}
			if tc.read != "" {
				if _, err := ov.read(tc.read); err != nil {
					t.Fatal(err)
				}
			}
			if got := tc.s.osPath(sm, id, ov); got != tc.want {
				t.Errorf("osPath = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFixEdits_KeepFirstNonOverlappingCandidates(t *testing.T) {
	edit := func(start, end uint32) diag.Edit {
		return diag.Edit{Span: source.Span{Start: start, End: end}}
	}
	a, b := filepath.Join("app", "a.mk"), filepath.Join("app", "b.mk")
	cs := []fixCand{
		{path: a, edits: []diag.Edit{edit(2, 5)}, applied: AppliedFix{Code: diag.E0102, At: "app/a.mk:1:3", Why: "first"}},
		{path: a, edits: []diag.Edit{edit(9, 10), edit(4, 6)}, applied: AppliedFix{Why: "overlapping group"}},
		{path: a, edits: []diag.Edit{edit(2, 2)}, applied: AppliedFix{Why: "same-start insertion"}},
		{path: a, edits: []diag.Edit{edit(5, 7)}, applied: AppliedFix{Why: "adjacent"}},
		{path: a, edits: []diag.Edit{edit(9, 10)}, applied: AppliedFix{Why: "unreserved"}},
		{path: b, edits: []diag.Edit{edit(2, 5)}, applied: AppliedFix{Why: "other file"}},
	}
	want := []fixCand{cs[0], cs[3], cs[4], cs[5]}
	got := nonOverlapping(cs)
	if !slices.EqualFunc(got, want, func(a, b fixCand) bool {
		return a.path == b.path && a.applied == b.applied && slices.Equal(a.edits, b.edits)
	}) {
		t.Errorf("nonOverlapping = %+v, want %+v", got, want)
	}
}

func TestFixOverlay_RestoresNormalizedText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.mk")
	missing := filepath.Join(filepath.Dir(path), "missing.mk")
	const raw = "one\r\nsecond\r\nlast\r\n"
	const normalized = "one\nsecond\nlast\n"
	ov := &overlay{files: map[string]string{}, base: func(p string) ([]byte, error) {
		if p != path {
			return nil, fs.ErrNotExist
		}
		return []byte(raw), nil
	}}
	if _, err := ov.read(missing); err != fs.ErrNotExist || ov.wasRead(missing) {
		t.Fatalf("missing file read: error %v, recorded %t", err, ov.wasRead(missing))
	}
	assertRead := func(want string) {
		t.Helper()
		got, err := ov.read(path)
		if err != nil || string(got) != want || !ov.wasRead(path) {
			t.Fatalf("read = %q, %v, recorded %t, want %q", got, err, ov.wasRead(path), want)
		}
	}
	assertRead(raw)
	assertRead(normalized)
	saved := ov.snapshot()
	ov.apply([]fixCand{{path: path, edits: []diag.Edit{
		{Span: source.Span{Start: 4, End: 10}, Text: "two"},
		{Span: source.Span{Start: 11, End: 15}, Text: "the last"},
		{Span: source.Span{Start: 100, End: 101}, Text: "out of bounds"},
		{Span: source.Span{Start: 3, End: 1}, Text: "reversed"},
	}}})
	assertRead("one\ntwo\nthe last\n")
	ov.restore(saved)
	assertRead(normalized)
}
