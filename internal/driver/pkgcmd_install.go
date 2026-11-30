// Why: mk install takes a dependency from five places (a directory, a
// collection, the toolchain's seed or kits, or a git source), and the toolchain
// ships first-party kits that a user must be able to list and add without a
// network. These commands are the part of pkgcmd.go that grew with kits and
// collections, kept apart so each file stays one idea.
//
// What: NewLibraryPackage (mk new --lib), KitInfo and ListKits (mk kits),
// kitsDir, kitsRootOf and Session.kitsDir and kitsRoot, Install (mk install)
// with installLocalPath, installCollection and commitInstall,
// resolveManifestCollections, packageNameFromDir, unknownShortKitErr and
// kitSummary.
//
// How: Install reads its argument in a fixed order, and says so in
// doc/packages.md: an explicit path (./x, ../x or an absolute one); a
// `<collection>:<package>`; a short name, looked up in the toolchain's seed
// (a source dependency with its pkg.sum line) and then in the kits directory
// (a kit dependency, no pkg.sum line); else a git source `host/path[@version]`.
// A bare name never means a directory of the package: `./name` does. The
// kits directory is one answer for every command (kitsRootOf): the manifest's
// or --collection's `kits` collection, else MK_KITS, else kits/ beside mk.

package driver

import (
	"cmp"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"mk/internal/fetch"
	"mk/internal/format"
)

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
	files := map[string]string{"pkg.mk": man, name + ".mk": lib}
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

