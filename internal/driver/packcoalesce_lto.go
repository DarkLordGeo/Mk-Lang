// Why: distributed COFF ThinLTO starts a clang backend for each uncached
// bitcode module, so packing controls process count as well as compile size.
// What: the bucket budget and super-pack cut factor for COFF ThinLTO.
// How: keep the policy independent of the worker pool so -j changes only
// scheduling, not pack membership or executable bytes.

package driver

import "mk/internal/types"

const (
	// Eight buckets limit cold clang launches while retaining cache hits after a leaf edit.
	coffThinLTOBuckets   = 8
	coffThinLTOCutFactor = 32
)

func (w *world) useCOFFThinLTOPacks() bool {
	c := &w.cfg
	return c.Target.Arch == types.ArchX64 && c.Target.OS == types.OSWindows && c.Profile.Optimized() &&
		c.Backend != BackendNative && !w.nativeObjects && !c.LTOOff && !c.Tune.FatLTO
}
