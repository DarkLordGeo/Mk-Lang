// Why: pack coalescing must reduce cold work without spreading edits to
// unrelated packs or moving globals out of the packs that own them.
// What: tests of user pack bounds, edit locality, ordering and std isolation.
// How: set instance names and sizes, run the partitioner and coalescer, and
// compare the resulting pack members and cache identities.

package driver

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"mk/internal/iface"
	"mk/internal/mir"
	"mk/internal/mono"
	"mk/internal/source"
	"mk/internal/types"
)

type coalesceMember struct {
	name uint64 // the same number orders the name and selects its cuts
	ops  uint32
}

func coalesceInput(w *world, owner types.ModuleID, members []coalesceMember) (*mono.Instances, []mono.Pack) {
	in := &mono.Instances{}
	for _, m := range members {
		var hash source.Hash
		binary.BigEndian.PutUint64(hash[:8], m.name)
		binary.BigEndian.PutUint64(hash[24:], m.name)
		in.List = append(in.List, mono.Instance{
			Key: mono.Key{Text: fmt.Sprintf("lib.F%d", m.name), Hash: hash}, Owner: owner,
			Body: &mir.Body{}, Ops: m.ops, Content: source.HashString("test.coalesce.content", fmt.Sprint(m.name, "/", m.ops)),
		})
	}
	return in, mono.Partition(&monoEnv{w: w}, in, mono.Options{})
}

func checkCoalescedMembers(t *testing.T, w *world, in *mono.Instances, packs []mono.Pack) {
	t.Helper()
	seen := make([]bool, len(in.List))
	compare := func(a, b int) int {
		x, y := in.List[a], in.List[b]
		return cmp.Or(cmp.Compare(w.items.Module(x.Owner).Path, w.items.Module(y.Owner).Path), source.Hash(x.Key.Hash).Compare(y.Key.Hash))
	}
	for i, p := range packs {
		if len(p.Members) == 0 || len(p.Members) != len(p.Instances) {
			t.Fatalf("pack %q has %d members and %d records", p.Name, len(p.Members), len(p.Instances))
		}
		first := in.List[p.Members[0]]
		if p.Owner != first.Owner || p.Name != w.items.Module(first.Owner).Path+"."+source.Hash(first.Key.Hash).String()[:16] {
			t.Errorf("pack %q does not name its first member %q", p.Name, first.Key.Text)
		}
		if i > 0 && compare(packs[i-1].Members[0], p.Members[0]) >= 0 {
			t.Errorf("pack %q is not after %q in partition order", p.Name, packs[i-1].Name)
		}
		for j, fi := range p.Members {
			if seen[fi] {
				t.Errorf("duplicate member %q", in.List[fi].Key.Text)
			}
			seen[fi] = true
			if j > 0 && compare(p.Members[j-1], fi) >= 0 {
				t.Errorf("pack %q members are not in partition order", p.Name)
			}
			inst := in.List[fi]
			if p.Instances[j] != (iface.PackInstance{Name: inst.Key.Hash, Content: inst.Content}) {
				t.Errorf("pack %q record does not match %q", p.Name, inst.Key.Text)
			}
		}
	}
	for i, ok := range seen {
		if !ok {
			t.Errorf("missing member %q", in.List[i].Key.Text)
		}
	}
}

func coalescedNames(ps []mono.Pack) string {
	var out strings.Builder
	for i, p := range ps {
		if i > 0 {
			out.WriteString(" | ")
		}
		for j, inst := range p.Instances {
			if j > 0 {
				out.WriteByte(',')
			}
			fmt.Fprint(&out, binary.BigEndian.Uint64(inst.Name[24:]))
		}
	}
	return out.String()
}

