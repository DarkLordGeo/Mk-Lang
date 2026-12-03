// Why: a warm build must leave matching, in-use artifacts alone.
// What: workspace rebuilds with Windows output handles that deny replacement.
// How: lock an executable or PDB for reading without sharing write or delete,
// then repeat the same build and check that it uses the whole-build cache.

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWorkspace_WarmLockedOutput(t *testing.T) {
	ws := writeFiles(t, map[string]string{
		"pkg.mk":    "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk":  "const Package = pkg.Package(\n    name: \"a\",\n    bins: [pkg.Bin(name: \"a\", root: \".\")],\n)\n",
		"b/pkg.mk":  "const Package = pkg.Package(\n    name: \"b\",\n    bins: [pkg.Bin(name: \"b\", root: \".\")],\n)\n",
		"a/main.mk": "export Main(sys: &System): int {\n    return 0\n}\n",
		"b/main.mk": "export Main(sys: &System): int {\n    return 0\n}\n",
	})
	for _, output := range []string{"a.exe", "a.pdb"} {
		t.Run(output, func(t *testing.T) {
			t.Chdir(t.TempDir())
			flags := []string{"build", "--target=x86_64-windows", "-j", "8", ws + "/..."}
			if output == "a.pdb" {
				flags = append(flags, "--release", "--symbols")
			}
			if st, out, errOut := mk(flags...); st != 0 {
				t.Fatalf("prime build: %d, stdout %q, stderr %q", st, out, errOut)
			}
			path, err := filepath.Abs(output)
			if err != nil {
				t.Fatal(err)
			}
			name, err := syscall.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatalf("lock %s for reading: %v", path, err)
			}
			defer syscall.CloseHandle(handle)
			st, out, errOut := mk(append(flags, "--timings")...)
			if st != 0 || out != "" || strings.Count(errOut, "cache ") != 2 {
				t.Fatalf("want two warm cache hits with %s locked: %d, stdout %q, stderr %q", output, st, out, errOut)
			}
		})
	}
}
