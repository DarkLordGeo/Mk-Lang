// Why: the directory of unpacked dependency trees holds the dependencies'
// own files, and a file of theirs named "<x>.sum" is no sidecar.
// What: TestCDepsDirFilesAreUnits.
// How: a file and a file named like its sidecar in Dir("cdeps") are counted
// by Stats as two units, not one entry and its sidecar.

package cache

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCDepsDirFilesAreUnits: "a" and "a.sum" under cdeps are two units.
func TestCDepsDirFilesAreUnits(t *testing.T) {
	t.Parallel()
	s := openTest(t, Options{})
	d, err := s.Dir("cdeps")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "a.sum"} {
		if err := os.WriteFile(filepath.Join(d, n), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if n := st.Entries["cdeps"]; n != 2 {
		t.Errorf("cdeps holds %d units, want 2", n)
	}
}