func TestCoalescePacks_SuperPackBounds(t *testing.T) {
	for _, profile := range []struct {
		p       types.Profile
		cap     uint32
		anchors string
	}{
		{types.Dev, 16_000, "32,64,256 | 288,512 | 544"},
		{types.TestProfile, 16_000, "32,64,256 | 288,512 | 544"},
		{types.Release, 24_000, "32,64,256,288,512 | 544"},
		{types.Checked, 24_000, "32,64,256,288,512 | 544"},
	} {
		t.Run(profile.p.String(), func(t *testing.T) {
			w, mods := makeTestWorldWithProfile([]string{"lib"}, profile.p)
			for _, tc := range []struct {
				name    string
				members []coalesceMember
				want    string
			}{
				{"small", []coalesceMember{{32, 1000}, {64, 1000}, {96, 1000}, {128, 1000}}, "32 | 64 | 96 | 128"},
				{"just-large", []coalesceMember{{32, 1000}, {64, 1000}, {96, 1000}, {128, 1001}}, "32,64,96,128"},
				{"anchors", []coalesceMember{{32, 1000}, {64, 1000}, {256, 1000}, {288, 1000}, {512, 1000}, {544, 1000}}, profile.anchors},
				{"cap-inside-raw-pack", []coalesceMember{{1, profile.cap / 2}, {2, profile.cap / 2}, {3, 1}}, "1,2 | 3"},
				{"oversized-member", []coalesceMember{{1, 1000}, {2, profile.cap + 1}, {3, 1000}, {4, iface.PackSoloOps + 1}, {5, 1000}}, "1 | 2 | 3 | 4 | 5"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					in, raw := coalesceInput(w, mods["lib"], tc.members)
					got := w.coalescePacks(in, raw)
					checkCoalescedMembers(t, w, in, got)
					if text := coalescedNames(got); text != tc.want {
						t.Errorf("packs from %d raw packs: %s, want %s", len(raw), text, tc.want)
					}
				})
			}
		})
	}
}

func coalescedKeys(ps []mono.Pack) []source.Hash {
	var out []source.Hash
	for _, p := range ps {
		out = append(out, iface.PackKey(iface.PackKeyInput{Instances: p.Instances}))
	}
	return out
}

func TestCoalescePacks_SuperPackEditLocality(t *testing.T) {
	prev := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(prev)
	for _, profile := range []struct {
		p   types.Profile
		cut uint64
		cap uint32
	}{{types.Dev, 256, 16_000}, {types.Release, 512, 24_000}} {
		t.Run(profile.p.String(), func(t *testing.T) {
			w, mods := makeTestWorldWithProfile([]string{"lib"}, profile.p)
			cut, q := profile.cut, profile.cap/4
			base := []coalesceMember{{1, q}, {2, 2 * q}, {2 * cut, q}, {2*cut + 1, q}, {3 * cut, q}, {3*cut + 1, q}}
			for _, tc := range []struct {
				name    string
				member  coalesceMember
				changed int
			}{{"grow", coalesceMember{2, 3 * q}, 2}, {"shrink", coalesceMember{2, q}, 1},
				{"insert", coalesceMember{3, 1000}, 2}, {"insert-anchor", coalesceMember{cut, 1000}, 2}} {
				t.Run(tc.name, func(t *testing.T) {
					coalesce := func(members []coalesceMember) []source.Hash {
						in, raw := coalesceInput(w, mods["lib"], members)
						return coalescedKeys(w.coalescePacks(in, raw))
					}
					edited := slices.Clone(base)
					if tc.member.name == 2 {
						edited[1] = tc.member
					} else {
						edited = append(edited, tc.member)
					}
					var wantBefore, wantAfter []source.Hash
					for _, procs := range []int{1, 8} {
						runtime.GOMAXPROCS(procs)
						for run := range 3 {
							before, after := coalesce(base), coalesce(edited)
							if procs == 1 && run == 0 {
								wantBefore, wantAfter = before, after
								changed := 0
								for _, key := range after {
									if !slices.Contains(before, key) {
										changed++
									}
								}
								if changed != tc.changed {
									t.Errorf("edit changed %d packs, want %d", changed, tc.changed)
								}
							} else if !slices.Equal(wantBefore, before) || !slices.Equal(wantAfter, after) {
								t.Errorf("pack keys changed at GOMAXPROCS=%d, run %d", procs, run+1)
							}
						}
					}
				})
			}
		})
	}
}

