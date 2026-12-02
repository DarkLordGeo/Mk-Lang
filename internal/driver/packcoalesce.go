// Why: spawning a separate clang process per fine-grained mono.Pack dominates
// clean and release builds on Windows (CreateProcess + driver startup + one
// ThinLTO backend process per bitcode object). Coalescing small packs into a
// bounded number of deterministic compile packs slashes process spawns and
// ThinLTO import fan-out without breaking incremental edit locality, module
// isolation for small programs, or warm/cold byte-identity.
//
// What: world.coalescePacks, which merges large user modules into size-capped
// super-packs and buckets small std and user modules.
//
// How: the grouping depends on the sorted mono.Partition output, the build
// configuration, module paths, and types.Module.Imports (never cache state,
// GOMAXPROCS, or file paths):
//   - Std packs stay separate from user packs. Only small non-runtime std
//     modules share buckets. The rest merge within each module, up to
//     maxStdPackOps.
//   - Large user modules (total ops > maxBucketModOps, such as a hub Main)
//     keep their own packs isolated, with coarser name-based cuts and an ops cap.
//     Native dev super-packs separate asm bodies so fallback stays local.
//   - Small user modules keep their original packs when the build has at most
//     userCoalesceThreshold user packs. Otherwise they are stratified into
//     two tiers using types.Module.Imports:
//       * shared modules (imported by at least one other small user module)
//       * leaf modules (imported by no other small user module)
//     Separating leaf modules from shared modules guarantees that editing a
//     leaf module never dirties a shared library bitcode pack and therefore
//     never cascades ThinLTO backend cache misses to unrelated modules.
//     Within the leaf tier, when modules have diverse non-std dependencies,
//     siblings sharing a primary dependency hash to the same bucket to shrink
//     cross-bucket ThinLTO imports; otherwise each module hashes by its path.

package driver

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"hash/fnv"
	"slices"
	"strings"

	"mk/internal/iface"
	"mk/internal/mono"
	"mk/internal/types"
)

const (
	// maxStdPackOps caps the merged size of a single std module's pack so a
	// huge std module still splits across workers.
	maxStdPackOps uint64 = 80_000

	// Only std modules strictly below smallStdModOps can share these buckets.
	smallStdModOps = 2_000
	stdPackBuckets = 8

	// userCoalesceThreshold is the user pack count above which small user
	// modules are coalesced into deterministic buckets. Programs at or below
	// this count keep mono.Partition's exact packs.
	userCoalesceThreshold = 16

	// userPackBuckets is the default budget for optimized builds, outside the
	// smaller budget for distributed COFF ThinLTO.
	userPackBuckets = 16

	// devUserPackBuckets is the target bucket count for dev (non-LTO) builds:
	// with direct clang -cc1 invocation, 32 buckets (~1-2 modules each on a
	// 50-module build) slash 1-function edit recompilation while preserving
	// fast clean builds and compact link inputs.
	devUserPackBuckets = 32

	// maxBucketModOps is the maximum total MIR ops of a single user module
	// eligible for cross-module bucketing. Larger modules (e.g. a hub main
	// module or a giant single-module package) stay isolated in their own packs.
	maxBucketModOps uint64 = 4_000

	// maxCoalescedBucketOps caps any hash-bucketed pack (~3 small modules) so
	// birthday collisions never create an oversized straggler bucket that slows
	// clean load balance or 1-module edit recompilation.
	maxCoalescedBucketOps uint64 = 12_000
)