// KitInfo describes one first-party kit in the kits directory or in
// seed/first-party.txt.
type KitInfo struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Source  string `json:"source,omitempty"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// kitsDir is the toolchain's first-party kits directory: <toolchain>/kits
// beside the running mk's bin/, or <exe dir>/kits (running from a repository
// root). Tests replace it or set Config.KitsDir.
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

// hasAnyKit reports whether dir holds a directory with a pkg.mk.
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

// kitsDir is the kits directory of Config.KitsDir (MK_KITS), else beside mk.
func (s *Session) kitsDir() string {
	if s.cfg.KitsDir != "" {
		return s.cfg.KitsDir
	}
	return kitsDir()
}

// kitsRootOf is the kits directory every command uses: the `kits` collection
// of cols (the manifest's, MK_COLLECTIONS and --collection), else
// Config.KitsDir (MK_KITS), else the one beside mk.
func kitsRootOf(cfg Config, cols map[string]string) string {
	if d := cols["kits"]; d != "" {
		return d
	}
	if cfg.KitsDir != "" {
		return cfg.KitsDir
	}
	return kitsDir()
}

// kitsRoot is kitsRootOf for the session's package.
func (s *Session) kitsRoot() string {
	return kitsRootOf(s.cfg, s.resolveManifestCollections())
}

// Install is mk install <spec>: a Dep added to deps (test_deps with opt.Test)
// and its pkg.sum lines written by the check that follows, when it has any.
// The order the spec is read in is the file header's.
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

	explicit := strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") || spec == "." || spec == ".." ||
		filepath.IsAbs(spec)
	if runtime.GOOS == "windows" {
		explicit = explicit || strings.HasPrefix(spec, `.\`) || strings.HasPrefix(spec, `..\`) || strings.Contains(spec, `\`)
	}
	if !opt.Kit && explicit {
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
			kitsRoot := s.kitsRoot()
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

// installLocalPath is mk install ./dir: a path dependency on the package in
// dir. A relative spec is relative to the package's directory, not to the
// shell's. The local name is the target's manifest name.
func (s *Session) installLocalPath(spec string, opt PkgOptions, targetField string, res PkgResult) (PkgResult, error) {
	norm := spec
	if runtime.GOOS == "windows" {
		norm = strings.ReplaceAll(spec, `\`, "/")
	}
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
	pathVal := filepath.ToSlash(rel)
	if err != nil || filepath.IsAbs(rel) || strings.ContainsRune(rel, ':') {
		pathVal = filepath.ToSlash(absDir)
		res.Lines = append(res.Lines, "note: "+pathVal+" is on another volume, so pkg.mk now holds an absolute path and is not portable")
	}
	name := cmp.Or(opt.Name, packageNameFromDir(absDir), identifierOf(filepath.Base(absDir)))
	if !validDepName(name) {
		return res, usagef("mk install: %q is not a local name; choose one with --name", name)
	}
	dep := "pkg.Dep(name: " + mkQuote(name) + ", path: " + mkQuote(pathVal) + ")"
	return s.commitInstall(name, dep, pathVal, targetField, nil, "", semver{}, res)
}

// installCollection is mk install <collection>:<package>: a collection
// dependency on the package at the slash path sub inside the collection. The
// local name is the target's manifest name.
func (s *Session) installCollection(col, sub string, opt PkgOptions, targetField string, res PkgResult) (PkgResult, error) {
	sub = strings.ReplaceAll(sub, `\`, "/")
	cleanSub := path.Clean(sub)
	if sub == "" || strings.Contains(sub, ":") || path.IsAbs(sub) || cleanSub == "." || cleanSub == ".." || strings.HasPrefix(cleanSub, "../") {
		return res, usagef("mk install: %s:%s must name a package path inside collection %s", col, sub, col)
	}
	colRoot := s.resolveManifestCollections()[col]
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
	name := cmp.Or(opt.Name, packageNameFromDir(dir), identifierOf(path.Base(cleanSub)))
	if !validDepName(name) {
		return res, usagef("mk install: %q is not a local name; choose one with --name", name)
	}
	dep := "pkg.Dep(name: " + mkQuote(name) + ", collection: " + mkQuote(col) + ", path: " + mkQuote(cleanSub) + ")"
	if cleanSub == name {
		dep = "pkg.Dep(name: " + mkQuote(name) + ", collection: " + mkQuote(col) + ")"
	}
	return s.commitInstall(name, dep, col+":"+cleanSub, targetField, nil, "", semver{}, res)
}

// commitInstall adds dep to the manifest's targetField, writes the seed's
// pkg.sum line when seeded, rechecks, and puts pkg.mk and pkg.sum back when
// the recheck could not fetch.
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

// resolveManifestCollections is the name-to-directory map of the package's
// collections: its workspace root's `collections`, overridden by
// MK_COLLECTIONS and --collection.
func (s *Session) resolveManifestCollections() map[string]string {
	out := map[string]string{}
	if s.root.kind == rootPackage {
		dir := s.root.dir
		if wsi, err := s.workspaceDir(); err == nil && wsi != "" {
			dir = wsi
		}
		w := newWorld(s.cfg)
		stdT := w.stdTree()
		ms := w.newManifestStep(stdT)
		if _, ds := ms.load(stdT, stdLayout.Manifest, ""); len(ds) == 0 {
			if man, ds := ms.load(w.diskTree(dir, ""), "pkg.mk", "main"); len(ds) == 0 && man != nil {
				for _, c := range man.Collections {
					p := filepath.FromSlash(c.Path)
					if !filepath.IsAbs(p) {
						p = filepath.Join(dir, p)
					}
					out[c.Name] = filepath.Clean(p)
				}
			}
		}
	}
	for k, v := range s.cfg.Collections {
		out[k] = v
	}
	return out
}

// packageNameFromDir is the name in the manifest of the package in dir, ""
// when it has none that mk can read.
func packageNameFromDir(dir string) string {
	e, err := openManifest(dir)
	if err != nil {
		return ""
	}
	v, _ := e.strArg(e.call, "name")
	return v
}

// unknownShortKitErr is mk install <short name>'s error when the name is in
// neither the seed nor the kits directory: it lists what is, and says how to
// name a directory of the package.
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
	local := ""
	if hasManifest(filepath.Join(s.root.dir, filepath.FromSlash(short))) {
		local = fmt.Sprintf("; for the package in the directory %s, write ./%s", short, short)
	}
	return usagef("mk install: %s is no first-party package of this toolchain's seed or kits%s, and no collection:package or source (host/path)%s; run mk kits", short, availMsg, local)
}

// ListKits returns the first-party kits of the kits directory and of
// seed/first-party.txt, by name. cfg.Root, a package, adds that package's own
// `kits` collection to the search for the directory.
func ListKits(cfg Config) ([]KitInfo, error) {
	cfg, err := cfg.normalize()
	if err != nil {
		return nil, err
	}
	cols := cfg.Collections
	if root, err := findRoot(cfg.Root); err == nil && root.kind == rootPackage {
		if s, err := NewSession(cfg); err == nil {
			cols = s.resolveManifestCollections()
		}
	}
	kitsRoot := kitsRootOf(cfg, cols)
	byName := map[string]*KitInfo{}
	if kitsRoot != "" {
		if ents, err := os.ReadDir(kitsRoot); err == nil {
			for _, e := range ents {
				dir := filepath.Join(kitsRoot, e.Name())
				if e.IsDir() && hasManifest(dir) {
					byName[e.Name()] = &KitInfo{Name: e.Name(), Kind: "kit", Path: dir, Summary: kitSummary(dir)}
				}
			}
		}
	}
	if seed, err := readSeed(); err == nil {
		for _, sl := range seed {
			if ki, ok := byName[sl.short]; ok {
				ki.Kind, ki.Source, ki.Version = "kit+seed", sl.source, "v"+sl.version
			} else {
				byName[sl.short] = &KitInfo{Name: sl.short, Kind: "seed", Source: sl.source, Version: "v" + sl.version}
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

var (
	mdLink  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdMarks = strings.NewReplacer("`", "", "**", "", "*", "")
)

// kitSummary is one line about the kit in dir: the first sentence of its
// README's first paragraph, with the Markdown stripped; else the `What:` line
// of its manifest's header.
func kitSummary(dir string) string {
	line := ""
	if b, err := os.ReadFile(filepath.Join(dir, "README.md")); err == nil {
		for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
				line = t
				break
			}
		}
	}
	if line == "" {
		if b, err := os.ReadFile(filepath.Join(dir, "pkg.mk")); err == nil {
			for _, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
				if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "// What:"); ok {
					line = strings.TrimSpace(rest)
					break
				}
			}
		}
	}
	line = mdMarks.Replace(mdLink.ReplaceAllString(line, "$1"))
	if i := strings.Index(line, ". "); i >= 0 {
		line = line[:i+1]
	}
	return line
}
