// Why: a directory must be one package however a Dep reaches it. A kit, a
// collection package and a path dependency that lands in a collection root
// are the same directory; counting them apart gave two copies of one type
// (E0301 `expected Meters, found Meters`), and keying a vendored copy by
// where the collection lived on the machine that vendored it broke the
// project's move to another machine.
//
// What: dirLoc, dirRoot, canonDir, relCanon, joinPath, and the depWalk
// methods that locate a Dep: locate, keyOfDir, dirOfKey, dirRootList,
// collectionRootDir, buildCollections and replacedKit, with joinKey,
// keyPrefixOf and collectionSubpath; and the language server's two views
// of a check, Session.DepDirs and Session.SourceDirs.
//
// How: the kits directory and every named collection (pkg.mk's
// `collections`, MK_COLLECTIONS, --collection) are roots, and a directory
// inside a root has a key, `kit:web` or `team:common`: the root's prefix and
// the slash path below it. The key is the directory's identity and its
// vendor/index.txt line, so it does not change when the project moves. A
// path dependency of a package that has a key is resolved by joining paths
// inside the key's root (`team:units` and `../common` give `team:common`),
// so a vendored copy on a machine that has no collection directory still
// finds its siblings. Outside every root, a directory keeps its path
// identity (deps_walk.go). The SourceMap prefix of any of them is
// dw.prefixOf, the rule of path dependencies: the directory's real relative
// path, or `<8 hex>@dir/` where there is none (another drive), which no
// module directory can spell and which Session.SourceDirs maps back to the
// real directory for the language server.

package driver

import (
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// canonDir returns dir cleaned, with symlinks and Windows component casing
// resolved along the deepest existing prefix on disk.
func canonDir(dir string) string {
	if dir == "" {
		return ""
	}
	clean := filepath.Clean(dir)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(real)
	}
	cur := clean
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			out := filepath.Clean(real)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return out
		}
	}
}

// relCanon returns target relative to base with '/' separators, after
// resolving symlinks and comparing Windows volume and path components
// case-insensitively. Returns ("", false) when target is on another volume.
func relCanon(base, target string) (string, bool) {
	cb, ct := canonDir(base), canonDir(target)
	if cb == "" || ct == "" {
		return "", false
	}
	if runtime.GOOS != "windows" {
		rel, err := filepath.Rel(cb, ct)
		if err != nil || filepath.IsAbs(rel) {
			return "", false
		}
		return filepath.ToSlash(rel), true
	}
	vb, vt := filepath.VolumeName(cb), filepath.VolumeName(ct)
	if !strings.EqualFold(vb, vt) {
		return "", false
	}
	splitRest := func(p, vol string) []string {
		rest := strings.TrimPrefix(p[len(vol):], string(filepath.Separator))
		if rest == "" {
			return nil
		}
		return strings.Split(rest, string(filepath.Separator))
	}
	sb, st := splitRest(cb, vb), splitRest(ct, vt)
	common := 0
	for common < len(sb) && common < len(st) && strings.EqualFold(sb[common], st[common]) {
		common++
	}
	var parts []string
	for i := common; i < len(sb); i++ {
		parts = append(parts, "..")
	}
	parts = append(parts, st[common:]...)
	if len(parts) == 0 {
		return ".", true
	}
	return strings.Join(parts, "/"), true
}

