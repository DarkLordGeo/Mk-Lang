// Why: the driver exposes a decoded manifest to its callers.
// What: aliases for the manifest model, decoder view and std.pkg names.
// How: the driver uses the manifest package's types directly through aliases.

package driver

import pkgmanifest "mk/internal/manifest"

type (
	Manifest   = pkgmanifest.Manifest
	Bin        = pkgmanifest.Bin
	TargetSel  = pkgmanifest.TargetSel
	ModuleSel  = pkgmanifest.ModuleSel
	CImport    = pkgmanifest.CImport
	CSource    = pkgmanifest.CSource
	AsmSource  = pkgmanifest.AsmSource
	Link       = pkgmanifest.Link
	Dep        = pkgmanifest.Dep
	Collection = pkgmanifest.Collection
	cview      = pkgmanifest.ConstView
)

const (
	pkgModule = pkgmanifest.PkgModule
	pkgDir    = pkgmanifest.PkgDir
)
