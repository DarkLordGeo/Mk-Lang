// Why: pkg.Select and pkg.Dep are specific to the targets they name.
// What: TargetSel.Matches, TargetSel.Label and Dep.Covers.
// How: match the selector's OS and architecture against mk's target name.

package manifest

import (
	"strings"

	"mk/internal/types"
)

// Matches reports whether the selection applies to the build for t.
func (s TargetSel) Matches(t types.Target) bool { return covers(s.OS, s.Arch, t) }

// Label names the selection in messages: its OS, or the target name its
// architecture and OS spell ("aarch64-linux").
func (s TargetSel) Label() string {
	if s.Arch == "" {
		return s.OS
	}
	return s.Arch + "-" + s.OS
}

// Covers reports whether the dependency joins the build for t.
func (d Dep) Covers(t types.Target) bool { return covers(d.OS, d.Arch, t) }

// covers tests the first and last parts of the target name. Empty parts of
// the selector match every architecture or OS, respectively.
func covers(os, arch string, t types.Target) bool {
	if os != "" && os != t.Name[strings.LastIndexByte(t.Name, '-')+1:] {
		return false
	}
	if arch == "" {
		return true
	}
	name, _, _ := strings.Cut(t.Name, "-")
	return arch == name
}