// coalescePacks deterministically merges fine-grained mono.Partition packs
// into fewer compile packs for codegen, clang, and ThinLTO.
func (w *world) coalescePacks(in *mono.Instances, packs []mono.Pack) []mono.Pack {
	if len(packs) == 0 {
		return packs
	}

	packOps := func(pk mono.Pack) uint64 {
		var ops uint64
		for _, fi := range pk.Members {
			ops += uint64(in.List[fi].Ops)
		}
		return ops
	}
	modPath := func(id types.ModuleID) string {
		return w.items.Module(id).Path
	}

	type modGroup struct {
		path  string
		owner types.ModuleID
		packs []mono.Pack
		ops   uint64
	}
	out := make([]mono.Pack, 0, len(packs))
	var stdBuckets [stdPackBuckets][]mono.Pack
	var small []modGroup
	userPackCount := 0
	optimized := w.cfg.Profile.Optimized()
	coffLTO := w.useCOFFThinLTOPacks()
	isolateAsm := !optimized && w.cfg.Backend == BackendNative && w.cfg.Target.Arch == types.ArchX64 &&
		(w.cfg.Target.OS == types.OSWindows || w.cfg.Target.OS == types.OSLinux)
	// mono.Partition sorts packs by owning module, so each module is one run.
	for start := 0; start < len(packs); {
		owner := packs[start].Owner
		end, ops := start, uint64(0)
		for end < len(packs) && packs[end].Owner == owner {
			ops += packOps(packs[end])
			end++
		}
		path, ps := modPath(owner), packs[start:end]
		start = end
		if isStdPath(path) {
			if ops < smallStdModOps && !isolatedStdPack(path) {
				b := modBucket(path, stdPackBuckets)
				stdBuckets[b] = append(stdBuckets[b], ps...)
			} else {
				out = append(out, coalesceSameModule(ps, packOps, maxStdPackOps)...)
			}
			continue
		}
		userPackCount += len(ps)
		if ops > maxBucketModOps {
			if isolateAsm {
				var asm []mono.Pack
				ps, asm = splitAsmPacks(in, ps, path)
				out = append(out, superPacks(in, asm, path, optimized, coffLTO)...)
			}
			out = append(out, superPacks(in, ps, path, optimized, coffLTO)...)
		} else {
			small = append(small, modGroup{path: path, owner: owner, packs: ps, ops: ops})
		}
	}
	for _, ps := range stdBuckets {
		if len(ps) > 0 {
			out = append(out, mergePacks(ps))
		}
	}

	if userPackCount <= userCoalesceThreshold {
		for _, g := range small {
			out = append(out, g.packs...)
		}
	} else {
		targetBuckets := userPackBuckets
		if coffLTO {
			targetBuckets = coffThinLTOBuckets
		} else if !optimized {
			targetBuckets = devUserPackBuckets
		}
		if len(small) <= targetBuckets {
			// Already at or below the bucket budget: emit one pack per small module.
			for _, g := range small {
				out = append(out, mergePacks(g.packs))
			}
		} else {
			// Compute in-degree among small user modules using types.Module.Imports.
			smallSet := make(map[types.ModuleID]bool, len(small))
			for _, g := range small {
				smallSet[g.owner] = true
			}
			inDeg := make(map[types.ModuleID]int, len(small))
			for _, g := range small {
				mod := w.items.Module(g.owner)
				for _, dep := range mod.Imports {
					if smallSet[dep] {
						inDeg[dep]++
					}
				}
			}
			var shared, leaves []modGroup
			for _, g := range small {
				if inDeg[g.owner] > 0 {
					shared = append(shared, g)
				} else {
					leaves = append(leaves, g)
				}
			}

			cappedTier := func(groups [][]modGroup, tier []modGroup, nb int, byParent bool) [][]modGroup {
				if nb <= 0 || len(tier) <= nb {
					for i := range tier {
						groups = append(groups, tier[i:i+1])
					}
					return groups
				}
				// For leaves, optionally key by first non-std dependency when
				// dependencies are diverse enough to spread evenly across nb buckets.
				useParent := false
				parents := make([]string, len(tier))
				if byParent {
					distinct := map[string]bool{}
					for i, g := range tier {
						mod := w.items.Module(g.owner)
						for _, dep := range mod.Imports {
							dp := modPath(dep)
							if !isStdPath(dp) {
								parents[i] = dp
								distinct[dp] = true
								break
							}
						}
					}
					useParent = len(distinct) >= nb
				}
				buckets := make([][]modGroup, nb)
				for i, g := range tier {
					key := g.path
					if useParent && parents[i] != "" {
						key = parents[i]
					}
					b := int(modBucket(key, uint64(nb)))
					buckets[b] = append(buckets[b], g)
				}
				for _, gs := range buckets {
					if len(gs) == 0 {
						continue
					}
					// Split oversized buckets along module boundaries so hash
					// collisions never form a giant straggler pack.
					start := 0
					var curOps uint64
					for i, g := range gs {
						if i > start && curOps+g.ops > maxCoalescedBucketOps {
							groups = append(groups, gs[start:i])
							start, curOps = i, 0
						}
						curOps += g.ops
					}
					groups = append(groups, gs[start:])
				}
				return groups
			}
			cappedLayout := func(budget int) [][]modGroup {
				sharedB, leafB := splitBuckets(len(shared), len(leaves), budget)
				groups := cappedTier(nil, shared, sharedB, false)
				return cappedTier(groups, leaves, leafB, true)
			}

			groups := cappedLayout(targetBuckets)
			// Fewer hash buckets can spill into more packs. Compare the
			// capped layouts, keeping the default on ties. At or below the
			// default budget, the default is already one pack per module,
			// which the narrower layout cannot exceed.
			if coffLTO && len(small) > userPackBuckets {
				if wide := cappedLayout(userPackBuckets); len(wide) <= len(groups) {
					groups = wide
				}
			}
			var pending []mono.Pack
			for _, group := range groups {
				pending = pending[:0]
				for _, g := range group {
					pending = append(pending, g.packs...)
				}
				out = append(out, mergePacks(pending))
			}
		}
	}

	// Deterministic final order by first member's (module path, instance hash),
	// matching mono.Partition's ordering invariant.
	slices.SortFunc(out, func(a, b mono.Pack) int {
		ia, ib := in.List[a.Members[0]], in.List[b.Members[0]]
		return cmp.Or(cmp.Compare(modPath(ia.Owner), modPath(ib.Owner)), bytes.Compare(ia.Key.Hash[:], ib.Key.Hash[:]))
	})
	return out
}

