// Why: a pkg.Dep with an os or an arch joins the build of the targets it
// covers only, while the resolution, pkg.sum and mk vendor stay the same on
// every target; the build's dependencies are the resolved graph narrowed to
// the target.
//
// What: targetDeps and localNamesFor.
//
// How: the resolution walks every Dep (deps_walk.go). targetDeps then keeps
// the packages reached from the root through local names some covering Dep
// binds, in the walk's build order, and narrows each kept package's local
// names the same way, so a name whose Deps all name other targets is not
// importable and its package, reached by no other name, forms no build.

package driver

import (
	"slices"

	"mk/internal/types"
)

// targetDeps narrows the resolved dependencies (order, in build order, with
// the root manifest root and its local names rootLocal) to the build for t.
// It returns the packages kept, in order's order, and the root's local
// names for t; each kept package's local field is set to its names for t.
func targetDeps(t types.Target, order []*depPkg, rootLocal map[string]*depPkg, root *Manifest) ([]*depPkg, map[string]*depPkg) {
	if root == nil {
		return order, rootLocal
	}
	outRoot := localNamesFor(t, root, rootLocal)
	kept := map[*depPkg]bool{}
	var queue []*depPkg
	for _, p := range outRoot {
		queue = append(queue, p)
	}
	for len(queue) > 0 {
		p := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if kept[p] {
			continue
		}
		kept[p] = true
		if p.man != nil {
			p.local = localNamesFor(t, p.man, p.local)
		}
		for _, q := range p.local {
			queue = append(queue, q)
		}
	}
	out := slices.DeleteFunc(slices.Clone(order), func(p *depPkg) bool { return !kept[p] })
	return out, outRoot
}

// localNamesFor is local, the local names man's Deps and test_deps bound,
// without each name whose every Dep names targets other than t.
func localNamesFor(t types.Target, man *Manifest, local map[string]*depPkg) map[string]*depPkg {
	out := make(map[string]*depPkg, len(local))
	for name, p := range local {
		named, covered := false, false
		for _, d := range man.Deps {
			if d.Name == name {
				named, covered = true, covered || d.covers(t)
			}
		}
		for _, d := range man.TestDeps {
			if d.Name == name {
				named, covered = true, covered || d.covers(t)
			}
		}
		if !named || covered {
			out[name] = p
		}
	}
	return out
}
