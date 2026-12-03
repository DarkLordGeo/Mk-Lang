// Why: a decoded pkg.mk is shared by package loading and its consumers.
// What: the manifest model, std.pkg names, and the base package field order.
// How: plain values hold the decoder's results without depending on a session.

package manifest

import (
	"mk/internal/source"
	"mk/internal/types"
)

// Manifest is a decoded pkg.mk.
type Manifest struct {
	Name          string
	Bins          []Bin       // name order
	UnsafeModules []string    // package-relative directories, "/" separators
	Targets       []TargetSel // the targets field: per-OS module directories
	// Deps are the pkg.Dep values, in the list's order.
	Deps []Dep
	// CImports, CSources and AsmSources are the C fields, in the lists'
	// order.
	CImports   []CImport
	CSources   []CSource
	AsmSources []AsmSource
	// Links are the pkg.Link values, in the list's order; empty when the
	// field is `links: []` or this std.pkg has no such field.
	Links []Link
	// Mk, TestDeps, UnsafeDeps, Members and Replace are the newest fields
	// at the end of pkg.Package (doc/packages.md), each read by name, so a
	// std.pkg without one decodes it empty: the oldest mk that builds the
	// package ("" for none), the test-only dependencies, the fetched
	// packages granted unsafe code, the workspace's member directories and
	// the sources replaced in the whole build. Members and Replace are
	// read in the root manifest only.
	Mk          string
	TestDeps    []Dep
	UnsafeDeps  []string
	Members     []string
	Replace     []Dep
	Collections []Collection
	// Deferred are the fields with a non-empty value that this build does
	// not support; each draws E0202. No field is deferred.
	Deferred []string
	// Fields maps a field path to the hash of its value's canonical text
	// (ReadPkg); read by key only.
	Fields map[string]source.Hash
	Span   source.Span // the const Package item
	// Spans holds the source span of every field path the initializer writes
	// as a literal (a named argument, an array element), for the validation
	// diagnostics; SpanOf falls back to the nearest enclosing path, then to
	// Span.
	Spans map[string]source.Span
	// BinSrc is each bin's index in the value's list, parallel to Bins
	// (which is in name order), so a bin's field path is bins[<index>].
	BinSrc []int
	// ExtraSkip lists resolved kit, collection and path packages inside
	// this package. The module walk forms no module in these directories.
	ExtraSkip []string
}

// Bin is one pkg.Bin. LinkScript and CPU are its link_script and cpu fields: ""
// when the manifest's std.pkg has no such field. Subsystem is
// "console" (or "") or "windows". Kind, ABI and Runtime are the library outputs:
// "" (an executable), "dynamic" or "static", the ABI number ("" is "1"), and
// "" (the Mk runtime) or "none" (sans-runtime C-ABI).
type Bin struct{ Name, Root, LinkScript, CPU, Subsystem, Kind, ABI, Runtime string }

// TargetSel is one pkg.Select: the module directories of the targets with
// one OS and, when Arch is not "", one architecture.
type TargetSel struct {
	OS      string
	Arch    string
	Modules []ModuleSel
}

// ModuleSel is one pkg.Module: an import name and its directory.
type ModuleSel struct{ Name, Dir string }

// CImport is one pkg.CImport (its import path and macros); Field is its
// field path, c_imports[<index>]. IncludeDirs are package-relative, as
// written.
type CImport struct {
	Name                     string
	Headers, Defines, Macros []string
	Vendor                   bool
	IncludeDirs              []string
	SDK                      bool // the headers are read with the host's SDK
	Field                    string
}

// CSource is one pkg.CSource: a package-relative .c file and its flags.
type CSource struct {
	Path  string
	Flags []string
	Field string
}

// AsmSource is one pkg.AsmSource: a package-relative .s or .S file and the
// target it is assembled for ("" for every target).
type AsmSource struct {
	Path, Target, Field string
}

// Link is one pkg.Link: a library the package's extern functions
// resolve to, for one target. Field is its field path, links[<index>].
type Link struct{ Name, Kind, Path, Target, Field string }

// Dep is one pkg.Dep: exactly one of Path, URL, Source, Kit and Collection
// set, Hash with URL, Version exactly with Source. Field is its
// field path, deps[<index>] (or test_deps[<index>], replace[<index>]). OS
// and Arch name the targets whose build it joins, "" for every one.
type Dep struct{ Name, Path, URL, Hash, Source, Version, Kit, Collection, OS, Arch, Field string }

// Collection is one pkg.Collection: a named directory holding packages.
type Collection struct{ Name, Path, Field string }

// PackageFields returns a fresh list of the base pkg.Package fields in
// reference order. The driver treats links as empty when std.pkg lacks it.
func PackageFields() []string {
	return []string{"name", "bins", "deps", "c_sources", "c_imports", "asm_sources", "targets",
		"unsafe_modules", "links"}
}

const (
	PkgModule = "std.pkg" // std.pkg's import path
	PkgDir    = "pkg"     // std.pkg's directory in std
)

// ConstView is a value inside an interned const: the const and the offset of
// the value in its bytes (an element of a [N]T pointee).
type ConstView struct {
	Value types.ConstValue
	Base  uint64
}
