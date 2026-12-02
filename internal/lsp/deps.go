// Why: workspace symbols and definition must reach a package's dependencies, which
// may live beside it, in vendor/ or only in the module cache.
//
// What: the dependency view: manifestDeps reads pkg.mk lexically, vendorIndexOf
// reads vendor/index.txt, materializeDeps writes fetched dependency files
// read-only under `<cache>/lsp/deps/` and maps the rest, and srcDirOf maps a
// prefix the driver names (Session.SourceDirs) to its real directory.
//
// How: a check's SourceMap holds every dependency file it loaded: a path
// dependency's under its relative path, a vendored one's under
// `vendor/<canonical id>/` (`vendor/<name>/` in the older layout), a fetched
// one's under `<canonical id>@<12 hex>/`, which exists only in memory, so it
// is written out. A kit or a collection package, the user's own editable
// code, is never copied: its prefix is a real relative path, or `<8 hex>@dir/`,
// which Session.SourceDirs maps to its directory. Session.DepDirs gives
// the resolved directories of path, kit and collection dependencies.

package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mk/internal/driver"
	"mk/internal/source"
)

// depsDirOf is where fetched dependencies' files are written. Their paths
// carry the archive's hash, so one directory serves every root.
func (s *Server) depsDirOf(r *root) string {
	cache := s.cacheDirOf(r)
	if cache == "" {
		return ""
	}
	return filepath.Join(cache, "lsp", "deps")
}

// isFetchedPath reports whether a SourceMap path is a fetched
// dependency's: its first segment is `<canonical id>@<hash>`.
func isFetchedPath(p string) bool {
	first, _, _ := strings.Cut(p, "/")
	return strings.Contains(first, "@")
}

// materializeDeps records the root's dependency files of a check, writes
// the fetched ones, and maps each dependency name to the directory of its
// root module. Worker only.
func (s *Server) materializeDeps(r *root, sm *source.SourceMap, sess *driver.Session) {
	if sm == nil || r.file != "" {
		return
	}
	r.depFiles, r.depDirs, r.srcDirs = nil, map[string]string{}, nil
	var driverDirs map[string]string
	if sess != nil {
		r.srcDirs, driverDirs = sess.SourceDirs(), sess.DepDirs()
	}
	var firsts []string // the fetched trees' first segments
	for _, f := range sm.Files() {
		p := f.Path
		if strings.HasPrefix(p, "std/") || isGenPath(p) || filepath.IsAbs(filepath.FromSlash(p)) || path.Base(p) == "pkg.mk" || !strings.HasSuffix(p, ".mk") {
			continue
		}
		var osPath string
		switch {
		case s.srcDirOf(r, p) != "":
			// A dependency whose prefix names no real path, read in place.
			osPath = s.srcDirOf(r, p)
		case isFetchedPath(p):
			dir := s.depsDirOf(r)
			if dir == "" {
				continue
			}
			osPath = filepath.Join(dir, filepath.FromSlash(p))
			if old, err := os.ReadFile(osPath); err != nil || string(old) != f.Text {
				if os.MkdirAll(filepath.Dir(osPath), 0o755) != nil {
					continue
				}
				_ = os.Chmod(osPath, 0o644)
				if os.WriteFile(osPath, []byte(f.Text), 0o444) != nil {
					continue
				}
			}
			first, _, _ := strings.Cut(p, "/")
			firsts = append(firsts, first)
		case strings.HasPrefix(p, "../") || strings.HasPrefix(p, "vendor/"):
			osPath = filepath.Join(r.dir, filepath.FromSlash(p))
		default:
			continue
		}
		r.depFiles = append(r.depFiles, osPath)
	}
	index := s.vendorIndexOf(r.dir)
	urls := s.manifestDepArg(r, "url")
	sources, versions := s.manifestDepArg(r, "source"), s.manifestDepArg(r, "version")
	kits, cols := s.manifestDepArg(r, "kit"), s.manifestDepArg(r, "collection")
	for name, rel := range s.manifestDeps(r) {
		if d := driverDirs[name]; d != "" && (rel != "" || kits[name] != "" || cols[name] != "") {
			r.depDirs[name] = d
			continue
		}
		if kits[name] != "" || cols[name] != "" {
			continue
		}
		if src := sources[name]; src != "" {
			// A source package: vendor/<canonical id> through
			// the index, else its fetched tree `<canonical id>@<hash>/`.
			if cid := index.Source(src, versions[name]); cid != "" {
				if d := filepath.Join(r.dir, "vendor", cid); s.hasDepFileUnder(r, d) {
					r.depDirs[name] = d
					continue
				}
			}
			cid := sourceCIDOf(src, versions[name])
			for _, f := range firsts {
				if strings.HasPrefix(f, cid+"@") {
					r.depDirs[name] = filepath.Join(s.depsDirOf(r), f)
					break
				}
			}
			continue
		}
		cid := index.URL(urls[name])
		if rel != "" {
			cid = s.vendorPathID(index, r.dir, rel)
		}
		if !index.Present() {
			cid = name
		}
		if cid != "" {
			if d := filepath.Join(r.dir, "vendor", cid); s.hasDepFileUnder(r, d) {
				r.depDirs[name] = d
				continue
			}
		}
		if rel != "" {
			continue // an unresolved path dependency gives no snapshot
		}
		// A fetched tree is `<canonical id>@<hash>/`.
		cid = urlCIDOf(urls[name])
		for _, f := range firsts {
			if strings.HasPrefix(f, cid+"@") {
				r.depDirs[name] = filepath.Join(s.depsDirOf(r), f)
				break
			}
		}
	}
}