// isolatedStdPack keeps runtime and system layers out of shared std buckets.
func isolatedStdPack(path string) bool {
	if strings.HasPrefix(path, "std.sys") {
		return true
	}
	for _, layer := range [...]string{"std.core", "std.free", "std.raw", "std.rt", "std.runtime", "std.task"} {
		if path == layer || strings.HasPrefix(path, layer+".") {
			return true
		}
	}
	return false
}

// splitAsmPacks keeps the two member streams in partition order so their
// name cuts and size caps are independent. Inline asm (including naked
// bodies) sends the whole pack to LLVM, not just the member that uses it.
func splitAsmPacks(in *mono.Instances, packs []mono.Pack, path string) (plain, asm []mono.Pack) {
	hasAsm := func(fi int) bool { return len(in.List[fi].Body.Asms) != 0 }
	first := slices.IndexFunc(packs, func(pk mono.Pack) bool {
		return slices.ContainsFunc(pk.Members, hasAsm)
	})
	if first < 0 {
		return packs, nil
	}
	plain = slices.Clone(packs[:first])
	for _, pk := range packs[first:] {
		for start := 0; start < len(pk.Members); {
			isAsm := hasAsm(pk.Members[start])
			end := start + 1
			for end < len(pk.Members) && hasAsm(pk.Members[end]) == isAsm {
				end++
			}
			part := packFragment(in, pk, path, start, end)
			if isAsm {
				asm = append(asm, part)
			} else {
				plain = append(plain, part)
			}
			start = end
		}
	}
	return plain, asm
}

func packFragment(in *mono.Instances, pk mono.Pack, path string, start, end int) mono.Pack {
	if start > 0 {
		name := in.List[pk.Members[start]].Key.Hash
		pk.Name = path + "." + hex.EncodeToString(name[:8])
	}
	pk.Members, pk.Instances = pk.Members[start:end], pk.Instances[start:end]
	return pk
}

