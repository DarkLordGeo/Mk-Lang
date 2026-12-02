// Why: under --backend=native one unit's packs are emitted partly by
// internal/native and partly by internal/codegen, so a function defined in
// a pack of one backend and called or taken as a value in a pack of the
// other must get the same calling convention from both: either backend
// choosing the internal ABI where the other keeps the C ABI makes a call
// read its result from the wrong place.
//
// What: TestBackendsAgreeOnFunctionABI.
//
// How: for real programs on both x86-64 targets the test forms the unit
// the native step forms (collection, packs, unitOf, the codegen config and
// its native twin), checks its packs against the OnPack events of a real
// --backend=native build, which must mix the backends, and requires
// codegen.ValueFnSet to equal native.ValueFnSet and
// codegen.InternalABISet to equal native.InternalABISet, by symbol. For
// named functions it also requires an instance with a body in the value
// set and on the C ABI: marked address taken where only section consts
// use it as a value (sectionconstabi), unmarked where only an IoTable entry
// no body reads uses it as a value (ioentryabi); both programs also call
// these functions directly.

package driver

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"mk/internal/codegen"
	"mk/internal/mono"
	"mk/internal/native"
	"mk/internal/toolchain"
	"mk/internal/types"
)

func TestBackendsAgreeOnFunctionABI(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	// fnvalueabi, sectionconstabi and ioentryabi pass functions as values
	// between packs of both backends; children and httploop reach much of
	// std. marked are functions that only section consts use as values,
	// which mono marks address taken (a RootValue); unmarked are functions
	// that only an IoTable entry no body reads uses as a value, which mono
	// leaves unmarked once a direct call brings them in, so only the value
	// set keeps them on the C ABI. Each must have an instance with a body in
	// the value set and outside the internal set.
	cases := []struct {
		prog             string
		marked, unmarked []string
	}{
		{"fnvalueabi", nil, nil},
		{"sectionconstabi", []string{"lib.F", "lib.Rec"}, nil},
		{"ioentryabi", nil, []string{"lib.Kill"}},
		{"children.mk", nil, nil},
		{"httploop", nil, nil},
	}
	for _, c := range cases {
		for _, target := range []types.Target{types.X86_64Windows, types.X86_64Linux} {
			t.Run(strings.TrimSuffix(c.prog, ".mk")+"/"+target.Name, func(t *testing.T) {
				root := programCopy(t, c.prog)
				u, cfg, env := nativeStepUnit(t, root, target)
				checkPacksAsBuilt(t, root, target, tools, u)
				nu, ncfg := toNativeUnit(u), toNativeConfig(cfg)

				cv, nv := codegen.ValueFnSet(u, env, cfg), native.ValueFnSet(nu, env, ncfg)
				sameSymbols(t, "functions used as values", u, cv, nv)
				ci, ni := codegen.InternalABISet(u, env, cfg), native.InternalABISet(nu, env, ncfg)
				sameSymbols(t, "functions under the internal ABI", u, ci, ni)
				if len(cv) == 0 || len(ci) == 0 {
					t.Fatalf("%d functions used as values, %d under the internal ABI: both sets must be non-empty", len(cv), len(ci))
				}
				valueInstance(t, u, cv, ci, c.marked, true)
				valueInstance(t, u, cv, ci, c.unmarked, false)
			})
		}
	}
}

