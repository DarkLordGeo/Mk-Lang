// Why: a member lookup that missed (E0203) depends on more than the
// exported members of the type: check sees another module's private fields
// (a private field of the missed name is E0204), and on a miss it scans
// every interface of the reader and its closure, private ones included, for
// a method of that name (E0702). The caches must recheck the reader when
// either appears or disappears, and must not when an unrelated one does.
//
// What: memberRows (the edits TestNoItemCache_PrivateNameEdits runs: a
// private field, a folded one, an interface declaring the name, private or
// exported, in the type's module, in a module reached through it, in the
// reader, or for a type of the reader's own),
// TestNoItemCache_UnrelatedMemberReused and TestNoItemCache_OwnInterfaceHits.
//
// How: the rows reuse noItemRow; the reuse test edits the imported module
// with a name that does not fold to the missed one and asserts the unit
// with the miss is loaded from its own result; the hit test checks a tree
// whose reader declares the interface twice and asserts the second check
// resolves nothing.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

// memberRows are the edits of a member miss's neighbourhood: each adds a
// private field, or an interface declaring the missed method, and its
// reverse (noItemRows) removes it.
func memberRows() []noItemRow {
	const bT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const bTz = "export struct T {\n    export n: int\n    z: int\n}\n\nexport NewT(): T {\n    return T(n: 1, z: 2)\n}\n"
	const bTzz = "export struct T {\n    export n: int\n    zZ: int\n}\n\nexport NewT(): T {\n    return T(n: 1, zZ: 2)\n}\n"
	const bG = "export struct G[X] {\n    export v: X\n}\n\nexport NewG(): G[int] {\n    return G[int](v: 1)\n}\n"
	const bGz = "export struct G[X] {\n    export v: X\n    z: X\n}\n\nexport NewG(): G[int] {\n    return G[int](v: 1, z: 2)\n}\n"
	const iface = "\ninterface I {\n    Z(&self): int\n}\n"
	const fn = "export F(): int {\n    return 1\n}\n"
	fieldMiss := "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.z\n}\n"
	foldMiss := "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.zz\n}\n"
	genFieldMiss := "import b\n\nexport A(): int {\n    g := b.NewG()\n    return g.z\n}\n"
	methodMiss := "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.Z()\n}\n"
	ownMiss := "import b\n\nstruct U {\n    n: int\n}\n\nexport A(): int {\n    u := U(n: b.F())\n    return u.Z()\n}\n"
	row := func(name, a, b0, b1 string) noItemRow {
		return noItemRow{name: name, files: map[string]string{"a/a.mk": a, "b/b.mk": b0}, path: "b/b.mk", after: b1}
	}
	const ccT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const ccTz = "export struct T {\n    export n: int\n    z: int\n}\n\nexport NewT(): T {\n    return T(n: 1, z: 2)\n}\n"
	const viaCC = "import cc\n\nexport Get(): cc.T {\n    return cc.NewT()\n}\n"
	transField := noItemRow{name: "TransitiveField", path: "cc/cc.mk", after: ccTz,
		files: map[string]string{"cc/cc.mk": ccT, "b/b.mk": viaCC,
			"a/a.mk": "import b\n\nexport A(): int {\n    t := b.Get()\n    return t.z\n}\n"}}
	const bTcc = "import cc\n\nexport struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: cc.F())\n}\n"
	transIface := noItemRow{name: "TransitiveIface", path: "cc/cc.mk", after: fn + iface,
		files: map[string]string{"cc/cc.mk": fn, "b/b.mk": bTcc, "a/a.mk": methodMiss}}
	const ownY = "\ninterface I {\n    Y(&self): int\n}\n"
	const ownYZ = "\ninterface I {\n    Y(&self): int\n    Z(&self): int\n}\n"
	readerRow := func(name, a0, a1 string) noItemRow {
		return noItemRow{name: name, files: map[string]string{"a/a.mk": a0, "b/b.mk": bT}, path: "a/a.mk", after: a1}
	}
	return []noItemRow{
		readerRow("ReaderIfaceMethod", methodMiss+ownY, methodMiss+ownYZ),
		readerRow("ReaderIface", methodMiss, methodMiss+iface),
		row("Field", fieldMiss, bT, bTz),
		row("FoldedField", foldMiss, bT, bTzz),
		row("GenericField", genFieldMiss, bG, bGz),
		transField,
		row("PrivIface", methodMiss, bT, bT+iface),
		row("ExpIface", methodMiss, bT, bT+"\nexport"+iface[1:]),
		row("OwnTypeIface", ownMiss, fn, fn+iface),
		transIface,
	}
}