func (s *Server) hasDepFileUnder(r *root, dir string) bool {
	k := pathKey(dir) + string(filepath.Separator)
	for _, p := range r.depFiles {
		if strings.HasPrefix(pathKey(p), k) {
			return true
		}
	}
	return false
}

// manifestDeps reads the root's pkg.mk for its dependencies: name to
// path ("" for a url dependency).
func (s *Server) manifestDeps(r *root) map[string]string { return s.manifestDepArg(r, "path") }

// manifestDepArg reads the root's pkg.mk for its dependencies: name to
// the string argument arg ("" when the Dep does not write it).
func (s *Server) manifestDepArg(r *root, arg string) map[string]string {
	out := map[string]string{}
	f, ok := s.fileOf(filepath.Join(r.dir, "pkg.mk"))
	if !ok {
		return out
	}
	text := f.text.s
	ct := code(f.toks)
	for k := 0; k+1 < len(ct); k++ {
		if word(text, ct, k) != "Dep" || word(text, ct, k+1) != "(" {
			continue
		}
		end := matching(text, ct, k+1)
		args := map[string]string{}
		for j := k + 2; j+2 <= end; j++ {
			if isIdent(ct, j) && word(text, ct, j+1) == ":" && ct[j+2].Kind == tString {
				if v, err := strconv.Unquote(word(text, ct, j+2)); err == nil {
					args[word(text, ct, j)] = v
				}
			}
		}
		if args["name"] != "" {
			out[args["name"]] = args[arg]
		}
		k = end
	}
	return out
}

