// Why: the version walk reads only what source manifests state, but a
// fetched source package can reach a source requirement through a url
// package, a kit or a path replacement, which only walking its tree finds;
// and in a workspace the choice spans every member's requirements and the
// manifests they reach, while a build fetches and walks only what its own
// package reaches (deps_workspace.go says what that leaves to the other
// members' builds).
//
// What: the rounds of sources (deps_source.go): memoReader (each version's
// manifest read once per walk), pendingReq and reqKey, chooseFrom and
// walkFault (one run of minimal version selection, its fault placed at a
// Dep), needed (the identities a build fetches), sameChoice, unregister (a
// superseded version leaves the build), settle (binding every source Dep
// once the choice stands), repoint and depField (a kept package a
// superseded version brought in takes a kept Dep as its place) and
// roundFault.
//
// How: each round chooses over the requirements met so far, fetches each
// needed version not fetched yet (in place of an older version of its
// identity), walks it, and collects the source Deps that walk met. When
// those add a requirement that changes the choice, or name an identity not
// fetched, the next round chooses again with them; otherwise the choice
// stands. A requirement once met is never dropped, so each round that does
// not settle adds one, and the rounds end. Packages are walked once and
// kept: settle binds every source Dep met to its identity's chosen version,
// drops the packages only superseded versions reached, and gives a kept
// package a superseded version brought in the place of a kept Dep naming it.

package driver

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// unregister takes p, a fetched version an identity's newer version
// replaces, out of the build. Packages only it reached stay until settle.
func (dw *depWalk) unregister(p *depPkg) {
	delete(dw.byID, p.identity)
	delete(dw.byCID, p.cid)
	dw.order = slices.DeleteFunc(dw.order, func(q *depPkg) bool { return q == p })
}

// settle binds every source Dep in at, in the manifest that wrote it, to the
// fetched chosen version of its identity (src, list), then keeps in the
// build only the packages reachable from the root's local names, from the
// packages the walk met before any chosen version (before) and from the
// chosen versions. A package's names, and the Dep that first brought it in,
// come from the Deps of kept manifests alone.
func (dw *depWalk) settle(at []pendingDep, src map[string]*depPkg, list map[string]*selected, before []*depPkg) {
	bound := func(pd pendingDep) *depPkg {
		v, _ := parseSemver(pd.d.Version)
		id := sourceMajor(pd.d.Source, v)
		p, sel := src[id], list[id]
		if p == nil || sel == nil || p.version != sel.Version.String() {
			return nil
		}
		return p
	}
	for _, pd := range at {
		if p := bound(pd); p != nil {
			pd.local[pd.d.Name] = p
		}
	}
	live := map[*depPkg]bool{}
	var visit func(p *depPkg)
	visit = func(p *depPkg) {
		if p == nil || live[p] {
			return
		}
		live[p] = true
		for _, q := range p.local {
			visit(q)
		}
	}
	for _, p := range dw.rootLocal {
		visit(p)
	}
	for _, p := range before {
		visit(p)
	}
	for _, id := range sortedIdentities(list) {
		if p := src[id]; p != nil && p.version == list[id].Version.String() {
			visit(p)
		}
	}
	for _, p := range dw.order {
		if !live[p] {
			delete(dw.byID, p.identity)
			delete(dw.byCID, p.cid)
		}
	}
	dw.order = slices.DeleteFunc(dw.order, func(p *depPkg) bool { return !live[p] })
	for _, pd := range at {
		p := bound(pd)
		if p == nil || pd.owner != nil && !live[pd.owner] {
			continue
		}
		if p.viaMan == nil {
			p.parent, p.viaMan, p.via = pd.owner, pd.man, pd.d.Field
		}
		if !slices.Contains(p.names, pd.d.Name) {
			p.names = append(p.names, pd.d.Name)
		}
	}
	dw.repoint(live)
}

// repoint gives each kept package that a superseded version brought in
// (its parent is not live) the first Dep naming it in a breadth-first walk
// of the kept packages from the root's local names: its parent, the Dep's
// manifest and field, and the Dep's name, so E0215 and the other faults
// reported at the root's Dep name one of the build.
func (dw *depWalk) repoint(live map[*depPkg]bool) {
	type place struct {
		parent *depPkg
		man    *Manifest
		field  string
		name   string
	}
	first := map[*depPkg]place{}
	var queue []*depPkg
	visit := func(holder *depPkg, man *Manifest, local map[string]*depPkg) {
		for _, n := range slices.Sorted(maps.Keys(local)) {
			q := local[n]
			if _, seen := first[q]; seen || !live[q] || q == holder {
				continue
			}
			first[q] = place{holder, man, depField(man, n), n}
			queue = append(queue, q)
		}
	}
	visit(nil, dw.root, dw.rootLocal)
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		visit(h, h.man, h.local)
	}
	for _, p := range dw.order {
		if p.parent == nil || live[p.parent] {
			continue
		}
		if f, ok := first[p]; ok {
			p.parent, p.viaMan, p.via, p.name = f.parent, f.man, f.field, f.name
		} else {
			p.parent, p.viaMan, p.via = nil, nil, "" // no root name reaches it: reported at the root's deps
		}
	}
}