func TestCoalescePacks_CapSpillStopsAtNameCut(t *testing.T) {
	w, mods := makeTestWorldWithProfile([]string{"lib"}, types.Dev)
	for _, tc := range []struct {
		name                  string
		tail                  []coalesceMember
		wantBefore, wantAfter string
	}{
		{"no-cut", nil, "1,2 | 3,4 | 5,6", "1 | 2,3 | 4,5 | 6"},
		{"next-cut", []coalesceMember{{256, 1}, {257, 8000}, {258, 8000}}, "1,2 | 3,4 | 5,6 | 256 | 257,258", "1 | 2,3 | 4,5 | 6,256 | 257,258"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var members []coalesceMember
			for i := uint64(1); i <= 6; i++ {
				members = append(members, coalesceMember{i, 8000})
			}
			members = append(members, tc.tail...)
			in, raw := coalesceInput(w, mods["lib"], members)
			before := w.coalescePacks(in, raw)
			members[0].ops = 12_000
			in, raw = coalesceInput(w, mods["lib"], members)
			after := w.coalescePacks(in, raw)
			if coalescedNames(before) != tc.wantBefore || coalescedNames(after) != tc.wantAfter {
				t.Errorf("cap spill: [%s] -> [%s], want [%s] -> [%s]", coalescedNames(before), coalescedNames(after), tc.wantBefore, tc.wantAfter)
			}
			if tc.tail != nil && coalescedKeys(before)[len(before)-1] != coalescedKeys(after)[len(after)-1] {
				t.Error("cap spill changed a pack after the name cut")
			}
		})
	}
}

func TestCoalescePacks_NativeAsmStreamBounds(t *testing.T) {
	members := []coalesceMember{{1, 8000}, {2, 8000}, {3, 8000}, {4, 8000}, {5, 1}, {6, 1}, {256, 1}, {257, 1}, {258, 1}}
	for _, tc := range []struct {
		name    string
		target  types.Target
		profile types.Profile
		backend BackendMode
		want    string
	}{
		{"native-coff", types.X86_64Windows, types.Dev, BackendNative, "1,3 | 2,4 | 5,256 | 6,257 | 258"},
		{"native-elf", types.X86_64Linux, types.Dev, BackendNative, "1,3 | 2,4 | 5,256 | 6,257 | 258"},
		{"llvm-dev", types.X86_64Windows, types.Dev, BackendLLVM, "1,2 | 3,4 | 5,6,256 | 257,258"},
		{"native-release", types.X86_64Windows, types.Release, BackendNative, "1,2,3 | 4,5,6,256,257,258"},
		{"native-arm64-fallback", types.Aarch64Linux, types.Dev, BackendNative, "1,2 | 3,4 | 5,6,256 | 257,258"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, mods := makeTestWorldWithProfile([]string{"lib"}, tc.profile)
			w.cfg.Target, w.cfg.Backend = tc.target, tc.backend
			in, raw := coalesceInput(w, mods["lib"], members)
			for _, i := range []int{0, 2, 4, 6, 8} {
				in.List[i].Body.Asms = []mir.Asm{{}}
			}
			got := w.coalescePacks(in, raw)
			checkCoalescedMembers(t, w, in, got)
			if names := coalescedNames(got); names != tc.want {
				t.Errorf("got [%s], want [%s]", names, tc.want)
			}
		})
	}
}

func makeTestWorldWithMods(paths []string) (*world, map[string]types.ModuleID) {
	return makeTestWorldWithProfile(paths, types.Release)
}

func makeTestWorldWithProfile(paths []string, prof types.Profile) (*world, map[string]types.ModuleID) {
	w := newWorld(Config{Jobs: 4, Profile: prof})
	ids := make(map[string]types.ModuleID, len(paths))
	for _, p := range paths {
		ids[p] = w.items.AddModule(&types.Module{Path: p, Std: isStdPath(p)})
	}
	return w, ids
}

func makeSynthInstances(mods map[string]types.ModuleID, specs []struct {
	mod   string
	count int
	ops   uint32
}) (*mono.Instances, []mono.Pack) {
	in := &mono.Instances{}
	var packs []mono.Pack
	for _, sp := range specs {
		mid := mods[sp.mod]
		var pk mono.Pack
		for i := range sp.count {
			idx := len(in.List)
			name := fmt.Sprintf("%s.F%04d", sp.mod, i)
			h := source.HashString("test.coalesce.name", name)
			c := source.HashString("test.coalesce.content", name)
			in.List = append(in.List, mono.Instance{
				Key:     mono.Key{Text: name, Hash: h},
				Owner:   mid,
				Body:    &mir.Body{},
				Ops:     sp.ops,
				Content: c,
			})
			// Split every 20 functions to simulate mono.Partition sub-module cuts.
			if len(pk.Members) == 0 {
				pk = mono.Pack{Name: sp.mod + "." + h.String()[:16], Owner: mid}
			}
			pk.Members = append(pk.Members, idx)
			pk.Instances = append(pk.Instances, iface.PackInstance{Name: h, Content: c})
			if len(pk.Members) == 20 {
				packs = append(packs, pk)
				pk = mono.Pack{}
			}
		}
		if len(pk.Members) > 0 {
			packs = append(packs, pk)
		}
	}
	return in, packs
}