// valueInstance fails t unless each of keys has an instance in u with a
// body that is in the value set cv, outside the internal set ci, and
// marked address taken by mono exactly when marked is true.
func valueInstance(t *testing.T, u *codegen.Unit, cv, ci map[int]bool, keys []string, marked bool) {
	t.Helper()
	for _, key := range keys {
		var seen []string
		found := false
		for fi := range cv {
			f := &u.Funcs[fi]
			if f.Body == nil || f.Key != key && !strings.HasPrefix(f.Key, key+"@") {
				continue
			}
			seen = append(seen, fmt.Sprintf("%s (address taken %v, internal ABI %v)", f.Key, f.AddrTaken, ci[fi]))
			if f.AddrTaken == marked && !ci[fi] {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no instance used as a value with a body, address taken %v and the C ABI; value instances: %v", key, marked, seen)
		}
	}
}

// nativeStepUnit is the unit, codegen config and environment the native
// step (world.native) forms for the program at root's one bin, built for
// target in the dev profile.
func nativeStepUnit(t *testing.T, root string, target types.Target) (*codegen.Unit, codegen.Config, cgEnv) {
	t.Helper()
	s, err := NewSession(Config{Root: root, Target: target, Profile: types.Dev, NoCache: true, Backend: BackendNative, LazyStd: true})
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Check(); len(r.Report.Diags) > 0 {
		t.Fatalf("check: %s", r.Report.Text(r.Sources))
	}
	bins, err := s.bins()
	if err != nil || len(bins) != 1 {
		t.Fatalf("bins: %v, %d bins; want one", err, len(bins))
	}
	w, bin := s.w, bins[0]
	pkg := s.binMods(bin.mod)
	env := w.sem5.monoEnv(w)
	opt := w.monoOptions()
	opt.SkipContent = true
	insts, ds := mono.Collect(env, w.fromCRoots(w.buildRootsWith(bin.mod.path, pkg, false, false, false), false, false), opt)
	if len(ds) > 0 {
		t.Fatalf("collect: %s", ds[0].Message)
	}
	packs := w.coalescePacks(insts, mono.Partition(env, insts, opt))
	u := w.unitOf(insts, packs, pkg)
	cfg := codegen.Config{Target: target, Profile: types.Dev, RootModule: bin.mod.path}
	if id := w.mainEntry(bin.mod.path); id != types.NoItem {
		cfg.Main = w.items.Get(id).Key
	}
	return u, cfg, cgEnv{w}
}

// checkPacksAsBuilt builds the program at root for target with
// --backend=native and fails t unless the build's packs are u's (as many,
// each with the same first member) and the build emits some of them
// natively and some through LLVM.
func checkPacksAsBuilt(t *testing.T, root string, target types.Target, tools *toolchain.Tools, u *codegen.Unit) {
	t.Helper()
	var mu sync.Mutex
	firsts := map[string]string{}
	natives, fallbacks := 0, 0
	cfg := Config{Root: root, Target: target, Profile: types.Dev, NoCache: true, Backend: BackendNative, Tools: tools}
	cfg.TestHooks.OnPack = func(ev PackEvent) {
		mu.Lock()
		defer mu.Unlock()
		firsts[ev.Name] = ev.First
		switch {
		case ev.Native:
			natives++
		case ev.FallbackReason != "":
			fallbacks++
		}
	}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "out"+exeSuffix(target)))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 || len(paths) != 1 {
		t.Fatalf("build: %d paths\n%s", len(paths), r.Report.Text(r.Sources))
	}
	n := len(u.Packs)
	if len(firsts) != n+1 {
		t.Fatalf("the build emitted %d packs and support, the unit has %d packs", len(firsts)-1, n)
	}
	for i := range n {
		if got, want := firsts[packFile(i, n)], firstKey(u, i); got != want {
			t.Errorf("pack %s: the build's first member %q, the unit's %q", packFile(i, n), got, want)
		}
	}
	if natives == 0 || fallbacks == 0 {
		t.Errorf("%d packs emitted natively, %d through LLVM; want some of each", natives, fallbacks)
	}
}

// sameSymbols fails t unless the index sets a (codegen's) and b (the
// native backend's) of u.Funcs name the same symbols.
func sameSymbols(t *testing.T, what string, u *codegen.Unit, a, b map[int]bool) {
	t.Helper()
	names := func(s map[int]bool) []string {
		var out []string
		for fi := range s {
			out = append(out, u.Funcs[fi].Symbol)
		}
		sort.Strings(out)
		return slices.Compact(out)
	}
	an, bn := names(a), names(b)
	var onlyA, onlyB []string
	for _, n := range an {
		if _, ok := slices.BinarySearch(bn, n); !ok {
			onlyA = append(onlyA, n)
		}
	}
	for _, n := range bn {
		if _, ok := slices.BinarySearch(an, n); !ok {
			onlyB = append(onlyB, n)
		}
	}
	if len(onlyA) > 0 || len(onlyB) > 0 {
		t.Errorf("%s: codegen only %v, native only %v", what, onlyA, onlyB)
	}
}
