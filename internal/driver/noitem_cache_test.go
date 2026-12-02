// Why: a lookup that missed a name of another module (E0201 for `b.x`,
// E0203 for `t.x`) depends on that name staying absent, private items
// included: a private item of that name turns the miss into E0204. The
// module and function caches must recheck such a reader when the name
// appears or disappears, and must not recheck it when nothing it read
// changed.
//
// What: TestNoItemCache_PrivateNameEdits (each edit and its reverse, warm
// plainly, with CacheVerify and with the release front end),
// TestNoItemCache_FoldedNeighbourReused (a unit whose negative read has a
// folded neighbour is reused) and TestNoItemCache_ForeignMissHits (a module
// that keeps such a read still hits when nothing it read changed).
//
// How: checks a two-module tree cold, edits the imported module, checks warm
// and compares the --json with a cold check of the edited tree into a fresh
// cache; the reuse test edits a sibling body and asserts the unit with the
// negative read is loaded, not rechecked; the hit test asserts which
// modules miss after no edit and after an unrelated private edit.

package driver

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/diag"
	"mk/internal/source"
	"mk/internal/types"
)

// noItemRow is one private-name edit: the tree before it (pkg.mk aside),
// the edited file and its text after.
type noItemRow struct {
	name  string
	files map[string]string
	path  string
	after string
}

// noItemRows are the edits, each followed by its reverse: a private item or
// method of the name a misses is added to b (to cc, which a reaches only
// through b, in the transitive row), then removed.
func noItemRows() []noItemRow {
	const ccT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	transitive := noItemRow{name: "TransitiveMethod", path: "cc/cc.mk", after: ccT + "\nT.Z(&self): int {\n    return self.n\n}\n",
		files: map[string]string{"cc/cc.mk": ccT, "b/b.mk": "import cc\n\nexport Get(): cc.T {\n    return cc.NewT()\n}\n",
			"a/a.mk": "import b\n\nexport A(): int {\n    t := b.Get()\n    return t.Z()\n}\n"}}
	rows := append(append(directRows(), transitive), memberRows()...)
	var out []noItemRow
	for _, r := range rows {
		del := noItemRow{name: r.name + "Removed", files: maps.Clone(r.files), path: r.path, after: r.files[r.path]}
		del.files[r.path] = r.after
		r.name += "Added"
		out = append(out, r, del)
	}
	return out
}

// directRows are the rows whose a imports b, the module edited.
func directRows() []noItemRow {
	const bT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const bG = "export struct G[X] {\n    export v: X\n}\n\nexport NewG(): G[int] {\n    return G[int](v: 1)\n}\n"
	const bE = "export enum E {\n    One\n    Two\n}\n\nexport NewE(): E {\n    return E.One\n}\n"
	const fn = "\nexport F(): int {\n    return 1\n}\n"
	callMiss := "import b\n\nexport A(): int {\n    return b.helper()\n}\n"
	typeMiss := "import b\n\nexport A(x: b.Hidden): int {\n    return 0\n}\n"
	constMiss := "import b\n\nexport A(): int {\n    return b.limit\n}\n"
	methodMiss := "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.Z()\n}\n"
	genMiss := "import b\n\nexport A(): int {\n    g := b.NewG()\n    return g.Z()\n}\n"
	enumMiss := "import b\n\nexport A(): int {\n    e := b.NewE()\n    return e.Z()\n}\n"
	row := func(name, a, b0, b1 string) noItemRow {
		return noItemRow{name: name, files: map[string]string{"a/a.mk": a, "b/b.mk": b0}, path: "b/b.mk", after: b1}
	}
	return []noItemRow{
		row("Func", callMiss, fn, fn+"\nhelper(): int {\n    return 2\n}\n"),
		row("Type", typeMiss, fn, fn+"\nstruct Hidden {\n    v: int\n}\n"),
		row("Const", constMiss, fn, fn+"\nconst limit: int = 3\n"),
		row("Method", methodMiss, bT, bT+"\nT.Z(&self): int {\n    return self.n\n}\n"),
		row("GenericMethod", genMiss, bG, bG+"\nG[X].Z(&self): int {\n    return 1\n}\n"),
		row("EnumMethod", enumMiss, bE, bE+"\nE.Z(&self): int {\n    return 1\n}\n"),
	}
}

