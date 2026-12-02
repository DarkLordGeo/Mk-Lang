// Why: tests/programs/consumeinline is the run test of consumes through leaf
// inlining and cleanup; like every .mk file of the repository, each of its
// files opens with a comment that says why it exists, what it holds and how
// it works, and a file that loses that header must fail a test.
//
// What: TestConsumeInlineHeaders, over every .mk file of the package
// (pkg.mk, main.mk, parts/parts.mk).
//
// How: it reads each file's leading run of // comment lines and requires a
// line starting "Why:", then "What:", then "How:", in that order, and no
// file left out of the walk.

package lower

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestConsumeInlineHeaders checks the Why/What/How header of each .mk file
// of tests/programs/consumeinline.
func TestConsumeInlineHeaders(t *testing.T) {
	root := filepath.Join("..", "..", "tests", "programs", "consumeinline")
	var got []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".mk" {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		got = append(got, filepath.ToSlash(rel))
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if msg := mkHeaderFault(string(src)); msg != "" {
			t.Errorf("%s: %s", filepath.ToSlash(rel), msg)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	want := []string{"main.mk", "parts/parts.mk", "pkg.mk"}
	if !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// TestMkHeaderFault checks the header reader on the shapes it must reject
// and accept.
func TestMkHeaderFault(t *testing.T) {
	cases := []struct {
		src string
		ok  bool
	}{
		{"// Why: a.\n// What: b.\n// How: c.\nconst X = 1\n", true},
		{"// Why: a\n// more.\n//\n// What: b.\n//\n// How: c.\n\nconst X = 1\n", true},
		{"// A run test.\nconst X = 1\n", false},
		{"// Why: a.\n// How: c.\nconst X = 1\n", false},
		{"// What: b.\n// Why: a.\n// How: c.\n", false},
		{"// Why: a.\n// What: b.\nconst X = 1\n// How: c.\n", false},
		{"const X = 1\n", false},
		{"", false},
	}
	for _, c := range cases {
		if got := mkHeaderFault(c.src) == ""; got != c.ok {
			t.Errorf("mkHeaderFault(%q) ok = %v, want %v", c.src, got, c.ok)
		}
	}
}

// mkHeaderFault says what is wrong with src's leading comment as a
// Why/What/How header, or "" when it is one.
func mkHeaderFault(src string) string {
	labels := []string{"Why:", "What:", "How:"}
	next := 0
	for _, line := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		text, ok := strings.CutPrefix(line, "//")
		if !ok {
			break
		}
		text = strings.TrimSpace(text)
		if next < len(labels) && strings.HasPrefix(text, labels[next]) {
			next++
			continue
		}
		for _, l := range labels {
			if strings.HasPrefix(text, l) {
				return "header label " + l + " out of order"
			}
		}
	}
	if next < len(labels) {
		return "leading comment lacks " + labels[next]
	}
	return ""
}
