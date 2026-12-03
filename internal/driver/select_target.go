// Why: a pkg.Select or a pkg.Dep names the targets it applies to by an OS
// and an architecture, and the build for one target must take exactly the
// selections and dependencies that cover it. A misspelled OS or
// architecture must be an error, never a selection that silently matches
// nothing, and two selections must never both cover one target.
//
// What: targetArch, knownTargetOS, knownTargetArch, covers, coveredTargets,
// TargetSel.matches and TargetSel.label, Dep.covers, Session.narrowDeps
// (the build's dependencies for its target), and the manifest decoder's
// checks of these fields (checkTargetPair, checkSelections).
//
// How: the OS and architecture names are the two halves of mk's target
// names (types.AllTargets), so a new target extends both sets with no
// table to keep. A selector covers the targets whose OS is its OS and whose
// architecture is its architecture, "" covering every one.

package driver

import (
	"slices"
	"strconv"
	"strings"

	"mk/internal/types"
)

// targetArch is the first part of a target's name: "x86_64" for
// x86_64-windows.
func targetArch(t types.Target) string {
	arch, _, _ := strings.Cut(t.Name, "-")
	return arch
}

// knownTargetOS reports whether os is the OS part of a supported target's
// name.
func knownTargetOS(os string) bool {
	for _, t := range types.AllTargets() {
		if targetOS(t) == os {
			return true
		}
	}
	return false
}

// knownTargetArch reports whether arch is the architecture part of a
// supported target's name.
func knownTargetArch(arch string) bool {
	for _, t := range types.AllTargets() {
		if targetArch(t) == arch {
			return true
		}
	}
	return false
}

// covers reports whether a selector of os and arch, each "" for every one,
// covers the target t.
func covers(os, arch string, t types.Target) bool {
	return (os == "" || os == targetOS(t)) && (arch == "" || arch == targetArch(t))
}

// coveredTargets is the supported targets os and arch cover, in
// types.AllTargets order.
func coveredTargets(os, arch string) []types.Target {
	var out []types.Target
	for _, t := range types.AllTargets() {
		if covers(os, arch, t) {
			out = append(out, t)
		}
	}
	return out
}

// matches reports whether the selection applies to the build for t.
func (s TargetSel) matches(t types.Target) bool { return covers(s.OS, s.Arch, t) }

// label names the selection in messages: its OS, or the target name its
// architecture and OS spell ("aarch64-linux").
func (s TargetSel) label() string {
	if s.Arch == "" {
		return s.OS
	}
	return s.Arch + "-" + s.OS
}

// covers reports whether the dependency joins the build for t.
func (d Dep) covers(t types.Target) bool { return covers(d.OS, d.Arch, t) }

// narrowDeps narrows the resolved dependencies (s.deps, s.depRoot) to the
// build for the session's target (targetDeps): a package that no Dep
// covering the target reaches is not checked, built or linked, though the
// walk (s.walked and s.walkedLocal, pkg.sum, mk vendor) keeps it. The tests are then
// classified again on what is left (classifyTests, markTestOnly), so a
// package that on this target only a test Dep reaches is test-only here,
// though a plain Dep for another target names it too.
func (s *Session) narrowDeps(pkgT *srcTree, pkgMan *Manifest) {
	s.walkedLocal = make(map[*depPkg]map[string]*depPkg, len(s.walked))
	for _, p := range s.walked {
		s.walkedLocal[p] = p.local // targetDeps sets a new map, never edits this one
	}
	s.deps, s.depRoot = targetDeps(s.cfg.Target, s.deps, s.depRoot, pkgMan)
	dw := &depWalk{order: s.deps, rootLocal: s.depRoot}
	dw.classifyTests(pkgMan)
	dw.markTestOnly(pkgMan, pkgT, s.testing || s.prop)
}

// walkLocal is p's local names as the walk bound them, the same on every
// target (walkedLocal), for the views of the resolution.
func (s *Session) walkLocal(p *depPkg) map[string]*depPkg {
	if l, ok := s.walkedLocal[p]; ok {
		return l
	}
	return p.local
}

// checkTargetPair checks the os and arch of the selector at field path
// path: arch "" or an architecture of a supported target, and with both
// set, at least one supported target with both. A Dep's os (dep) is ""
// or a supported OS; a pkg.Select's os is required and is reported, when
// no target has it, by mk check --all-targets.
func (d *manDecoder) checkTargetPair(os, arch, path string, dep bool) {
	switch {
	case dep && os != "" && !knownTargetOS(os):
		d.fail(path+".os", "invalid", "`%s.os` is %q; it must be \"\" (every OS) or the OS of a target: %s",
			path, os, strings.Join(targetParts(targetOS), ", "))
	case arch != "" && !knownTargetArch(arch):
		d.fail(path+".arch", "invalid", "`%s.arch` is %q; it must be \"\" (every architecture) or one of %s",
			path, arch, strings.Join(targetParts(targetArch), ", "))
	case arch != "" && os != "" && knownTargetOS(os) && len(coveredTargets(os, arch)) == 0:
		d.fail(path+".arch", "invalid", "`%s` names os %q and arch %q, and no target has both", path, os, arch)
	}
}

// targetParts is part (targetOS or targetArch) of every supported target,
// each once, in types.AllTargets order.
func targetParts(part func(types.Target) string) []string {
	var out []string
	for _, t := range types.AllTargets() {
		if p := part(t); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// checkSelections checks the decoded selections of the targets field
// (field path name): each one's os and arch, and that no two cover one
// target. Two selections overlap when they share their OS and their
// architectures are equal or one is "". The later one is reported: at its
// os when neither names an architecture, else at its arch.
func (d *manDecoder) checkSelections(sels []TargetSel, name string) {
	for j, b := range sels {
		p := name + "[" + strconv.Itoa(j) + "]"
		d.checkTargetPair(b.OS, b.Arch, p, false)
		for i := 0; i < j; i++ {
			a := sels[i]
			if a.OS != b.OS || a.Arch != "" && b.Arch != "" && a.Arch != b.Arch {
				continue
			}
			switch {
			case a.Arch == "" && b.Arch == "":
				d.fail(p+".os", "invalid", "target os %s is selected twice", b.OS)
			default:
				both := b.label() // the narrower selection names the targets both cover
				if b.Arch == "" {
					both = a.label()
				}
				d.fail(p+".arch", "invalid", "%s (%s) and %s[%d] (%s) both select for %s; "+
					"one selection at most may cover a target", p, b.label(), name, i, a.label(), both)
			}
			break
		}
	}
}
