// Why: fastDiskMatchesCompiled decides whether a fast-build snapshot may be
// recorded; it must accept a file whose disk bytes only differ from the
// compiled text by normalization, and reject one edited during the build.
//
// What: TestFastDiskMatchesCompiled.
//
// How: a table of disk bytes against compiled texts, the compiled side given
// as the File.Hash of that text, each run once with the bytes in hand and once
// from a stat hint's hash (the file read again), plus a hint whose hash no
// longer matches the file and a file that is gone. The table's disk bytes,
// added to a SourceMap, pin the hash the helper computes to File.Hash.

package driver

import (
	"os"
	"path/filepath"
	"testing"

	"mk/internal/source"
)

func TestFastDiskMatchesCompiled(t *testing.T) {
	const bom = "\xef\xbb\xbf"
	cases := []struct {
		name, disk, compiled string
		want                 bool
	}{
		{"lf", "a\nb\n", "a\nb\n", true},
		{"crlf", "a\r\nb\r\n", "a\nb\n", true},
		{"bom", bom + "a\nb\n", "a\nb\n", true},
		{"bom_crlf", bom + "a\r\nb\r\n", "a\nb\n", true},
		{"empty", "", "", true},
		{"bom_only", bom, "", true},
		{"lone_cr_kept", "a\rb\r\n", "a\rb\n", true},
		{"cr_cr_lf_once", "a\r\r\nb", "a\r\nb", true},
		{"cr_cr_lf_not_twice", "a\r\r\nb", "a\nb", false},
		{"lf_edited", "a\nc\n", "a\nb\n", false},
		{"crlf_edited", "a\r\nc\r\n", "a\nb\n", false},
		{"bom_crlf_edited", bom + "a\r\nc\r\n", "a\nb\n", false},
		{"bom_not_at_start", "a" + bom + "\n", "a\n", false},
		{"crlf_vs_lone_cr", "a\r\nb", "a\rb", false},
	}
	textHash := func(text string) source.Hash { return source.HashString(fileReadDomain, text) }
	dir := t.TempDir()
	sm := source.NewSourceMap()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if f := sm.Add(c.name+".mk", []byte(c.disk)); f.Hash != textHash(source.Normalize([]byte(c.disk))) {
				t.Fatal("File.Hash is not the fileReadDomain hash of the normalized text")
			}
			p := filepath.Join(dir, c.name+".mk")
			if err := os.WriteFile(p, []byte(c.disk), 0o644); err != nil {
				t.Fatal(err)
			}
			h := source.HashBytes(fastBuildFileDom, []byte(c.disk))
			want := textHash(c.compiled)
			if got := fastDiskMatchesCompiled(p, h, []byte(c.disk), true, want); got != c.want {
				t.Errorf("with bytes: got %v, want %v", got, c.want)
			}
			if got := fastDiskMatchesCompiled(p, h, nil, false, want); got != c.want {
				t.Errorf("from hint: got %v, want %v", got, c.want)
			}
		})
	}

	// A hint recorded for bytes that were since rewritten fails, even when the
	// new bytes would normalize to the compiled text.
	p := filepath.Join(dir, "rewritten.mk")
	if err := os.WriteFile(p, []byte("a\r\nb\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := source.HashBytes(fastBuildFileDom, []byte(bom+"a\r\nb\r\n"))
	if fastDiskMatchesCompiled(p, stale, nil, false, textHash("a\nb\n")) {
		t.Error("stale hint hash accepted")
	}
	// A file gone since its hint fails, even an LF file whose raw bytes are
	// its text.
	gone := filepath.Join(dir, "gone.mk")
	if fastDiskMatchesCompiled(gone, source.HashBytes(fastBuildFileDom, []byte("a\n")), nil, false, textHash("a\n")) {
		t.Error("missing file accepted")
	}
}
