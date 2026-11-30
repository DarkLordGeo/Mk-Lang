// Why: adding, removing or upgrading a dependency must edit pkg.mk the way
// a person would and leave pkg.sum consistent, without the user editing
// either by hand.
//
// What: the package commands mk new, install, remove, update, tree and why
// (NewPackage, Session.Install, Remove, Update, Tree, Why), with the seed
// directory, version selection (tagVersions, newestWithin) and the
// recheck that follows an edit. mk query perimeter is deps_grants.go, mk
// vendor vendor.go.
//
// How: each command edits pkg.mk through manifest_edit.go, so only the
// edited list changes, then checks the package, which records the pkg.sum
// lines it lacks; a check that cannot fetch puts pkg.mk and pkg.sum back.
// The flags are cmd/mk/pkgcmd.go's; every command registers itself there.

package driver

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"mk/internal/ast"
	"mk/internal/diag"
	"mk/internal/fetch"
	"mk/internal/format"
	"mk/internal/git"
)

// NewPackage is mk new: <dir>/<name>/pkg.mk with mk set to version (the
// running mk's X.Y) and one bin, and src/main.mk whose Main prints one
// line. Both are fixed points of mk fmt. An existing directory is refused.
func NewPackage(dir, name, version string) (string, error) {
	if !validDepName(name) {
		return "", usagef("%q is not a package name (one identifier: letters, digits and _)", name)
	}
	root := filepath.Join(dir, name)
	if _, err := os.Stat(root); err == nil {
		return "", usagef("%s exists", root)
	}
	man := "const Package = pkg.Package(\n" +
		"    name: " + mkQuote(name) + ",\n" +
		"    mk: " + mkQuote(version) + ",\n" +
		"    bins: [pkg.Bin(name: " + mkQuote(name) + ", root: \"src\", subsystem: \"console\")],\n" +
		")\n"
	main := "export Main(sys: &System): WriteError!void {\n    try sys.Print(\"hello from " + name + "\\n\")\n}\n"
	files := map[string]string{"pkg.mk": man, filepath.Join("src", "main.mk"): main}
	for rel, text := range files {
		out, err := format.Source(rel, []byte(text))
		if err != nil || string(out) != text {
			return "", fmt.Errorf("%s is not a fixed point of mk fmt (%v)", rel, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		return "", err
	}
	for rel, text := range files {
		if err := writeFileAtomic(filepath.Join(root, rel), []byte(text)); err != nil {
			return "", err
		}
	}
	return root, nil
}

// NewLibraryPackage is mk new --lib: <dir>/<name>/pkg.mk with mk set to
// version and no bins, and <name>/<name>.mk with an exported starter function.
// Both are fixed points of mk fmt. An existing directory is refused.
func NewLibraryPackage(dir, name, version string) (string, error) {
	if !validDepName(name) {
		return "", usagef("%q is not a package name (one identifier: letters, digits and _)", name)
	}
	root := filepath.Join(dir, name)
	if _, err := os.Stat(root); err == nil {
		return "", usagef("%s exists", root)
	}
	man := "const Package = pkg.Package(\n" +
		"    name: " + mkQuote(name) + ",\n" +
		"    mk: " + mkQuote(version) + ",\n" +
		")\n"
	lib := "export Hello(): str {\n    return \"hello from " + name + "\"\n}\n"
	libFile := name + ".mk"
	files := map[string]string{"pkg.mk": man, libFile: lib}
	for rel, text := range files {
		out, err := format.Source(rel, []byte(text))
		if err != nil || string(out) != text {
			return "", fmt.Errorf("%s is not a fixed point of mk fmt (%v)", rel, err)
		}
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	for rel, text := range files {
		if err := writeFileAtomic(filepath.Join(root, rel), []byte(text)); err != nil {
			return "", err
		}
	}
	return root, nil
}

// MinorOf is version's X.Y, the form mk new writes.
func MinorOf(version string) string {
	if v, ok := parseSemver(version); ok {
		return fmt.Sprintf("%d.%d", v.Major, v.Minor)
	}
	return version
}

// PkgOptions are the package commands' options.
type PkgOptions struct {
	Name   string // mk install --name
	DryRun bool   // mk update --dry-run
	Test   bool   // mk install --test
	Kit    bool   // mk install --kit
}

// KitInfo describes one first-party kit in the toolchain's kits/ directory or
// seed/first-party.txt.
type KitInfo struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Source  string `json:"source,omitempty"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// PkgResult is what a package command did: lines for the user, and the
// check of the package afterwards (its diagnostics, an E0215 among them).
type PkgResult struct {
	Lines []string
	Check Result
}

// seedDir is the toolchain's seed directory: <toolchain>/seed beside the
// running mk's bin/. Tests replace it.
var seedDir = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(filepath.Dir(exe)), "seed")
}

// kitsDir is the toolchain's first-party kits directory: <toolchain>/kits
// beside the running mk's bin/, or <exe dir>/kits (for running from a repo root).
// Tests replace it or set Config.KitsDir / MK_KITS.
var kitsDir = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	binDir := filepath.Dir(exe)
	for _, cand := range []string{filepath.Join(filepath.Dir(binDir), "kits"), filepath.Join(binDir, "kits")} {
		if hasAnyKit(cand) {
			return cand
		}
	}
	return ""
}

func hasAnyKit(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.IsDir() && hasManifest(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

func (s *Session) kitsDir() string {
	if s.cfg.KitsDir != "" {
		return s.cfg.KitsDir
	}
	return kitsDir()
}

// seedLine is one line of seed/first-party.txt.
type seedLine struct{ short, source, version, commit, hash string }

// readSeed reads seed/first-party.txt: `<short name> <source> v<version>
// <commit> tree-sha256:<hex>`, '#' comments.
func readSeed() ([]seedLine, error) {
	dir := seedDir()
	if dir == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(dir, "first-party.txt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []seedLine
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) != 5 || !strings.HasPrefix(f[2], "v") {
			return nil, fmt.Errorf("%s: bad line %q", filepath.Join(dir, "first-party.txt"), l)
		}
		out = append(out, seedLine{f[0], f[1], f[2][1:], f[3], f[4]})
	}
	return out, nil
}

// seedTree is the seed's copy of the tree whose hash is h, or "".
func seedTree(h fetch.TreeHash) string {
	dir := seedDir()
	if dir == "" {
		return ""
	}
	p := filepath.Join(dir, "pkg", fmt.Sprintf("%x", h[:]))
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return p
	}
	return ""
}

// fetcher is a fetcher for the commands' tag lists.
func (s *Session) cmdFetcher() (*fetch.Fetcher, error) {
	f := &fetch.Fetcher{Client: s.cfg.TestHooks.HTTPClient, Offline: s.cfg.Offline}
	n, err := git.LoadNetrc(git.NetrcPath(os.Getenv, runtime.GOOS == "windows"))
	if err != nil {
		return nil, err
	}
	f.Netrc = n
	return f, nil
}

// tagVersions is source's release versions (tags vX.Y.Z), plus pre-release
// tags when pre.
func (s *Session) tagVersions(source string, pre bool) ([]semver, error) {
	f, err := s.cmdFetcher()
	if err != nil {
		return nil, err
	}
	refs, err := f.GitTags(fetch.SourceURL(source))
	if err != nil {
		return nil, err
	}
	var out []semver
	for _, r := range refs {
		t, ok := strings.CutPrefix(r.Name, "refs/tags/v")
		if !ok {
			continue
		}
		if v, ok := parseSemver(t); ok && (pre || v.Pre == nil) {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, compareSemver)
	return out, nil
}

// newestWithin is the newest of vs whose leading parts equal want's
// (major; major and minor), or false.
func newestWithin(vs []semver, parts int, want semver) (semver, bool) {
	for i := len(vs) - 1; i >= 0; i-- {
		v := vs[i]
		if parts >= 1 && v.Major != want.Major || parts >= 2 && v.Minor != want.Minor {
			continue
		}
		return v, true
	}
	return semver{}, false
}

// recheck is a fresh check of the package after an edit.
func (s *Session) recheck() (*Session, Result, error) {
	n, err := NewSession(s.cfg)
	if err != nil {
		return nil, Result{}, err
	}
	n.noVendor = s.noVendor
	return n, n.Check(), nil
}

// pastVendor makes s's checks walk with vendor/ ignored: mk install, mk
// update and mk remove change requirements, which vendor/index.txt, the old
// build list, cannot answer. It returns the note saying vendor/ is now
// stale, when it has an index.
func (s *Session) pastVendor() []string {
	s.noVendor = true
	if _, err := os.Stat(filepath.Join(s.root.dir, "vendor", vendorIndexFile)); err != nil {
		return nil
	}
	return []string{"note: vendor/ was not changed; run mk vendor"}
}

// Install is mk install <short name> | <local path> | <collection>:<pkg> | <source>[@<version>]:
// a Dep added to deps (or test_deps with opt.Test), its pkg.sum lines written
// by the check that follows when needed, and the grants it needs printed.
func (s *Session) Install(spec string, opt PkgOptions) (PkgResult, error) {
	var res PkgResult
	if s.root.kind != rootPackage {
		return res, usagef("mk install needs a package (a directory holding pkg.mk)")
	}
	targetField := "deps"
	if opt.Test {
		targetField = "test_deps"
	}
	res.Lines = append(res.Lines, s.pastVendor()...)

	isExplicitPath := strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") ||
		strings.HasPrefix(spec, `.\`) || strings.HasPrefix(spec, `..\`) ||
		spec == "." || spec == ".." || filepath.IsAbs(spec) || strings.Contains(spec, "\\")
	isExistingDir := false
	if !opt.Kit && !isExplicitPath && !strings.ContainsAny(spec, "@:") {
		cand := filepath.Join(s.root.dir, filepath.FromSlash(spec))
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() && hasManifest(cand) {
			isExistingDir = true
		}
	}

	if !opt.Kit && (isExplicitPath || isExistingDir) {
		return s.installLocalPath(spec, opt, targetField, res)
	}

	src, ver, hasAt := strings.Cut(spec, "@")
	if !opt.Kit && !hasAt {
		if col, sub, ok := strings.Cut(spec, ":"); ok && validDepName(col) && !slices.Contains(reservedSegments, col) && col != "main" {
			return s.installCollection(col, sub, opt, targetField, res)
		}
	}

	var v semver
	var seeded *seedLine
	var kitName string
	if !hasAt && !strings.ContainsAny(src, "./") {
		if !opt.Kit {
			seed, err := readSeed()
			if err != nil {
				return res, err
			}
			for i := range seed {
				if seed[i].short == src {
					seeded = &seed[i]
				}
			}
		}
		if seeded != nil {
			src = seeded.source
			v, _ = parseSemver(seeded.version)
			if opt.Name == "" {
				opt.Name = seeded.short
			}
		} else {
			kitsRoot := s.installKitsRoot()
			if kitsRoot != "" && validDepName(src) && !slices.Contains(reservedSegments, src) && hasManifest(filepath.Join(kitsRoot, src)) {
				kitName = src
			}
			if kitName == "" {
				return res, s.unknownShortKitErr(src, opt.Kit, kitsRoot)
			}
		}
	} else {
		if opt.Kit {
			return res, usagef("mk install --kit takes a kit short name, not %q", spec)
		}
		if err := checkSource(src); err != nil {
			return res, usagef("mk install: %v", err)
		}
		parts := strings.Split(ver, ".")
		switch {
		case hasAt && len(parts) == 3:
			pv, ok := parseSemver(ver)
			if !ok {
				return res, usagef("mk install: %q is not a version X.Y.Z", ver)
			}
			v = pv
		default:
			var want semver
			n := 0
			if hasAt {
				pv, ok := parseSemver(ver + strings.Repeat(".0", 3-len(parts)))
				if !ok || len(parts) > 2 {
					return res, usagef("mk install: %q is not X, X.Y or X.Y.Z", ver)
				}
				want, n = pv, len(parts)
			}
			vs, err := s.tagVersions(src, false)
			if err != nil {
				return res, err
			}
			nv, ok := newestWithin(vs, n, want)
			if !ok {
				return res, &fetch.Error{Reason: "no-version", Msg: fmt.Sprintf("%s has no release tag%s", src, cond(hasAt, " within "+ver, ""))}
			}
			v = nv
		}
	}

	var name, dep, display string
	if kitName != "" {
		name = cmp.Or(opt.Name, kitName)
		if !validDepName(name) {
			return res, usagef("mk install: %q is not a local name; choose one with --name", name)
		}
		dep = "pkg.Dep(name: " + mkQuote(name) + ", kit: " + mkQuote(kitName) + ")"
		display = "kit:" + kitName
	} else {
		name = cmp.Or(opt.Name, identifierOf(path.Base(src)))
		if !validDepName(name) {
			return res, usagef("mk install: %q is not a local name; choose one with --name", name)
		}
		dep = "pkg.Dep(name: " + mkQuote(name) + ", source: " + mkQuote(src) + ", version: " + mkQuote(v.String()) + ")"
		display = src + " " + v.Tag()
	}
	return s.commitInstall(name, dep, display, targetField, seeded, src, v, res)
}

func (s *Session) installLocalPath(spec string, opt PkgOptions, targetField string, res PkgResult) (PkgResult, error) {
	norm := strings.ReplaceAll(spec, `\`, "/")
	absDir := filepath.Clean(filepath.FromSlash(norm))
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(s.root.dir, filepath.FromSlash(norm))
	}
	if fi, err := os.Stat(absDir); err != nil || !fi.IsDir() || !hasManifest(absDir) {
		return res, usagef("mk install: %s is not a package directory (a directory holding pkg.mk)", spec)
	}
	if pathKey(absDir) == pathKey(s.root.dir) {
		return res, usagef("mk install: %s is this package itself", spec)
	}
	rel, err := filepath.Rel(s.root.dir, absDir)
	var pathVal string
	if err != nil || filepath.IsAbs(rel) || strings.ContainsRune(rel, ':') {
		pathVal = filepath.ToSlash(absDir)
	} else {
		pathVal = filepath.ToSlash(rel)
	}
	defName := packageNameFromDir(absDir)
	if defName == "" {
		defName = identifierOf(filepath.Base(absDir))
	}
	name := cmp.Or(opt.Name, defName)
	if !validDepName(name) {
		return res, usagef("mk install: %q is not a local name; choose one with --name", name)
	}
	dep := "pkg.Dep(name: " + mkQuote(name) + ", path: " + mkQuote(pathVal) + ")"
	return s.commitInstall(name, dep, pathVal, targetField, nil, "", semver{}, res)
}

func (s *Session) installCollection(col, sub string, opt PkgOptions, targetField string, res PkgResult) (PkgResult, error) {
	sub = strings.ReplaceAll(sub, `\`, "/")
	cleanSub := path.Clean(sub)
	if sub == "" || strings.Contains(sub, ":") || path.IsAbs(sub) || cleanSub == "." || cleanSub == ".." || strings.HasPrefix(cleanSub, "../") {
		return res, usagef("mk install: %s:%s must name a package path inside collection %s", col, sub, col)
	}
	cols := s.resolveManifestCollections()
	colRoot := cols[col]
	if colRoot == "" {
		colRoot = s.cfg.Collections[col]
	}
	if colRoot == "" && col == "kits" {
		colRoot = s.kitsDir()
	}
	if colRoot == "" {
		return res, usagef("mk install: collection %q is not defined (add pkg.Collection(name: %q, path: \"...\") to pkg.mk, pass --collection %s=<dir>, or set MK_COLLECTIONS)", col, col, col)
	}
	dir := filepath.Join(colRoot, filepath.FromSlash(cleanSub))
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || !hasManifest(dir) {
		return res, usagef("mk install: %s:%s (%s) is not a package directory (a directory holding pkg.mk)", col, cleanSub, dir)
	}
	name := cmp.Or(opt.Name, identifierOf(path.Base(cleanSub)))
	if !validDepName(name) {
		return res, usagef("mk install: %q is not a local name; choose one with --name", name)
	}
	var dep string
	if cleanSub == name {
		dep = "pkg.Dep(name: " + mkQuote(name) + ", collection: " + mkQuote(col) + ")"
	} else {
		dep = "pkg.Dep(name: " + mkQuote(name) + ", collection: " + mkQuote(col) + ", path: " + mkQuote(cleanSub) + ")"
	}
	return s.commitInstall(name, dep, col+":"+cleanSub, targetField, nil, "", semver{}, res)
}

func (s *Session) commitInstall(name, dep, display, targetField string, seeded *seedLine, src string, v semver, res PkgResult) (PkgResult, error) {
	e, err := openManifest(s.root.dir)
	if err != nil {
		return res, err
	}
	if field, _, _, err := e.depElem(name); err != nil {
		return res, err
	} else if field != "" {
		return res, usagef("mk install: the name %s is already used in %s; choose another with --name", name, field)
	}
	if err := e.add(targetField, dep); err != nil {
		return res, err
	}
	// The edited manifest checks before anything is written,
	// and a check that cannot fetch the new version puts pkg.mk and
	// pkg.sum back as they were, with no "added" line.
	if _, err := e.finish(s.cfg, true); err != nil {
		return res, err
	}
	ws := s.root.dir
	if wsi, _ := s.workspaceDir(); wsi != "" {
		ws = wsi
	}
	restore := snapshotFiles(e.path, filepath.Join(ws, sumFile))
	if seeded != nil {
		// The seed's line goes into pkg.sum first, so the check reads the
		// seed's tree and fetches nothing.
		sum, err := readPkgSum(ws)
		if err != nil {
			return res, err
		}
		l := sumLine{Source: src, Version: v.String(), Commit: seeded.commit, Hash: seeded.hash}
		if reason, old := sum.check(l); reason != "" {
			return res, &fetch.Error{Reason: reason, Msg: fmt.Sprintf("pkg.sum records %s for %s %s, the seed %s", old.Hash, src, v.Tag(), l.Hash)}
		}
		if sum.add(l) {
			if err := writePkgSum(ws, sum); err != nil {
				return res, err
			}
		}
	}
	if _, err := e.finish(s.cfg, false); err != nil {
		restore()
		return res, err
	}
	_, r, err := s.recheck()
	if err != nil {
		restore()
		return res, err
	}
	res.Check = r
	if fetchFailed(r) {
		restore()
		return res, nil
	}
	res.Lines = append(res.Lines, fmt.Sprintf("added %s (%s)", name, display))
	for _, d := range r.Report.Diags {
		if d.Diag.Code.String() == "E0215" {
			res.Lines = append(res.Lines, "needs a grant: "+d.Diag.Message)
		}
	}
	return res, nil
}

func (s *Session) installKitsRoot() string {
	if kr := s.cfg.Collections["kits"]; kr != "" {
		return kr
	}
	if kr := s.resolveManifestCollections()["kits"]; kr != "" {
		return kr
	}
	return s.kitsDir()
}

func (s *Session) resolveManifestCollections() map[string]string {
	out := map[string]string{}
	dir := s.root.dir
	if wsi, err := s.workspaceDir(); err == nil && wsi != "" {
		dir = wsi
	}
	w := newWorld(s.cfg)
	stdT := w.stdTree()
	ms := w.newManifestStep(stdT)
	if _, ds := ms.load(stdT, stdLayout.Manifest, ""); len(ds) > 0 {
		return out
	}
	if man, ds := ms.load(w.diskTree(dir, ""), "pkg.mk", "main"); len(ds) == 0 && man != nil {
		for _, c := range man.Collections {
			p := filepath.FromSlash(c.Path)
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			out[c.Name] = filepath.Clean(p)
		}
	}
	for k, v := range s.cfg.Collections {
		out[k] = v
	}
	return out
}

func packageNameFromDir(dir string) string {
	e, err := openManifest(dir)
	if err != nil {
		return ""
	}
	if v, ok := e.strArg(e.call, "name"); ok {
		return v
	}
	return ""
}

func (s *Session) unknownShortKitErr(short string, kitOnly bool, kitsRoot string) error {
	var avail []string
	if kitsRoot != "" {
		if ents, err := os.ReadDir(kitsRoot); err == nil {
			for _, e := range ents {
				if e.IsDir() && hasManifest(filepath.Join(kitsRoot, e.Name())) {
					avail = append(avail, e.Name())
				}
			}
		}
	}
	if !kitOnly {
		if seed, err := readSeed(); err == nil {
			for _, sl := range seed {
				if !slices.Contains(avail, sl.short) {
					avail = append(avail, sl.short)
				}
			}
		}
	}
	slices.Sort(avail)
	availMsg := ""
	if len(avail) > 0 {
		availMsg = " (available: " + strings.Join(avail, ", ") + ")"
	}
	if kitOnly {
		return usagef("mk install: %s is no first-party kit in %s%s; run mk kits", short, cmp.Or(kitsRoot, "the toolchain"), availMsg)
	}
	return usagef("mk install: %s is no first-party package of this toolchain's kits or seed%s, and no local path, collection:pkg, or source (host/path); run mk kits", short, availMsg)
}

// ListKits returns the first-party kits available from kits/ and seed/first-party.txt.
func ListKits(cfg Config) ([]KitInfo, error) {
	cfg, err := cfg.normalize()
	if err != nil {
		return nil, err
	}
	kitsRoot := cfg.Collections["kits"]
	if kitsRoot == "" {
		kitsRoot = cfg.KitsDir
	}
	if kitsRoot == "" {
		kitsRoot = kitsDir()
	}
	byName := map[string]*KitInfo{}
	if kitsRoot != "" {
		if ents, err := os.ReadDir(kitsRoot); err == nil {
			for _, e := range ents {
				if !e.IsDir() {
					continue
				}
				dir := filepath.Join(kitsRoot, e.Name())
				if !hasManifest(dir) {
					continue
				}
				byName[e.Name()] = &KitInfo{
					Name:    e.Name(),
					Kind:    "kit",
					Path:    dir,
					Summary: kitSummary(dir),
				}
			}
		}
	}
	if seed, err := readSeed(); err == nil {
		for _, sl := range seed {
			if ki, ok := byName[sl.short]; ok {
				ki.Kind = "kit+seed"
				ki.Source = sl.source
				ki.Version = "v" + sl.version
			} else {
				byName[sl.short] = &KitInfo{
					Name:    sl.short,
					Kind:    "seed",
					Source:  sl.source,
					Version: "v" + sl.version,
				}
			}
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	slices.Sort(names)
	out := make([]KitInfo, 0, len(names))
	for _, n := range names {
		out = append(out, *byName[n])
	}
	return out, nil
}

func kitSummary(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, "README.md")); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			return t
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "pkg.mk")); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			t := strings.TrimSpace(line)
			if rest, ok := strings.CutPrefix(t, "// What:"); ok {
				return strings.TrimSpace(rest)
			}
		}
	}
	return ""
}

// snapshotFiles reads each path, and returns the function that puts every
// one back as it was (removing one that did not exist).
func snapshotFiles(paths ...string) func() {
	type was struct {
		data []byte
		ok   bool
	}
	old := make([]was, len(paths))
	keep := make([]bool, len(paths)) // could not read it: never touch it
	for i, p := range paths {
		b, err := os.ReadFile(p)
		old[i] = was{b, err == nil}
		keep[i] = err != nil && !errors.Is(err, fs.ErrNotExist)
	}
	return func() {
		for i, p := range paths {
			switch {
			case keep[i]:
			case old[i].ok:
				_ = writeFileAtomic(p, old[i].data)
			default:
				_ = os.Remove(p)
			}
		}
	}
}

// fetchFailed reports whether r holds an E0202 whose reason says the
// dependency could not be had (fetched, found or matched).
func fetchFailed(r Result) bool {
	for _, d := range r.Report.Diags {
		if d.Diag.Code != diag.E0202 {
			continue
		}
		reason, _ := d.Diag.FactValue("reason")
		switch reason.Str {
		case "fetch", "no-version", "offline", "protocol", "sum-mismatch", "sum-missing", "tag-moved", "hash-mismatch", "unsafe-archive":
			return true
		}
	}
	return false
}

// cond is a if c, else b.
func cond(c bool, a, b string) string {
	if c {
		return a
	}
	return b
}

// workspaceDir is the directory holding the package's pkg.sum: its
// workspace root's, else its own.
func (s *Session) workspaceDir() (string, error) {
	ws, ds := s.workspaceOnly()
	if len(ds) > 0 {
		return "", &diagError{ds: ds}
	}
	if ws == nil {
		return "", nil
	}
	return ws.dir, nil
}

// Remove is mk remove <name>: the Dep leaves deps or test_deps, and the
// pkg.sum lines no package of the workspace still uses leave pkg.sum.
func (s *Session) Remove(name string) (PkgResult, error) {
	var res PkgResult
	if s.root.kind != rootPackage {
		return res, usagef("mk remove needs a package (a directory holding pkg.mk)")
	}
	res.Lines = append(res.Lines, s.pastVendor()...)
	e, err := openManifest(s.root.dir)
	if err != nil {
		return res, err
	}
	field, al, i, err := e.depElem(name)
	if err != nil {
		return res, err
	}
	if field == "" {
		return res, usagef("mk remove: no dependency is named %s in deps or test_deps", name)
	}
	if err := e.remove(al, i); err != nil {
		return res, err
	}
	if _, err := e.finish(s.cfg, false); err != nil {
		return res, err
	}
	res.Lines = append(res.Lines, "removed "+name+" from "+field)
	// The lines still used: every member's build (or this package's).
	n, r, err := s.recheck()
	if err != nil {
		return res, err
	}
	res.Check = r
	ws, _ := n.workspaceOnly()
	dirs := []string{s.root.dir}
	sumDir := s.root.dir
	if ws != nil {
		dirs, sumDir = ws.members, ws.dir
	}
	used := map[string]bool{}
	for _, d := range dirs {
		cfg := s.cfg
		cfg.Root = d
		m, err := NewSession(cfg)
		if err != nil {
			return res, err
		}
		m.noVendor = s.noVendor
		if mr := m.Check(); len(mr.Report.Diags) > 0 && m.walkedSum == nil {
			res.Lines = append(res.Lines, "pkg.sum kept whole: "+d+" does not check")
			return res, nil
		}
		if m.walkedSum != nil {
			for k := range m.walkedSum.used {
				used[k] = true
			}
		}
	}
	sum, err := readPkgSum(sumDir)
	if err != nil {
		return res, err
	}
	var gone []string
	if sum.keep(func(l sumLine) bool {
		if !used[l.key()] {
			gone = append(gone, l.String())
			return false
		}
		return true
	}) {
		if err := writePkgSum(sumDir, sum); err != nil {
			return res, err
		}
	}
	slices.Sort(gone)
	for _, g := range gone {
		res.Lines = append(res.Lines, "pkg.sum: removed "+g)
	}
	return res, nil
}

// Update is mk update [name] [--dry-run]: each direct source requirement
// of the package (or the named one) is raised to the newest release tag of
// its major; then every version and perimeter line that changed is
// printed. With DryRun nothing is written, and only the raised
// requirements are printed.
func (s *Session) Update(name string, opt PkgOptions) (PkgResult, error) {
	var res PkgResult
	if s.root.kind != rootPackage {
		return res, usagef("mk update needs a package (a directory holding pkg.mk)")
	}
	res.Lines = append(res.Lines, s.pastVendor()...)
	before, _, err := s.recheck()
	if err != nil {
		return res, err
	}
	e, err := openManifest(s.root.dir)
	if err != nil {
		return res, err
	}
	found := false
	raised := 0
	for _, field := range []string{"deps", "test_deps"} {
		al, err := e.list(field)
		if err != nil {
			return res, err
		}
		if al == nil {
			continue
		}
		// From the last element, so earlier spans stay valid after a splice.
		for i := len(al.Elems) - 1; i >= 0; i-- {
			c, ok := al.Elems[i].(*ast.CallExpr)
			if !ok || !isPkgCall(c, "Dep", e.in) {
				continue
			}
			n, _ := e.strArg(c, "name")
			src, ok1 := e.strArg(c, "source")
			vs, ok2 := e.strArg(c, "version")
			if !ok1 || !ok2 || src == "" || name != "" && n != name {
				continue
			}
			found = true
			cur, ok := parseSemver(vs)
			if !ok {
				continue
			}
			tags, err := s.tagVersions(src, false)
			if err != nil {
				return res, err
			}
			nv, ok := newestWithin(tags, 1, cur)
			if !ok || compareSemver(nv, cur) <= 0 {
				continue
			}
			e.setStrArg(c, "version", nv.String())
			raised++
			res.Lines = append(res.Lines, fmt.Sprintf("%s (%s): %s -> %s", n, src, cur.Tag(), nv.Tag()))
		}
		if err := e.edited(); err != nil {
			return res, err
		}
	}
	if name != "" && !found {
		return res, usagef("mk update: no source dependency is named %s", name)
	}
	slices.Sort(res.Lines)
	if raised == 0 {
		res.Lines = append(res.Lines, "every requirement is at the newest release of its major")
		return res, nil
	}
	if _, err := e.finish(s.cfg, opt.DryRun); err != nil {
		return res, err
	}
	if opt.DryRun {
		return res, nil
	}
	after, r, err := s.recheck()
	if err != nil {
		return res, err
	}
	res.Check = r
	res.Lines = append(res.Lines, versionChanges(before.walkedChosen, after.walkedChosen)...)
	res.Lines = append(res.Lines, lineDiff("perimeter", perimeterLines(before.perimeter()), perimeterLines(after.perimeter()))...)
	return res, nil
}

// versionChanges is one line per identity whose chosen version changed.
func versionChanges(a, b map[string]*selected) []string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var out []string
	for k := range keys {
		var av, bv string
		if s := a[k]; s != nil {
			av = s.Version.Tag()
		}
		if s := b[k]; s != nil {
			bv = s.Version.Tag()
		}
		if av != bv {
			out = append(out, fmt.Sprintf("version: %s %s -> %s", strings.Split(k, "@v")[0], cmp.Or(av, "(none)"), cmp.Or(bv, "(none)")))
		}
	}
	slices.Sort(out)
	return out
}

// lineDiff is the lines of b not in a ("+") and of a not in b ("-").
func lineDiff(what string, a, b []string) []string {
	var out []string
	for _, l := range a {
		if !slices.Contains(b, l) {
			out = append(out, what+": - "+strings.TrimSpace(l))
		}
	}
	for _, l := range b {
		if !slices.Contains(a, l) {
			out = append(out, what+": + "+strings.TrimSpace(l))
		}
	}
	return out
}

// display is a package as a reader sees it: `name (source vX.Y.Z)`,
// `name (kit:web)`, `name (team:units)`, or `name (path)` for a path package.
func (p *depPkg) display(name string) string {
	switch {
	case p.version != "":
		return name + " (" + p.source + " v" + p.version + ")"
	case p.fetched():
		return name + " (" + redactURL(p.grantSource()) + ")"
	case p.kit != "":
		return name + " (kit:" + p.kit + ")"
	case p.collection != "":
		return name + " (" + p.collection + ")"
	}
	return name + " (" + p.rel + ")"
}

// Tree is mk tree: the build list as a tree from the package, each
// package with its selected version and the minimum its requirer states;
// a package met again is shown once, then "(above)".
func (s *Session) Tree() (PkgResult, error) {
	var res PkgResult
	n, r, err := s.recheck()
	res.Check = r
	if err != nil || n.walkedSelf == nil {
		return res, err
	}
	root := s.root.name
	if m := n.manifestOf(nil); m != nil {
		root = m.Name
	}
	res.Lines = append(res.Lines, root)
	seen := map[*depPkg]bool{}
	var visit func(man *Manifest, local map[string]*depPkg, indent string)
	visit = func(man *Manifest, local map[string]*depPkg, indent string) {
		if man == nil {
			return
		}
		for _, d := range append(slices.Clone(man.Deps), man.TestDeps...) {
			p := local[d.Name]
			if p == nil {
				continue
			}
			l := indent + p.display(d.Name)
			if d.Version != "" && d.Version != p.version {
				l += ", wants v" + d.Version
			}
			if seen[p] {
				res.Lines = append(res.Lines, l+" (above)")
				continue
			}
			seen[p] = true
			res.Lines = append(res.Lines, l)
			visit(p.man, p.local, indent+"  ")
		}
	}
	visit(n.manifestOf(nil), n.walkedRoot, "  ")
	return res, nil
}

// manifestOf is p's manifest, or the package's own for nil.
func (s *Session) manifestOf(p *depPkg) *Manifest {
	if p != nil {
		return p.man
	}
	return s.walkedSelf
}

// Why is mk why <name or source>: every requirement path from the package
// to it, and the manifest whose minimum selected its version.
func (s *Session) Why(target string) (PkgResult, error) {
	var res PkgResult
	n, r, err := s.recheck()
	res.Check = r
	if err != nil {
		return res, err
	}
	root := n.manifestOf(nil)
	if root == nil {
		return res, usagef("mk why: the package does not check far enough to answer")
	}
	match := func(p *depPkg) bool {
		return p.source == target || p.grantSource() == target || p.rel == target ||
			(p.kit != "" && (p.kit == target || "kit:"+p.kit == target)) ||
			(p.collection != "" && p.collection == target) ||
			slices.Contains(p.names, target)
	}
	var found *depPkg
	var walk func(man *Manifest, local map[string]*depPkg, chain []string, on map[*depPkg]bool)
	walk = func(man *Manifest, local map[string]*depPkg, chain []string, on map[*depPkg]bool) {
		if man == nil || len(res.Lines) >= 100 {
			return
		}
		for _, d := range append(slices.Clone(man.Deps), man.TestDeps...) {
			p := local[d.Name]
			if p == nil || on[p] {
				continue
			}
			c := append(slices.Clone(chain), p.display(d.Name))
			if match(p) {
				found = p
				res.Lines = append(res.Lines, strings.Join(c, " -> "))
				continue
			}
			on[p] = true
			walk(p.man, p.local, c, on)
			delete(on, p)
		}
	}
	walk(root, n.walkedRoot, []string{root.Name}, map[*depPkg]bool{})
	if found == nil {
		return res, usagef("mk why: no package of the build is named %s or has that source", target)
	}
	if sel := n.walkedChosen[sourceMajorOf(found)]; sel != nil {
		var by []string
		for who, v := range sel.Minimums {
			if compareSemver(v, sel.Version) == 0 {
				by = append(by, cmp.Or(who, root.Name+"'s pkg.mk"))
			}
		}
		slices.Sort(by)
		res.Lines = append(res.Lines, fmt.Sprintf("%s is selected by the minimum in %s", sel.Version.Tag(), strings.Join(by, ", ")))
	}
	if found.man != nil && (len(found.man.Members) > 0 || len(found.man.Replace) > 0) {
		res.Lines = append(res.Lines, "its manifest's members and replace are ignored (they are read in the root manifest only)")
	}
	return res, nil
}

// sourceMajorOf is a source package's identity key in the version choice.
func sourceMajorOf(p *depPkg) string {
	return strings.TrimPrefix(p.identity, "source ")
}