// TestNoItemCache_UnrelatedMemberReused: a.A misses b.T's member z, then b
// gains a private field w and a private interface declaring Y, neither of
// which folds to z: module a is rechecked (T's shape changed) but a.A,
// whose reads did not change, is loaded from its own result.
func TestNoItemCache_UnrelatedMemberReused(t *testing.T) {
	t.Parallel()
	const bT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const bTw = "export struct T {\n    export n: int\n    w: int\n}\n\nexport NewT(): T {\n    return T(n: 1, w: 2)\n}\n" +
		"\ninterface I {\n    Y(&self): int\n}\n"
	const a = "import b\n\nexport A(): int {\n    t := b.NewT()\n    return t.z\n}\n\nexport C(): int {\n    return 1\n}\n"
	base := Config{Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), LazyStd: true}
	seed := stdSeedCheck(t, base)
	dir := writeTree(t, map[string]string{"pkg.mk": manifest(nil), "a/a.mk": a, "b/b.mk": bT})
	cfg := base
	cfg.Root = dir
	cfg.CacheDir = seededCache(t, seed)
	cold := frontCheck(t, cfg)
	if !slices.Equal(codes(cold), []string{"E0203"}) || len(cold.Trace.NotStored) > 0 {
		t.Fatalf("cold codes %q, want [E0203]; not stored %q", codes(cold), cold.Trace.NotStored)
	}
	if err := os.WriteFile(filepath.Join(dir, "b", "b.mk"), []byte(bTw), 0o644); err != nil {
		t.Fatal(err)
	}
	warm := frontCheck(t, cfg)
	if !bytes.Equal(jsonOf(t, warm), jsonOf(t, cold)) {
		t.Errorf("warm %s, cold %s", jsonOf(t, warm), jsonOf(t, cold))
	}
	if got := pkgItems(warm.Trace.ItemsFromCache); !slices.Contains(got, "a.A") {
		t.Errorf("a.A rechecked: from cache %q, checked %q", got, pkgItems(warm.Trace.ItemsChecked))
	}
}

// TestNoItemCache_OwnInterfaceHits: a declares the interface whose method
// a.A misses on b.T (E0702). A check with no edit resolves no module, and an
// edit of an unrelated body of a reloads a.A from its own result.
func TestNoItemCache_OwnInterfaceHits(t *testing.T) {
	t.Parallel()
	const bT = "export struct T {\n    export n: int\n}\n\nexport NewT(): T {\n    return T(n: 1)\n}\n"
	const a = "import b\n\ninterface I {\n    Z(&self): int\n}\n\nexport A(): int {\n    t := b.NewT()\n    return t.Z()\n}\n" +
		"\nexport C(): int {\n    return 1\n}\n"
	base := Config{Target: types.X86_64Windows, BuildID: source.HashString("test", "mk"), LazyStd: true}
	seed := stdSeedCheck(t, base)
	dir := writeTree(t, map[string]string{"pkg.mk": manifest(nil), "a/a.mk": a, "b/b.mk": bT})
	cfg := base
	cfg.Root = dir
	cfg.CacheDir = seededCache(t, seed)
	cold := frontCheck(t, cfg)
	if !slices.Equal(codes(cold), []string{"E0702"}) || len(cold.Trace.NotStored) > 0 {
		t.Fatalf("cold codes %q, want [E0702]; not stored %q", codes(cold), cold.Trace.NotStored)
	}
	warm := frontCheck(t, cfg)
	if got := pkgOnly(warm.Trace.ModulesResolved); len(got) > 0 {
		t.Errorf("no edit: resolved %q", got)
	}
	if !bytes.Equal(jsonOf(t, warm), jsonOf(t, cold)) {
		t.Errorf("no edit: warm %s, cold %s", jsonOf(t, warm), jsonOf(t, cold))
	}
	edited := a[:len(a)-len("1\n}\n")] + "2\n}\n"
	if err := os.WriteFile(filepath.Join(dir, "a", "a.mk"), []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	body := frontCheck(t, cfg)
	if got := pkgItems(body.Trace.ItemsChecked); slices.Contains(got, "a.A") || !slices.Contains(got, "a.C") {
		t.Errorf("body edit: rechecked %q, want a.C and not a.A", got)
	}
	if !slices.Equal(codes(body), []string{"E0702"}) {
		t.Errorf("body edit: codes %q, want [E0702]", codes(body))
	}
}