// TestNoItemCache_PrivateNameEdits: for each row, a warm check after the
// edit prints what a cold check of the edited tree prints (the miss turns
// into E0204 or back), and under CacheVerify no stored entry is reported
// stale (no E0000); the Release mode checks with the release front end.
func TestNoItemCache_PrivateNameEdits(t *testing.T) {
	t.Parallel()
	dev := Config{Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), LazyStd: true}
	rel := dev
	rel.ReleaseFront = true
	seeds := map[bool]string{false: stdSeedCheck(t, dev), true: stdSeedCheck(t, rel)}
	for _, row := range noItemRows() {
		for _, mode := range []string{"Plain", "Verify", "Release"} {
			t.Run(row.name+"/"+mode, func(t *testing.T) {
				t.Parallel()
				verify := mode == "Verify"
				base, seed := dev, seeds[false]
				if mode == "Release" {
					base, seed = rel, seeds[true]
				}
				files := maps.Clone(row.files)
				files["pkg.mk"] = manifest(nil)
				dir := writeTree(t, files)
				cfg := base
				cfg.Root = dir
				cfg.CacheDir = seededCache(t, seed)
				cold := frontCheck(t, cfg)
				if len(cold.Report.Diags) == 0 {
					t.Fatalf("cold check has no diagnostic")
				}
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(row.path)), []byte(row.after), 0o644); err != nil {
					t.Fatal(err)
				}
				fresh := cfg
				fresh.CacheDir = seededCache(t, seed)
				want := frontCheck(t, fresh)
				if slices.Equal(codes(cold), codes(want)) {
					t.Fatalf("the edit does not change the diagnostics: %q", codes(cold))
				}
				warmCfg := cfg
				warmCfg.CacheVerify = verify
				warm := frontCheck(t, warmCfg)
				for _, d := range warm.Report.Diags {
					if d.Diag.Code == diag.E0000 {
						t.Errorf("stale entry: %s: %s", fact(d.Diag, "where"), fact(d.Diag, "what"))
					}
				}
				if !bytes.Equal(jsonOf(t, warm), jsonOf(t, want)) {
					t.Errorf("warm codes %q, cold codes %q (cold before the edit %q)\nwarm %s\ncold %s",
						codes(warm), codes(want), codes(cold), jsonOf(t, warm), jsonOf(t, want))
				}
			})
		}
	}
}

// TestNoItemCache_FoldedNeighbourReused: a unit's negative read whose
// folded neighbourhood is not empty validates as one whose neighbourhood is
// empty. Own: resolve records that module a has no item `b` (the import
// name) when a.A spells `b.F`, and a's export `B` folds to `b`. Foreign:
// a.K restates b.F's clause, whose bare `Arch` is the prelude's, so check
// records that b has no item `Arch`, and b's private `ARCH` folds to
// `arch`. In each row an edit of a.C's body misses module a, and the unit
// with the read, whose reads did not change, is loaded from its own result.
func TestNoItemCache_FoldedNeighbourReused(t *testing.T) {
	t.Parallel()
	const own = "import b\n\nexport A(): int {\n    return b.F()\n}\n\nexport C(): int {\n    return 1\n}\n"
	const ownB = "\nexport B(): int {\n    return 3\n}\n"
	const lib = "export F(): int {\n    return 1\n}\n"
	const restated = "export F[const N: int](): int\n    requires N < 4 && Arch.X64 == Arch.X64\n{\n    return N\n}\n"
	const archB = "\nexport G(): int {\n    return ARCH()\n}\n\nARCH(): int {\n    return 1\n}\n"
	const restating = "import b\n\nK[const M: int](): int\n    requires M < 4 && Arch.X64 == Arch.X64\n{\n    return b.F[M]()\n}\n\n" +
		"export Pick(): int {\n    return K[1]()\n}\n\nexport C(): int {\n    return 1\n}\n"
	base := Config{Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), LazyStd: true}
	seed := stdSeedCheck(t, base)
	for _, tc := range []struct{ name, a, b, unit string }{
		{"OwnAlone", own, lib, "a.A"},
		{"OwnNeighbour", own + ownB, lib, "a.A"},
		{"ForeignAlone", restating, restated, "a.K"},
		{"ForeignNeighbour", restating, restated + archB, "a.K"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"pkg.mk": manifest(nil), "a/a.mk": tc.a, "b/b.mk": tc.b})
			cfg := base
			cfg.Root = dir
			cfg.CacheDir = seededCache(t, seed)
			cold := frontCheck(t, cfg)
			if len(cold.Report.Diags) > 0 || len(cold.Trace.NotStored) > 0 {
				t.Fatalf("cold check: not stored %q\n%s", cold.Trace.NotStored, cold.Report.Text(cold.Sources))
			}
			edited := strings.Replace(tc.a, "C(): int {\n    return 1\n", "C(): int {\n    return 2\n", 1)
			if err := os.WriteFile(filepath.Join(dir, "a", "a.mk"), []byte(edited), 0o644); err != nil {
				t.Fatal(err)
			}
			warm := frontCheck(t, cfg)
			if got := pkgOnly(warm.Trace.ModulesResolved); !slices.Equal(got, []string{"a"}) {
				t.Errorf("missed %q, want [a]", got)
			}
			if got := pkgItems(warm.Trace.ItemsChecked); slices.Contains(got, tc.unit) || !slices.Contains(got, "a.C") {
				t.Errorf("rechecked %q, want a.C and not %s (from cache %q)", got, tc.unit, pkgItems(warm.Trace.ItemsFromCache))
			}
			if len(warm.Report.Diags) > 0 {
				t.Errorf("warm check:\n%s", warm.Report.Text(warm.Sources))
			}
		})
	}
}

