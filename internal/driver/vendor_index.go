// Why: a build that reads vendor/ must find each dependency's copy without
// fetching, and the mapping must be a plain, reviewable file.
//
// What: vendor/index.txt (vendorIndexFile): vendorEntry, vendorIndex with
// readVendorIndex, lookup, lookupSource and text, depPkg.vendorKey, and
// the read-only VendorIndex view for editor lookups.
//
// How: one sorted line per package of the build list, `<source or path>
// v<version> <canonical id> tree-sha256:<hex>`. A path package's line names
// its directory key in a kit or collection, or its path relative to the
// workspace root with "/". A url package's line names its url and a source
// package's its source and version. A package with no version writes
// "-" in the version field. A build finds a package by that key (a source
// package by its source and major) and reads vendor/<canonical id>/.

package driver

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mk/internal/fetch"
)

// vendorIndexFile is the index's name in vendor/.
const vendorIndexFile = "index.txt"

// vendorEntry is one line of vendor/index.txt.
type vendorEntry struct {
	key, version, cid string
	hash              fetch.TreeHash
}

// vendorIndex is a read vendor/index.txt; the zero value is empty.
type vendorIndex struct{ entries []vendorEntry }

// readVendorIndex reads dir's index.txt: an empty index when there is none.
func readVendorIndex(dir string) (*vendorIndex, error) {
	b, err := os.ReadFile(filepath.Join(dir, vendorIndexFile))
	if os.IsNotExist(err) {
		return &vendorIndex{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseVendorIndex(b, true)
}

func parseVendorIndex(b []byte, strict bool) (*vendorIndex, error) {
	vi := &vendorIndex{}
	for i, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, " ")
		if len(f) != 4 {
			if strict {
				return nil, fmt.Errorf("line %d: want four fields: source or path, version, canonical id, tree hash", i+1)
			}
			continue
		}
		h, ok := fetch.ParseTreeHash(f[3])
		if !ok || !canonicalIDForm(f[2]) {
			if strict {
				return nil, fmt.Errorf("line %d: %q is not a canonical id and tree-sha256 hash", i+1, f[2]+" "+f[3])
			}
			continue
		}
		v := strings.TrimPrefix(f[1], "v")
		vi.entries = append(vi.entries, vendorEntry{key: f[0], version: v, cid: f[2], hash: h})
	}
	return vi, nil
}

// VendorIndex is an immutable view of a package's vendor/index.txt.
// A zero value represents an absent or empty index.
type VendorIndex struct {
	present bool
	rows    *vendorIndex
	sources map[string]vendorEntry
	urls    map[string]string // canonical id to redacted key
}

// ReadVendorIndex reads the index under package dir, skipping malformed rows.
// The view depends only on the index file, not on any manifest.
func ReadVendorIndex(dir string) (VendorIndex, error) {
	file := filepath.Join(dir, "vendor", vendorIndexFile)
	b, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return VendorIndex{}, nil
	}
	if err != nil {
		return VendorIndex{present: true}, fmt.Errorf("read vendor index: %w", err)
	}
	if strings.TrimSpace(string(b)) == "" {
		return VendorIndex{}, nil
	}
	rows, _ := parseVendorIndex(b, false)
	idx := VendorIndex{present: true, rows: rows, sources: map[string]vendorEntry{}, urls: map[string]string{}}
	for _, e := range rows.entries {
		if v, ok := parseSemver(e.version); ok {
			key := sourceMajor(e.key, v)
			if _, cid := sourceID(e.key, v); e.cid == cid {
				if _, seen := idx.sources[key]; !seen {
					idx.sources[key] = e
				}
				continue
			}
		}
		if strings.Contains(e.key, "://") {
			idx.urls[e.cid] = e.key
		}
	}
	return idx, nil
}

// Present reports whether this index is non-empty. Even a malformed index
// takes precedence over the legacy vendor/<name> layout.
func (idx VendorIndex) Present() bool { return idx.present }

// Path returns the canonical id for a plain path dependency of cfg.Root,
// or "" on a miss. Derive its identity from the current manifests, without
// walking any dependencies or cleaning any stored index key.
func (idx VendorIndex) Path(cfg Config, rel string) (string, error) {
	if rel == "" || idx.rows.empty() {
		return "", nil
	}
	s, err := NewSession(cfg)
	if err != nil {
		return "", err
	}
	w := newWorld(s.cfg)
	s.w = w
	std := w.stdTree()
	ms := w.newManifestStep(std)
	if _, ds := ms.load(std, stdLayout.Manifest, ""); len(ds) > 0 {
		return "", &diagError{ds: ds}
	}
	dir := s.root.dir
	man, ds := ms.load(w.diskTree(dir, s.root.prefix), "pkg.mk", "main")
	if len(ds) > 0 {
		return "", &diagError{ds: ds}
	}
	if man == nil {
		return "", nil
	}
	dw := &depWalk{s: s, ms: ms, rootDir: dir, wsRoot: dir, loaded: map[string]*Manifest{}}
	grantMan := man
	if ws := dw.findWorkspace(man); len(dw.diags) > 0 {
		return "", &diagError{ds: dw.diags}
	} else if ws != nil {
		dw.wsRoot, grantMan = ws.dir, ws.man
	}
	dw.collections = dw.buildCollections(grantMan)
	d := Dep{Path: rel}
	loc, _ := dw.locate(d, dir, "")
	p := depPkg{key: loc.key}
	if p.key == "" {
		_, p.rel = dw.identityOf(d, dir)
	}
	e, ok := idx.rows.lookup(&p)
	if !ok {
		return "", nil
	}
	name := e.cid[:strings.LastIndexByte(e.cid, '_')]
	if e.cid != canonicalID(name, foldPath(p.vendorKey())) {
		return "", nil
	}
	return e.cid, nil
}