func TestCoalescePacks_StdAndSmallPrograms(t *testing.T) {
	t.Parallel()
	w, mods := makeTestWorldWithMods([]string{"std.core", "std.sys", "lib", "main"})
	in, packs := makeSynthInstances(mods, []struct {
		mod   string
		count int
		ops   uint32
	}{
		{"std.core", 45, 50}, // 3 packs -> 1 std.core pack
		{"std.sys", 65, 50},  // 4 packs -> 1 std.sys pack
		{"lib", 25, 40},      // 2 user packs (<= threshold) -> kept verbatim
		{"main", 5, 40},      // 1 user pack (<= threshold) -> kept verbatim
	})
	got := w.coalescePacks(in, packs)
	// Expect 1 std.core + 1 std.sys + 2 lib + 1 main = 5 packs.
	if len(got) != 5 {
		t.Fatalf("got %d packs, want 5", len(got))
	}
	// Verify std.core and std.sys never mixed with each other or with user packs.
	for _, pk := range got {
		firstStd := isStdPath(w.items.Module(in.List[pk.Members[0]].Owner).Path)
		firstMod := in.List[pk.Members[0]].Owner
		for _, fi := range pk.Members {
			owner := in.List[fi].Owner
			if isStdPath(w.items.Module(owner).Path) != firstStd {
				t.Fatalf("pack %s mixes std and non-std members", pk.Name)
			}
			if firstStd && owner != firstMod {
				t.Fatalf("std pack %s mixes %s and %s", pk.Name, w.items.Module(firstMod).Path, w.items.Module(owner).Path)
			}
		}
	}
}

func TestCoalescePacks_LargeBuildEditLocality(t *testing.T) {
	t.Parallel()
	paths := []string{"std.core", "std.rt", "std.sys", "main"}
	for i := range 50 {
		paths = append(paths, fmt.Sprintf("m%d", i))
	}
	w, mods := makeTestWorldWithMods(paths)
	specs := []struct {
		mod   string
		count int
		ops   uint32
	}{
		{"std.core", 40, 50},
		{"std.rt", 40, 50},
		{"std.sys", 60, 50},
		{"main", 1, 8000}, // large hub module -> stays isolated
	}
	for i := range 50 {
		specs = append(specs, struct {
			mod   string
			count int
			ops   uint32
		}{fmt.Sprintf("m%d", i), 40, 45})
	}
	// Wire a binary tree of imports (m{i} imports m{(i-1)/2}) so m0..m24 are
	// shared and m25..m49 are leaves, matching realistic multi-module graphs.
	for i := 1; i < 50; i++ {
		child := w.items.Module(mods[fmt.Sprintf("m%d", i)])
		parent := mods[fmt.Sprintf("m%d", (i-1)/2)]
		child.Imports = []types.ModuleID{parent}
	}
	in, packs := makeSynthInstances(mods, specs)
	got := w.coalescePacks(in, packs)

	// 3 std + 1 solo main + bounded user buckets (down from 108+).
	if len(got) > 36 || len(got) < 12 {
		t.Fatalf("got %d coalesced packs from %d raw packs, want 12..36", len(got), len(packs))
	}

	// Verify every instance is accounted for exactly once, main is isolated,
	// and leaf modules (m25..m49) never share a pack with shared modules (m0..m24).
	seen := make([]int, len(in.List))
	mainPack := -1
	for pi, pk := range got {
		hasShared, hasLeaf := false, false
		for _, fi := range pk.Members {
			seen[fi]++
			mp := w.items.Module(in.List[fi].Owner).Path
			if mp == "main" {
				if mainPack >= 0 && mainPack != pi {
					t.Fatalf("main split across packs %d and %d", mainPack, pi)
				}
				mainPack = pi
				if len(pk.Members) != 1 {
					t.Fatalf("large main pack merged with %d other members", len(pk.Members)-1)
				}
			}
			var idx int
			if n, _ := fmt.Sscanf(mp, "m%d", &idx); n == 1 {
				if idx < 25 {
					hasShared = true
				} else {
					hasLeaf = true
				}
			}
		}
		if hasShared && hasLeaf {
			t.Fatalf("pack %s mixes shared and leaf modules", pk.Name)
		}
	}
	for i, c := range seen {
		if c != 1 {
			t.Fatalf("instance %d appeared %d times, want 1", i, c)
		}
	}

	// Verify determinism and 1-module edit locality: every function of m25
	// lands in a single bucket, so editing m25 changes at most 1 pack.
	m25Packs := map[int]bool{}
	for pi, pk := range got {
		for _, fi := range pk.Members {
			if w.items.Module(in.List[fi].Owner).Path == "m25" {
				m25Packs[pi] = true
			}
		}
	}
	if len(m25Packs) != 1 {
		t.Fatalf("m25 spans %d coalesced packs, want 1", len(m25Packs))
	}

	// Dev profile uses finer devUserPackBuckets (32) while keeping shared/leaf
	// stratification and single-bucket edit locality.
	wDev, modsDev := makeTestWorldWithProfile(paths, types.Dev)
	for i := 1; i < 50; i++ {
		child := wDev.items.Module(modsDev[fmt.Sprintf("m%d", i)])
		child.Imports = []types.ModuleID{modsDev[fmt.Sprintf("m%d", (i-1)/2)]}
	}
	inDev, packsDev := makeSynthInstances(modsDev, specs)
	gotDev := wDev.coalescePacks(inDev, packsDev)
	if len(gotDev) <= len(got) || len(gotDev) > 48 {
		t.Fatalf("dev profile got %d packs (release %d), want (%d..48]", len(gotDev), len(got), len(got))
	}
}

