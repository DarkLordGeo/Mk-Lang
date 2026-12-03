// Why: test fixtures need the same names and suffixes as the compiler.
// What: PreludeNames, ManifestFields and ExeSuffix.
// How: read the driver's canonical data without exposing writable slices.

package driver

import (
	"slices"

	pkgmanifest "mk/internal/manifest"
	"mk/internal/types"
)

// PreludeNames returns the prelude names in reference order.
func PreludeNames() []string { return slices.Clone(preludeNames) }

// ManifestFields returns the base pkg.Package fields in reference order.
func ManifestFields() []string { return pkgmanifest.PackageFields() }

// ExeSuffix returns ".exe" for a Windows target and "" otherwise.
func ExeSuffix(target types.Target) string { return exeSuffix(target) }