// superPacks regroups a large module's packs in partition order. It cuts after
// name anchors using a coarser modulus than mono.Partition and before adding
// a member that would exceed the ops cap. An indivisible oversized member
// stays alone. Cap-driven cuts can shift until the next unchanged name cut
// (or the end of the module), but cannot affect packs beyond it.
func superPacks(in *mono.Instances, packs []mono.Pack, path string, optimized, coffLTO bool) []mono.Pack {
	modulus, maxOps := uint64(iface.PackCutModulus*8), uint64(16_000)
	if optimized {
		modulus, maxOps = iface.PackCutModulus*16, 24_000
		if coffLTO {
			modulus = iface.PackCutModulus * coffThinLTOCutFactor
		}
	}
	var out, pending []mono.Pack
	var ops uint64
	flush := func() {
		if len(pending) > 0 {
			out = append(out, mergePacks(pending))
			pending, ops = pending[:0], 0
		}
	}
	for _, pk := range packs {
		start := 0
		take := func(end int) {
			if start == end {
				return
			}
			pending = append(pending, packFragment(in, pk, path, start, end))
			start = end
		}
		for i, fi := range pk.Members {
			inst := &in.List[fi]
			size := uint64(inst.Ops)
			if ops+size > maxOps {
				take(i)
				flush()
			}
			ops += size
			if size > maxOps || binary.BigEndian.Uint64(inst.Key.Hash[24:])%modulus == 0 {
				take(i + 1)
				flush()
			}
		}
		take(len(pk.Members))
	}
	flush()
	return out
}

// splitBuckets divides total buckets proportionally between a and b items,
// giving each non-empty side at least one bucket.
func splitBuckets(a, b, total int) (int, int) {
	if a == 0 {
		return 0, total
	}
	if b == 0 {
		return total, 0
	}
	sa := (total*a + (a+b)/2) / (a + b)
	if sa < 1 {
		sa = 1
	}
	if sa > total-1 {
		sa = total - 1
	}
	return sa, total - sa
}

// coalesceSameModule merges adjacent packs belonging to the same module up to maxOps.
func coalesceSameModule(packs []mono.Pack, packOps func(mono.Pack) uint64, maxOps uint64) []mono.Pack {
	if len(packs) <= 1 {
		return packs
	}
	var out []mono.Pack
	var cur mono.Pack
	var curOps uint64
	hasCur := false
	flush := func() {
		if hasCur {
			out = append(out, cur)
			cur = mono.Pack{}
			curOps = 0
			hasCur = false
		}
	}
	for _, pk := range packs {
		ops := packOps(pk)
		if hasCur && cur.Owner == pk.Owner && curOps+ops <= maxOps {
			cur.Members = append(cur.Members, pk.Members...)
			cur.Instances = append(cur.Instances, pk.Instances...)
			curOps += ops
			continue
		}
		flush()
		cur = mono.Pack{
			Name:      pk.Name,
			Owner:     pk.Owner,
			Members:   slices.Clone(pk.Members),
			Instances: slices.Clone(pk.Instances),
		}
		curOps = ops
		hasCur = true
	}
	flush()
	return out
}

// mergePacks combines non-empty packs (already in mono.Partition order) into
// one pack preserving member order.
func mergePacks(ps []mono.Pack) mono.Pack {
	if len(ps) == 1 {
		return ps[0]
	}
	total := 0
	for _, pk := range ps {
		total += len(pk.Members)
	}
	first := ps[0]
	out := mono.Pack{
		Name:      first.Name,
		Owner:     first.Owner,
		Members:   make([]int, 0, total),
		Instances: make([]iface.PackInstance, 0, total),
	}
	for _, pk := range ps {
		out.Members = append(out.Members, pk.Members...)
		out.Instances = append(out.Instances, pk.Instances...)
	}
	return out
}

// modBucket hashes a key into [0, n) using FNV-1a 64-bit.
func modBucket(key string, n uint64) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64() % n
}