// depField is the field path of man's Dep whose local name is name, "deps"
// when none is.
func depField(man *Manifest, name string) string {
	for _, d := range append(slices.Clone(man.Deps), man.TestDeps...) {
		if d.Name == name {
			return d.Field
		}
	}
	return "deps"
}

// memoReader is readManifest with each version read once: a later round
// reads nothing again, from the network or the cache.
func (dw *depWalk) memoReader() readManifest {
	type read struct {
		m   *Manifest
		err error
	}
	got := map[string]read{}
	return func(source string, v semver) (*Manifest, error) {
		key := source + "@" + v.String()
		if r, ok := got[key]; ok {
			return r.m, r.err
		}
		m, err := dw.readManifest(source, v)
		got[key] = read{m, err}
		return m, err
	}
}

// pendingReq is pd's requirement, stated by the nearest source package
// above the manifest that wrote it ("" when none is: the root's own).
func pendingReq(pd pendingDep) requirement {
	v, _ := parseSemver(pd.d.Version)
	by := ""
	for p := pd.owner; p != nil; p = p.parent {
		if p.source != "" {
			by = p.source + "@" + p.version
			break
		}
	}
	return requirement{Source: pd.d.Source, Version: v, By: by}
}

// reqKey is r as a map key.
func reqKey(r requirement) string { return r.Source + "@" + r.Version.String() + " " + r.By }

// chooseFrom runs the version walk from reqs; a fault is a diagnostic at
// the Dep in at whose source it names (at's first otherwise), and nil.
func (dw *depWalk) chooseFrom(reqs []requirement, read readManifest, at []pendingDep) map[string]*selected {
	list, _, err := selectVersionsWith(reqs, read, dw.replacedReqs)
	if len(dw.diags) > 0 {
		return nil // a manifest failed to load
	}
	if err == nil {
		return list
	}
	dw.walkFault(err, at)
	return nil
}

// walkFault records err, a fault of the version walk, as a diagnostic at the
// Dep in at whose source it names, else at at's first (the root's deps
// field when at is empty).
func (dw *depWalk) walkFault(err error, at []pendingDep) {
	if len(dw.diags) > 0 {
		return // a manifest failed to load, and its diagnostics say so
	}
	man, field := dw.root, "deps"
	if len(at) > 0 {
		man, field = at[0].man, at[0].d.Field
	}
	var me *mvsError
	if errors.As(err, &me) {
		// The Dep that names the source and version the failure names, else
		// one that names its source, when one is known.
		i := slices.IndexFunc(at, func(pd pendingDep) bool {
			return strings.Contains(me.Msg, pd.d.Source+" v"+pd.d.Version+":")
		})
		if i < 0 {
			i = slices.IndexFunc(at, func(pd pendingDep) bool { return strings.Contains(me.Msg, pd.d.Source+" ") })
		}
		if i >= 0 {
			man, field = at[i].man, at[i].d.Field
		}
	}
	dw.diags = append(dw.diags, depFail(man, field, reasonOf(err), "%v", err))
}

// needed is the identities of list the build fetches: all of them outside
// a workspace; in one, those the package's own requirements (own) reach
// through the manifests of the versions they name and of the versions
// chosen, so a version only another member needs is chosen, its manifest
// read, and its tree never fetched.
func (dw *depWalk) needed(list map[string]*selected, own []requirement, read readManifest) (map[string]bool, error) {
	out := map[string]bool{}
	if dw.ws == nil {
		for id := range list {
			out[id] = true
		}
		return out, nil
	}
	seen := map[string]bool{}
	queue := slices.Clone(own)
	for len(queue) > 0 {
		r := queue[0]
		queue = queue[1:]
		id := r.identity()
		out[id] = true
		vs := []semver{r.Version}
		if sel := list[id]; sel != nil {
			vs = append(vs, sel.Version)
		}
		for _, v := range vs {
			key := r.Source + "@" + v.String()
			if seen[key] {
				continue
			}
			seen[key] = true
			m, err := read(r.Source, v)
			if err != nil {
				return nil, err
			}
			reqs, err := dw.replacedReqs(m, key)
			if err != nil {
				return nil, err
			}
			queue = append(queue, reqs...)
		}
	}
	return out, nil
}

// sameChoice reports whether a and b choose one version for the same
// identities.
func sameChoice(a, b map[string]*selected) bool {
	if len(a) != len(b) {
		return false
	}
	for id, s := range a {
		t := b[id]
		if t == nil || compareSemver(s.Version, t.Version) != 0 {
			return false
		}
	}
	return true
}

// roundFault is the diagnostic of a requirement walk that does not
// settle, which the requirement bound makes unreachable in practice.
func roundFault(rounds int) error {
	return &mvsError{"fetch", fmt.Sprintf("the version choice did not settle after %d rounds; a requirement graph this large is refused", rounds)}
}