// Source returns the canonical id for a source at the requested major and
// at least the requested version, or "".
func (idx VendorIndex) Source(source, version string) string {
	if v, ok := parseSemver(version); ok {
		e := idx.sources[sourceMajor(source, v)]
		if have, ok := parseSemver(e.version); ok && compareSemver(have, v) >= 0 {
			return e.cid
		}
	}
	return ""
}

// URL returns the canonical id for the dependency URL, or "". The key on
// disk omits credentials but the canonical id hashes the full URL.
func (idx VendorIndex) URL(raw string) string {
	if len(idx.urls) == 0 || raw == "" {
		return ""
	}
	id := urlCID(raw)
	if idx.urls[id] == redactURL(raw) {
		return id
	}
	return ""
}

// canonicalIDForm reports whether s has a canonical id's form,
// `<identifier>_<8 lower hex>`, so it is one directory name under vendor/
// and never a reserved first segment such as std.
func canonicalIDForm(s string) bool {
	i := strings.LastIndexByte(s, '_')
	if i <= 0 || !isHex(s[i+1:], 8) || !validDepName(s[:i]) {
		return false
	}
	return !slices.Contains(reservedSegments, s) && s != "main"
}

// empty reports whether the index has no line (no index.txt: the older
// vendor/<name> layout, or no vendor/).
func (vi *vendorIndex) empty() bool { return vi == nil || len(vi.entries) == 0 }

// hasKey reports whether the index holds a path/dir entry matching key
// (case-folded on Windows).
func (vi *vendorIndex) hasKey(key string) bool {
	if vi == nil || key == "" {
		return false
	}
	fk := foldPath(key)
	for _, e := range vi.entries {
		if e.key == key || foldPath(e.key) == fk {
			return true
		}
	}
	return false
}

// lookup is the entry of p's identity.
func (vi *vendorIndex) lookup(p *depPkg) (vendorEntry, bool) {
	if vi == nil {
		return vendorEntry{}, false
	}
	key := p.vendorKey()
	url := strings.HasPrefix(p.identity, "url ")
	for _, e := range vi.entries {
		if url && key != strings.Fields(p.identity)[1] && e.cid != urlCID(strings.Fields(p.identity)[1]) {
			continue // a redacted key: the canonical id tells two urls apart
		}
		if e.key == key || (p.rel != "" || p.key != "") && foldPath(e.key) == foldPath(key) {
			return e, true
		}
	}
	return vendorEntry{}, false
}

// lookupSource is the entry of a source package of the given major: its
// line names the source and a version of that major (two majors of one
// source are two lines).
func (vi *vendorIndex) lookupSource(source string, major uint64) (vendorEntry, bool) {
	if vi == nil {
		return vendorEntry{}, false
	}
	for _, e := range vi.entries {
		if v, ok := parseSemver(e.version); ok && e.key == source && v.Major == major {
			return e, true
		}
	}
	return vendorEntry{}, false
}

// vendorKey is p's first field in vendor/index.txt: its directory relative
// to the workspace root, its source, or its url without its credentials
// (redactURL; vendor/ is committed).
func (p *depPkg) vendorKey() string {
	if p.key != "" {
		return p.key
	}
	if p.rel != "" {
		return p.rel
	}
	if p.source != "" {
		return p.source
	}
	return redactURL(strings.Fields(p.identity)[1])
}

// text is the index's content, sorted by key, then version (two majors of
// one source).
func (vi *vendorIndex) text() string {
	es := slices.Clone(vi.entries)
	slices.SortFunc(es, func(a, b vendorEntry) int {
		if c := strings.Compare(a.key, b.key); c != 0 {
			return c
		}
		av, _ := parseSemver(a.version)
		bv, _ := parseSemver(b.version)
		return compareSemver(av, bv)
	})
	var b strings.Builder
	for _, e := range es {
		v := "-"
		if e.version != "-" && e.version != "" {
			v = "v" + e.version
		}
		fmt.Fprintf(&b, "%s %s %s %s\n", e.key, v, e.cid, e.hash)
	}
	return b.String()
}