func TestCoalescePacks_SmallStdBuckets(t *testing.T) {
	t.Parallel()
	protected := []string{"std.core", "std.core.extra", "std.free", "std.raw", "std.rt", "std.rt.extra", "std.runtime", "std.runtime.extra",
		"std.task", "std.task.extra", "std.sys", "std.sys.windows", "std.sysview"}
	paths := append(slices.Clone(protected), "std.at-cap", "std.large", "user")
	for i := range 16 {
		paths = append(paths, fmt.Sprintf("std.lib%02d", i))
	}
	w, mods := makeTestWorldWithMods(paths)
	specs := make([]struct {
		mod   string
		count int
		ops   uint32
	}, len(paths))
	for i, path := range paths {
		specs[i].mod, specs[i].count, specs[i].ops = path, 2, 900
		switch path {
		case "std.at-cap":
			specs[i].ops = 1000
		case "std.large":
			specs[i].ops = 40_001
		}
	}
	in, _ := makeSynthInstances(mods, specs)
	raw := mono.Partition(&monoEnv{w: w}, in, mono.Options{})
	got := w.coalescePacks(in, raw)
	checkCoalescedMembers(t, w, in, got)
	small := 0
	merged, secondary := -1, types.NoModule
	for pi, p := range got {
		path := w.items.Module(p.Owner).Path
		if strings.HasPrefix(path, "std.lib") {
			small++
			for _, fi := range p.Members {
				owner := in.List[fi].Owner
				if !strings.HasPrefix(w.items.Module(owner).Path, "std.lib") {
					t.Errorf("small std pack %s includes %s", p.Name, w.items.Module(owner).Path)
				} else if owner != p.Owner {
					merged, secondary = pi, owner
				}
			}
		} else {
			for _, fi := range p.Members {
				if owner := in.List[fi].Owner; owner != p.Owner {
					t.Errorf("isolated pack %s includes %s", p.Name, w.items.Module(owner).Path)
				}
			}
		}
	}
	if small > 8 {
		t.Errorf("16 eligible std modules made %d packs, want at most 8", small)
	}
	if merged < 0 {
		t.Fatal("no pack holds multiple eligible std modules")
	}
	global := w.items.AddItem(&types.Item{Key: types.ItemKey(w.items.Module(secondary).Path, "Counter"), Module: secondary,
		Decl: &types.GlobalDecl{Type: types.Int}})
	for i := range in.List {
		if in.List[i].Owner == mods["user"] {
			in.List[i].Body.Blocks = []mir.Block{{Stmts: []mir.Statement{{Rvalue: mir.Rvalue{Kind: mir.RvGlobalRef, Item: global}}}}}
			break
		}
	}
	if g := w.globalsOf(in, got, nil); len(g) != 1 || g[0].Item != global || g[0].Pack != merged {
		t.Errorf("globals %v, want %d defined in pack %d", g, global, merged)
	}
}