// joinPath resolves slash (which may be relative to base or already absolute)
// into a cleaned OS path without corrupting an absolute path.
func joinPath(base, slash string) string {
	p := filepath.FromSlash(slash)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

// dirLoc is where a path, kit or collection Dep points: key is the
// root-relative key ("" outside every root), dir the directory on disk ("" when
// only the key is known, as for a vendored copy on another machine).
type dirLoc struct{ key, dir string }

// dirRoot is a directory whose subdirectories are keyed packages: prefix is
// "kit:" for the kits directory and "<name>:" for a collection.
type dirRoot struct{ prefix, dir string }

// keyPrefixOf is the key prefix of collection col; the collection named
// kits is the kits directory.
func keyPrefixOf(col string) string {
	if col == "kits" {
		return "kit:"
	}
	return col + ":"
}

// collectionSubpath is the package directory a collection Dep names inside
// its collection: its path, else its name.
func collectionSubpath(d Dep) string {
	if d.Path != "" {
		return path.Clean(d.Path)
	}
	return d.Name
}

// buildCollections is the name-to-directory map of the build: the grant
// manifest's `collections` (relative to the workspace root), overridden by
// MK_COLLECTIONS and --collection (Config.Collections).
func (dw *depWalk) buildCollections(grantMan *Manifest) map[string]string {
	out := map[string]string{}
	if grantMan != nil {
		for _, c := range grantMan.Collections {
			p := filepath.FromSlash(c.Path)
			if !filepath.IsAbs(p) {
				p = filepath.Join(dw.wsRoot, p)
			}
			out[c.Name] = filepath.Clean(p)
		}
	}
	for k, v := range dw.s.cfg.Collections {
		out[k] = v
	}
	return out
}

// collectionRootDir is the directory of collection name: the one mapped, or
// for kits the toolchain's kits directory. "" when it has none.
func (dw *depWalk) collectionRootDir(name string) string {
	if dir := dw.collections[name]; dir != "" {
		return dir
	}
	if name == "kits" {
		return dw.s.kitsDir()
	}
	return ""
}

// dirRootList is every root with a directory on this machine, found once.
func (dw *depWalk) dirRootList() []dirRoot {
	if dw.rootsDone {
		return dw.dirRoots
	}
	dw.rootsDone = true
	names := []string{"kits"}
	for n := range dw.collections {
		if n != "kits" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names {
		if dir := dw.collectionRootDir(n); dir != "" {
			dw.dirRoots = append(dw.dirRoots, dirRoot{keyPrefixOf(n), dir})
		}
	}
	return dw.dirRoots
}

// keyOfDir is the key of dir when it lies inside a root (the deepest root
// that holds it), else "".
func (dw *depWalk) keyOfDir(dir string) string {
	best, bestLen := "", -1
	for _, r := range dw.dirRootList() {
		rel, ok := relCanon(r.dir, dir)
		if !ok || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		cr := canonDir(r.dir)
		if len(cr) > bestLen {
			best, bestLen = r.prefix+rel, len(cr)
		}
	}
	return best
}

// dirOfKey is the directory of key on this machine, "" when its root has
// none.
func (dw *depWalk) dirOfKey(key string) string {
	i := strings.IndexByte(key, ':')
	if i < 0 {
		return ""
	}
	col := key[:i]
	if col == "kit" {
		col = "kits"
	}
	root := dw.collectionRootDir(col)
	if root == "" {
		return ""
	}
	return filepath.Join(root, filepath.FromSlash(key[i+1:]))
}

// joinKey is the key of the directory rel (a slash path) names from the
// package directory of key, when that stays below the key's root.
func joinKey(key, rel string) (string, bool) {
	i := strings.IndexByte(key, ':')
	if i < 0 || rel == "" || filepath.IsAbs(filepath.FromSlash(rel)) || strings.ContainsRune(rel, ':') {
		return "", false
	}
	sub := path.Clean(path.Join(key[i+1:], rel))
	if sub == "." || sub == ".." || strings.HasPrefix(sub, "../") || path.IsAbs(sub) {
		return "", false
	}
	return key[:i+1] + sub, true
}

// locate is where d points, from a manifest whose path dependencies are
// relative to origDir and whose package has the key origKey (either may be
// ""). The string is a fault's text, "" when there is none. A url or a source
// Dep has no directory to locate.
func (dw *depWalk) locate(d Dep, origDir, origKey string) (dirLoc, string) {
	switch {
	case d.Collection != "":
		key := keyPrefixOf(d.Collection) + collectionSubpath(d)
		return dirLoc{key, dw.dirOfKey(key)}, ""
	case d.Kit != "":
		key := "kit:" + d.Kit
		return dirLoc{key, dw.dirOfKey(key)}, ""
	case d.Path != "":
		var dir string
		if origDir != "" {
			dir = joinPath(origDir, d.Path)
			if k := dw.keyOfDir(dir); k != "" {
				return dirLoc{k, dir}, ""
			}
		}
		if origKey != "" {
			if k, ok := joinKey(origKey, filepath.ToSlash(d.Path)); ok {
				if dir == "" {
					dir = dw.dirOfKey(k)
				}
				return dirLoc{k, dir}, ""
			}
		}
		if origDir == "" {
			return dirLoc{}, "a fetched package cannot name a path dependency (it has no directory to be relative to)"
		}
		return dirLoc{dw.keyOfDir(dir), dir}, ""
	}
	return dirLoc{}, ""
}

// replacedKit is d after the root's `kit:<name>` replace entries, which
// chain; moved reports that d is now a path dependency, relative to the
// workspace root.
func (dw *depWalk) replacedKit(d Dep, origDir string) (rd Dep, dir string, moved bool) {
	seen := map[string]bool{}
	for d.Kit != "" {
		key := "kit:" + d.Kit
		i := slices.IndexFunc(dw.replace, func(r Dep) bool { return r.Name == key })
		if i < 0 || seen[key] {
			break
		}
		seen[key] = true
		r := dw.replace[i]
		d = Dep{Name: d.Name, Path: r.Path, URL: r.URL, Hash: r.Hash, Source: r.Source, Version: r.Version,
			Kit: r.Kit, Collection: r.Collection, Field: d.Field}
		if d.Path != "" && d.Collection == "" {
			origDir, moved = dw.wsRoot, true
		}
	}
	return d, origDir, moved
}

// DepDirs is the directory on disk of each direct dependency of the package
// after a check, by local name: the real directory of a path, kit or
// collection package, a vendored copy's under vendor/. The language server
// uses it where the manifest text alone cannot say (a collection's root is
// in --collection and MK_COLLECTIONS, not in pkg.mk).
func (s *Session) DepDirs() map[string]string {
	out := map[string]string{}
	for name, p := range s.depRoot {
		if p != nil && p.osDir != "" {
			out[name] = p.osDir
		}
	}
	return out
}

// SourceDirs maps each SourceMap prefix of a dependency that names no real
// relative path (`<8 hex>@dir/`, for a directory on another volume) to its
// directory on disk, so the language server opens the real files.
func (s *Session) SourceDirs() map[string]string {
	out := map[string]string{}
	for _, p := range s.deps {
		if p.prefixDir && p.osDir != "" && p.tree != nil {
			out[p.tree.prefix] = p.osDir
		}
	}
	return out
}
