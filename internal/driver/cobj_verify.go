// Why: MK_CACHE_VERIFY recomputes every cache hit, so a stale C import
// translation or C object is reported and repaired instead of being read.
// What: cobjHit (the stored object a C object lookup found) and
// cimportVerify (the comparison of a stored translation with a fresh one).
// How: under MK_CACHE_VERIFY translateC and cObjectsOf look up as usual but
// recompute anyway; a C object is compared byte for byte by verifyFile,
// which replaces a differing entry, and a translation by the JSON of what
// the store keeps of it (Modules, Shim, ShimFuncs, Stats, FuncLike, Merged,
// FunctionRedirects); a differing translation is saved through the store's
// Replacing view, so the stale entry of the same files is written over. Both
// mismatches are E0000 where "cache verify", reported with the build's
// diagnostics (packLog.verified) while the build goes on with the recomputed
// result.

package driver

import (
	"bytes"
	"encoding/json"
	"fmt"

	"mk/internal/cache"
	"mk/internal/cimport"
	"mk/internal/diag"
	"mk/internal/source"
)

// cobjHit is the stored object a C object lookup found: its key and path.
type cobjHit struct {
	key  source.Hash
	path string
}

// storedTranslation is what the cache keeps of a C import translation.
type storedTranslation struct {
	Modules           []string
	Shim              string
	ShimFuncs         []cimport.ShimFunc
	Stats             []cimport.Stats
	FuncLike          [][]string
	Merged            []map[string]string
	FunctionRedirects map[string]string
}

// cimportVerify is MK_CACHE_VERIFY's comparison of the translation stored
// under the C import key with the one just made: nil when what the cache
// keeps of them is equal, else E0000 with where "cache verify" and what
// "cimport <key>".
func cimportVerify(key source.Hash, stored, fresh *cimport.Result) *diag.Diagnostic {
	keep := func(r *cimport.Result) ([]byte, error) {
		return json.Marshal(storedTranslation{Modules: r.Modules, Shim: r.Shim, ShimFuncs: r.ShimFuncs, Stats: r.Stats,
			FuncLike: r.FuncLike, Merged: r.Merged, FunctionRedirects: r.FunctionRedirects})
	}
	a, aerr := keep(stored)
	b, berr := keep(fresh)
	if aerr == nil && berr == nil && bytes.Equal(a, b) {
		return nil
	}
	return diag.FromInternal(&source.InternalError{Where: "cache verify",
		What: fmt.Sprintf("%s %s: the stored entry differs from the recomputed one", cache.KindCImport, key)})
}
