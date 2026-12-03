// Why: module discovery must leave selected and dependency directories out
// of the package's ordinary walk.
// What: CleanDirs, WalkSkipped and CollectionSubpath.
// How: compute directory names with path operations on the decoded values.

package manifest

import (
	"path"
	"path/filepath"
	"strings"
)

// WalkSkipped is every package directory the walk forms no module in, with
// everything under it: the target-selected directories, vendor, and
// the declared and resolved in-tree dependencies.
func (m *Manifest) WalkSkipped() []string {
	if m == nil {
		return nil
	}
	out := append(m.selectedDirs(), "vendor")
	return append(append(out, m.inTreeDeps()...), m.ExtraSkip...)
}

// selectedDirs is every directory any target selection names.
func (m *Manifest) selectedDirs() []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, sel := range m.Targets {
		for _, ms := range sel.Modules {
			out = append(out, ms.Dir)
		}
	}
	return out
}

// CleanDirs normalizes slash-separated bin roots, unsafe module directories
// and target selection directories before validation. It maps "." to ""
// for the package root and "src/" to "src".
func (m *Manifest) CleanDirs() {
	for i := range m.Bins {
		m.Bins[i].Root = relDir(m.Bins[i].Root)
	}
	for i := range m.UnsafeModules {
		m.UnsafeModules[i] = relDir(m.UnsafeModules[i])
	}
	for i := range m.Targets {
		for j := range m.Targets[i].Modules {
			m.Targets[i].Modules[j].Dir = relDir(m.Targets[i].Modules[j].Dir)
		}
	}
}

// relDir cleans a manifest directory without making an absolute or escaping
// path relative to the package root.
func relDir(s string) string {
	if c := path.Clean(s); c != "." {
		return c
	}
	return ""
}

// inTreeDeps are the package-relative directories of m's path
// dependencies that lie inside the package tree: the walk forms no module
// there (their files are the dependency's).
func (m *Manifest) inTreeDeps() []string {
	if m == nil {
		return nil
	}
	var out []string
	for _, d := range m.Deps {
		if d.Collection != "" {
			// A collection declared in this manifest below the package root.
			for _, c := range m.Collections {
				if c.Name != d.Collection || filepath.IsAbs(c.Path) {
					continue
				}
				if r := relDir(path.Join(filepath.ToSlash(c.Path), CollectionSubpath(d))); r != "" && r != ".." && !strings.HasPrefix(r, "../") {
					out = append(out, r)
				}
			}
			continue
		}
		if d.Path == "" || filepath.IsAbs(d.Path) {
			continue
		}
		if r := relDir(filepath.ToSlash(d.Path)); r != "" && r != ".." && !strings.HasPrefix(r, "../") {
			out = append(out, r)
		}
	}
	return out
}

// CollectionSubpath is the package directory a collection Dep names inside
// its collection: its path, else its name.
func CollectionSubpath(d Dep) string {
	if d.Path != "" {
		return path.Clean(d.Path)
	}
	return d.Name
}