func TestCoalescePacks_COFFThinLTOBudget(t *testing.T) {
	const tierSize = 64
	paths := make([]string, 2*tierSize, 2*tierSize+1)
	specs := make([]struct {
		mod   string
		count int
		ops   uint32
	}, len(paths))
	for i := range paths {
		paths[i] = fmt.Sprintf("m%03d", i)
		specs[i].mod, specs[i].count, specs[i].ops = paths[i], 1, 10
	}
	paths = append(paths, "wide")
	for _, tc := range []struct {
		name        string
		target      types.Target
		profile     types.Profile
		backend     BackendMode
		size, off   bool
		static, fat bool
		buckets     int // zero means the distributed ThinLTO budget
	}{
		{name: "release", target: types.X86_64Windows, profile: types.Release},
		{name: "checked", target: types.X86_64Windows, profile: types.Checked},
		{name: "size", target: types.X86_64Windows, profile: types.Release, size: true},
		{name: "dev", target: types.X86_64Windows, profile: types.Dev, buckets: 32},
		{name: "test", target: types.X86_64Windows, profile: types.TestProfile, buckets: 32},
		{name: "native-dev", target: types.X86_64Windows, profile: types.Dev, backend: BackendNative, buckets: 32},
		{name: "native-release", target: types.X86_64Windows, profile: types.Release, backend: BackendNative, buckets: 16},
		{name: "lto-off", target: types.X86_64Windows, profile: types.Release, off: true, buckets: 16},
		{name: "static", target: types.X86_64Windows, profile: types.Release, static: true, buckets: 16},
		{name: "full-lto", target: types.X86_64Windows, profile: types.Release, fat: true, buckets: 16},
		{name: "x64-linux", target: types.X86_64Linux, profile: types.Release, buckets: 16},
		{name: "arm64-linux", target: types.Aarch64Linux, profile: types.Release, buckets: 16},
		{name: "x64-macos", target: types.X86_64Macos, profile: types.Release, buckets: 16},
		{name: "arm64-macos", target: types.Aarch64Macos, profile: types.Release, buckets: 16},
		{name: "freestanding", target: types.X86_64Freestanding, profile: types.Release, buckets: 16},
		{name: "x64-nutshell", target: types.X86_64Nutshell, profile: types.Release, buckets: 16},
		{name: "arm64-nutshell", target: types.Aarch64Nutshell, profile: types.Release, buckets: 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, mods := makeTestWorldWithProfile(paths, tc.profile)
			w.cfg.Target, w.cfg.Backend = tc.target, tc.backend
			w.cfg.Size, w.cfg.LTOOff = tc.size, tc.off
			w.nativeObjects, w.cfg.Tune.FatLTO = tc.static, tc.fat
			for i := range tierSize {
				w.items.Module(mods[paths[tierSize+i]]).Imports = []types.ModuleID{mods[paths[i]]}
			}
			in, raw := makeSynthInstances(mods, specs)
			w.cfg.Jobs = 2
			got := w.coalescePacks(in, raw)
			checkCoalescedMembers(t, w, in, got)
			w.cfg.Jobs = 8
			if other := w.coalescePacks(in, raw); !slices.Equal(coalescedKeys(got), coalescedKeys(other)) {
				t.Error("pack keys or order depend on Jobs")
			}

			wide, wideRaw := coalesceInput(w, mods["wide"], []coalesceMember{
				{32, 1000}, {256, 1000}, {512, 1000}, {768, 1000}, {1024, 1000}, {1056, 1000},
			})
			wantAnchors := "32,256,512 | 768,1024 | 1056"
			switch {
			case tc.buckets == 0:
				wantAnchors = "32,256,512,768,1024 | 1056"
			case !tc.profile.Optimized():
				wantAnchors = "32,256 | 512 | 768 | 1024 | 1056"
			}
			if names := coalescedNames(w.coalescePacks(wide, wideRaw)); names != wantAnchors {
				t.Errorf("wide packs: %s, want %s", names, wantAnchors)
			}

			budget := tc.buckets
			if budget == 0 {
				budget = len(got)
				if budget < 2 || budget >= 16 || budget%2 != 0 {
					t.Fatalf("distributed ThinLTO used %d buckets, want a positive even budget below 16", budget)
				}
				wide, raw := coalesceInput(w, mods["wide"], []coalesceMember{{1, 12_000}, {2, 12_000}, {3, 1}})
				if names := coalescedNames(w.coalescePacks(wide, raw)); names != "1,2 | 3" {
					t.Errorf("wide packs with capped ops: %s, want 1,2 | 3", names)
				}
			}
			want := make([][]int, budget)
			for i := range 2 * tierSize {
				// Both tiers hash the shared module's path, into separate buckets.
				bucket := i/tierSize*(budget/2) + int(modBucket(paths[i%tierSize], uint64(budget/2)))
				want[bucket] = append(want[bucket], i)
			}
			want = slices.DeleteFunc(want, func(m []int) bool { return len(m) == 0 })
			slices.SortFunc(want, func(a, b []int) int { return cmp.Compare(a[0], b[0]) })
			var members [][]int
			for _, pack := range got {
				members = append(members, pack.Members)
			}
			if !slices.EqualFunc(members, want, slices.Equal[[]int]) {
				t.Errorf("buckets: %v, want %v", members, want)
			}
		})
	}
}