// pathDepDir is the path named by a path dependency in dir's manifest.
func pathDepDir(dir, rel string) string {
	p := filepath.FromSlash(rel)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

type scannedVendorIndex struct {
	size int64
	mod  time.Time
	view driver.VendorIndex
}

// vendorIndexOf reuses the driver's parsed rows while the index's size and
// modification time match. Workspace and collection keys are derived at
// lookup time. Only the worker reads or updates this cache.
func (s *Server) vendorIndexOf(dir string) driver.VendorIndex {
	file := filepath.Join(dir, "vendor", "index.txt")
	key := pathKey(file)
	info, err := os.Stat(file)
	if os.IsNotExist(err) {
		delete(s.files.vendor, key)
		return driver.VendorIndex{}
	}
	if c, ok := s.files.vendor[key]; ok && err == nil && c.size == info.Size() && c.mod.Equal(info.ModTime()) {
		return c.view
	}
	view, readErr := driver.ReadVendorIndex(dir)
	if readErr != nil {
		s.logf("%v", readErr)
	} else if err == nil {
		s.files.vendor[key] = scannedVendorIndex{size: info.Size(), mod: info.ModTime(), view: view}
	}
	return view
}

// vendorPathID looks up a path dependency against the current manifests.
func (s *Server) vendorPathID(index driver.VendorIndex, dir, rel string) string {
	cid, err := index.Path(driver.Config{Root: dir, StdDir: s.opt.StdDir, Jobs: s.opt.Jobs, ReadFile: s.bufferText}, rel)
	if err != nil {
		s.logf("resolve vendor path keys for %s: %v", dir, err)
	}
	return cid
}

// sourceCIDOf is a source package's canonical id as the driver forms it
// (internal/driver sourceID): the source's last element made an
// identifier, "_", and 8 hex of SHA-256 over "<source>@v<major>".
func sourceCIDOf(source, version string) string {
	major, _, _ := strings.Cut(version, ".")
	key := source + "@v" + major
	b := []byte(strings.ToLower(path.Base(source)))
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	if len(b) == 0 || b[0] >= '0' && b[0] <= '9' {
		b = append([]byte{'_'}, b...)
	}
	sum := sha256.Sum256([]byte(key))
	return string(b) + "_" + hex.EncodeToString(sum[:4])
}

// urlCIDOf is a url package's canonical id as the driver forms it
// (internal/driver urlCID): the url path's last element without its
// archive extension, made an identifier, "_", and 8 hex of SHA-256 over
// the url.
func urlCIDOf(raw string) string {
	name := "pkg"
	if u, err := url.Parse(raw); err == nil {
		base := path.Base(u.Path)
		for _, ext := range []string{".tar.gz", ".tgz", ".tar", ".zip"} {
			if b, ok := strings.CutSuffix(strings.ToLower(base), ext); ok {
				base = base[:len(b)]
				break
			}
		}
		if base != "" && base != "." && base != "/" {
			name = base
		}
	}
	b := []byte(strings.ToLower(name))
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	if len(b) == 0 || b[0] >= '0' && b[0] <= '9' {
		b = append([]byte{'_'}, b...)
	}
	sum := sha256.Sum256([]byte(raw))
	return string(b) + "_" + hex.EncodeToString(sum[:4])
}

// searchModule are the declarations of one module of the package or of
// a dependency (`util.src` is the module src of the dependency util).
func (s *Server) searchModule(r *root, mod string, pred func(decl) bool) []hit {
	first, rest, _ := strings.Cut(mod, ".")
	if dir, ok := r.depDirs[first]; ok {
		if rest != "" {
			dir = joinModule(dir, rest)
		}
		k := pathKey(dir)
		var out []hit
		for _, h := range s.searchPaths(r.depFiles, pred) {
			if pathKey(filepath.Dir(h.f.path)) == k {
				out = append(out, h)
			}
		}
		return out
	}
	k := pathKey(joinModule(r.dir, mod))
	var out []hit
	for _, h := range s.search(r, pred) {
		if pathKey(filepath.Dir(h.f.path)) == k {
			out = append(out, h)
		}
	}
	return out
}

// srcDirOf is the file a SourceMap path names when it starts with a prefix of
// r.srcDirs, else "".
func (s *Server) srcDirOf(r *root, p string) string {
	best := ""
	for prefix := range r.srcDirs {
		if strings.HasPrefix(p, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best == "" {
		return ""
	}
	return filepath.Join(r.srcDirs[best], filepath.FromSlash(strings.TrimPrefix(p, best)))
}
