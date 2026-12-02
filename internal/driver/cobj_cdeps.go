// Why: Clang reads a fetched dependency's headers and C sources from disk,
// so its archive is unpacked into the cache, where the store's collection
// and mk cache clean must reach it and a tree that lost, gained or changed a
// file must never be read as the dependency.
// What: depCDir, the dependency's C directory, and markCDep.
// How: a dependency read in place (a path, vendored or cached tree) is its
// own directory. A fetched one in memory is unpacked under the store's
// cache.CDepsDir, named by its identity and its tree hash, so the cimport
// key's search paths stay the same between sessions. Every use hashes the
// directory (dirTreeHash) and compares the archive's hash: GC evicts the
// files of a Dir one by one, so a match is the only proof the tree is whole.
// A tree that differs is unpacked again beside it and swapped in; when the
// swap loses to a reader holding the old tree, this build reads the fresh
// copy where it was unpacked.

package driver

import (
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"

	"mk/internal/cache"
	"mk/internal/diag"
	"mk/internal/source"
)

// depCDir is the directory on disk Clang reads a dependency's headers and
// C sources from: a path or vendored dependency's own, and for a fetched
// one its archive unpacked under the store (cache.CDepsDir), named by its
// identity and its tree hash (a source identity holds every minor
// version), checked against the archive on every use.
func (s *Session) depCDir(dp *depPkg) (string, *diag.Diagnostic) {
	if dp.osDir != "" {
		return dp.osDir, nil
	}
	if dp.archive == nil {
		return "", diag.Toolchain("fs", "", "no files", "dependency "+dp.name+": its C sources have no directory")
	}
	h := source.NewHasher("mk.driver.cdep.v1")
	h.String(dp.identity)
	th := dp.archive.Hash() // one identity holds every minor version
	h.Bytes(th[:])
	sum := h.Sum()
	root := cache.DirPath(s.cacheDir(), cache.CDepsDir)
	dir := filepath.Join(root, hex.EncodeToString(sum[:8]))
	st := s.w.openStore(s.cacheDir())
	if got, err := dirTreeHash(dir); err == nil && got == th {
		markCDep(st, dir)
		return dir, nil
	}
	fail := func(op string, err error) (string, *diag.Diagnostic) {
		return "", diag.Toolchain("fs", op, err.Error(), "dependency "+dp.name+": cannot unpack it for its C sources")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fail("mkdir", err)
	}
	tmp, err := os.MkdirTemp(root, ".tmp-")
	if err != nil {
		return fail("mkdir", err)
	}
	_ = os.Remove(tmp)
	if err := dp.archive.Write(tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return fail("write", err)
	}
	if st != nil {
		var n int64
		for _, f := range dp.archive.Files {
			n += int64(len(f.Data))
		}
		st.Account(n)
	}
	if os.Rename(tmp, dir) == nil {
		return dir, nil
	}
	// dir is there: another writer's whole tree, or a damaged one, which is
	// moved aside and replaced.
	if got, err := dirTreeHash(dir); err == nil && got == th {
		_ = os.RemoveAll(tmp)
		markCDep(st, dir)
		return dir, nil
	}
	aside := tmp + "-old"
	if os.Rename(dir, aside) == nil {
		_ = os.RemoveAll(aside)
		if os.Rename(tmp, dir) == nil {
			return dir, nil
		}
		if got, err := dirTreeHash(dir); err == nil && got == th {
			_ = os.RemoveAll(tmp)
			return dir, nil
		}
	}
	// A reader holds the damaged tree open: this build reads its own copy,
	// which the store collects like any file of the Dir.
	return tmp, nil
}

// markCDep marks every file of the unpacked tree at dir used (Store.Mark),
// so GC evicts the trees in use last. Nothing with no store.
func markCDep(st *cache.Store, dir string) {
	if st == nil {
		return
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			st.Mark(p)
		}
		return nil
	})
}