func TestCoalescePacks_COFFThinLTOCapSpill(t *testing.T) {
	for _, tc := range []struct {
		name           string
		shared         bool
		fourthOps      uint32
		wantWide, want int
	}{
		{"leaf-spill", false, 3600, 9, 9},
		{"shared-spill", true, 3600, 6, 6},
		{"exact-cap-tie", false, 2800, 9, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modules := coffCapSpillLeaves()
			modules[3].ops = tc.fourthOps
			if tc.shared {
				// With two equally sized tiers the wide shared tier has eight
				// buckets. Interleave buckets 4 and 0 so they collide at four.
				const libs = "lib0000 lib0004 lib0017 lib0022 lib0026 lib0031 lib0039 lib0043 lib0050 " +
					"lib0055 lib0060 lib0067 lib0070 lib0072 lib0077 lib0078 lib0087"
				for i, lib := range strings.Fields(libs) {
					modules[i].path = lib
				}
				// Leaves share the same first import and hash to the same
				// path bucket at either budget, so only the shared tier spills.
				for i := 0; len(modules) < 34; i++ {
					path := fmt.Sprintf("z%03d", i)
					if modBucket(path, 8) == 0 {
						modules = append(modules, coffSpillModule{path, 8})
					}
				}
			}
			paths := make([]string, len(modules))
			specs := make([]struct {
				mod   string
				count int
				ops   uint32
			}, len(modules))
			for i, m := range modules {
				paths[i] = m.path
				specs[i].mod, specs[i].count, specs[i].ops = m.path, 1, m.ops
			}
			w, mods := makeTestWorldWithProfile(paths, types.Release)
			w.cfg.Target = types.X86_64Windows
			if tc.shared {
				var imports []types.ModuleID
				for _, p := range paths[:17] {
					imports = append(imports, mods[p])
				}
				for _, p := range paths[17:] {
					w.items.Module(mods[p]).Imports = imports
				}
			}
			in, raw := makeSynthInstances(mods, specs)
			w.cfg.LTOOff = true
			wide := w.coalescePacks(in, raw)
			if len(wide) != tc.wantWide {
				t.Fatalf("16-bucket layout has %d packs, want %d", len(wide), tc.wantWide)
			}
			w.cfg.LTOOff = false
			got := w.coalescePacks(in, raw)
			checkCoalescedMembers(t, w, in, got)
			if len(got) != tc.want {
				t.Errorf("ThinLTO layout has %d packs, want %d", len(got), tc.want)
			} else if tc.want == tc.wantWide && !slices.Equal(coalescedKeys(got), coalescedKeys(wide)) {
				t.Error("ThinLTO did not keep the 16-bucket layout")
			}
		})
	}
}