// TestNoItemCache_ForeignMissHits: a module whose stored reads keep a miss
// in another module's namespace hits while nothing it read changed. Method:
// a.A misses b.T's member Z (E0203). Restated: a.K's restatement records
// that b has no `Arch`, beside b's private `ARCH`. A check with no edit
// resolves no module and replays a's diagnostics; adding an unrelated
// private function to b misses b alone; in the Method tree, adding the
// private T.Z then gives E0204, and a check after it resolves nothing.
func TestNoItemCache_ForeignMissHits(t *testing.T) {
	t.Parallel()
	const bT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const restated = "export F[const N: int](): int\n    requires N < 4 && Arch.X64 == Arch.X64\n{\n    return N\n}\n" +
		"\nexport G(): int {\n    return ARCH()\n}\n\nARCH(): int {\n    return 1\n}\n"
	const restating = "import b\n\nK[const M: int](): int\n    requires M < 4 && Arch.X64 == Arch.X64\n{\n    return b.F[M]()\n}\n\n" +
		"export Pick(): int {\n    return K[1]()\n}\n"
	const unrelated = "\nOther(): int {\n    return 5\n}\n"
	base := Config{Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), LazyStd: true}
	seed := stdSeedCheck(t, base)
	for _, tc := range []struct {
		name, a, b, added string
		want              []string
	}{
		{"Method", "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.Z()\n}\n", bT,
			"\nT.Z(&self): int {\n    return self.n\n}\n", []string{"E0203"}},
		{"Restated", restating, restated, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := writeTree(t, map[string]string{"pkg.mk": manifest(nil), "a/a.mk": tc.a, "b/b.mk": tc.b})
			cfg := base
			cfg.Root = dir
			cfg.CacheDir = seededCache(t, seed)
			cold := frontCheck(t, cfg)
			if !slices.Equal(codes(cold), tc.want) || len(cold.Trace.NotStored) > 0 {
				t.Fatalf("cold codes %q, want %q; not stored %q", codes(cold), tc.want, cold.Trace.NotStored)
			}
			warm := frontCheck(t, cfg)
			if got := pkgOnly(warm.Trace.ModulesResolved); len(got) > 0 || !slices.Contains(warm.Trace.ModulesFromCache, "a") {
				t.Errorf("no edit: resolved %q, from cache %q", got, warm.Trace.ModulesFromCache)
			}
			if !bytes.Equal(jsonOf(t, warm), jsonOf(t, cold)) {
				t.Errorf("no edit: warm %s, cold %s", jsonOf(t, warm), jsonOf(t, cold))
			}
			b := tc.b + unrelated
			if err := os.WriteFile(filepath.Join(dir, "b", "b.mk"), []byte(b), 0o644); err != nil {
				t.Fatal(err)
			}
			other := frontCheck(t, cfg)
			if got := pkgOnly(other.Trace.ModulesResolved); !slices.Equal(got, []string{"b"}) {
				t.Errorf("unrelated private edit: resolved %q, want [b]", got)
			}
			if !bytes.Equal(jsonOf(t, other), jsonOf(t, cold)) {
				t.Errorf("unrelated private edit: warm %s, cold %s", jsonOf(t, other), jsonOf(t, cold))
			}
			if tc.added == "" {
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "b", "b.mk"), []byte(b+tc.added), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := codes(frontCheck(t, cfg)); !slices.Equal(got, []string{"E0204"}) {
				t.Errorf("name added: codes %q, want [E0204]", got)
			}
			again := frontCheck(t, cfg)
			if got := pkgOnly(again.Trace.ModulesResolved); len(got) > 0 || !slices.Equal(codes(again), []string{"E0204"}) {
				t.Errorf("after the name was added, no edit: resolved %q, codes %q", got, codes(again))
			}
		})
	}
}
