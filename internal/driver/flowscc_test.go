// Why: stage-7 module-local SCC flow inference and per-function caching must
// infer accurate algebraic summaries, enforce explicit public contracts, catch
// deferred E0608 conversions, and satisfy MK_CACHE_VERIFY=1 across edits.
//
// What: end-to-end driver tests for Option B flow inference (private Pick/Set,
// exported contract enforcement, mutual recursion, deferred E0608, Jobs=1,
// summary-preserving vs summary-changing caller invalidation, and SCC reuse).
//
// How: builds small multi-function packages with frontCheck/Config across cold,
// edited-warm, and MK_CACHE_VERIFY=1 runs, asserting diagnostics, Trace.ItemsChecked,
// Trace.ItemsFromCache, and byte-identical JSON output.

package driver

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

func pkgKeysOnly(ks []types.Key) []string {
	var out []string
	for _, k := range ks {
		s := k.String()
		if !strings.HasPrefix(s, "std.") && !strings.HasPrefix(s, sysViewPrefix) {
			out = append(out, s)
		}
	}
	return out
}

func TestFlowSCC_PrivateInferenceAndExportedBoundaries(t *testing.T) {
	t.Parallel()
	t.Run("private pick and set accepted while exports remain explicit", func(t *testing.T) {
		files := pkgFiles(map[string]string{
			"app/app.mk": `struct Slot {
    r: mut &i32
}

PrivPick(a: &i32, b: &i32, first: bool): &i32 {
    if first {
        return a
    }
    return b
}

PrivSet(s: mut Slot, v: &i32) {
    *s.r = v
}

UseDisjoint(): i32 {
    x: i32 = 1
    y: i32 = 2
    r := PrivPick(&x, &y, true)
    return *r
}

export MustPick(a: &i32, b: &i32, first: bool): &i32 {
    if first {
        return a
    }
    return b
}
`,
		})
		res := frontCheck(t, Config{Root: writeTree(t, files), CacheDir: t.TempDir(), Target: types.X86_64Windows})
		if got := codes(res); !slices.Equal(got, []string{"E0601"}) {
			t.Fatalf("codes = %q, want [E0601]\n%s", got, res.Report.Text(res.Sources))
		}
	})

	t.Run("private pick conflict and private set outlives", func(t *testing.T) {
		files := pkgFiles(map[string]string{
			"app/app.mk": `struct Slot {
    r: mut &i32
}

PrivPick(a: &i32, b: &i32, first: bool): &i32 {
    if first {
        return a
    }
    return b
}

PrivSet(s: mut Slot, v: &i32) {
    *s.r = v
}

BadPick() {
    var x: i32 = 1
    y: i32 = 2
    r := PrivPick(&x, &y, false)
    x = 3
    _ = *r
}

BadSet(cond: bool) {
    base: i32 = 0
    var tgt := &base
    var sl := Slot(r: mut tgt)
    if cond {
        short: i32 = 7
        PrivSet(mut sl, &short)
    }
    _ = *sl.r
}
`,
		})
		res := frontCheck(t, Config{Root: writeTree(t, files), CacheDir: t.TempDir(), Target: types.X86_64Windows})
		got := codes(res)
		slices.Sort(got)
		if !slices.Equal(got, []string{"E0502", "E0505"}) {
			t.Fatalf("codes = %q, want [E0502 E0505]\n%s", got, res.Report.Text(res.Sources))
		}
	})

	t.Run("exported wrapper body cannot exceed explicit contract via private helper", func(t *testing.T) {
		files := pkgFiles(map[string]string{
			"app/app.mk": `PrivPick(a: &i32, b: &i32, first: bool): &i32 {
    if first {
        return a
    }
    return b
}

export Wrap(a: &i32, b: &i32, first: bool): &i32 from a {
    return PrivPick(a, b, first)
}

export struct Slot {
    export r: mut &i32
}

export BadSet(s: mut Slot, v: &i32) {
    *s.r = v
}
`,
		})
		res := frontCheck(t, Config{Root: writeTree(t, files), CacheDir: t.TempDir(), Target: types.X86_64Windows})
		got := codes(res)
		slices.Sort(got)
		if !slices.Equal(got, []string{"E0602", "E0604"}) {
			t.Fatalf("codes = %q, want [E0602 E0604]\n%s", got, res.Report.Text(res.Sources))
		}
	})
}

func TestFlowSCC_MutualRecursionDeferredE0608AndJobs1(t *testing.T) {
	t.Parallel()
	t.Run("mutual recursion converges and enforces caller lifetimes under Jobs=1", func(t *testing.T) {
		files := pkgFiles(map[string]string{
			"app/app.mk": `EvenRef(a: &i32, b: &i32, n: i32): &i32 {
    if n <= 0 {
        return a
    }
    return OddRef(a, b, n - 1)
}

OddRef(a: &i32, b: &i32, n: i32): &i32 {
    if n <= 0 {
        return b
    }
    return EvenRef(a, b, n - 1)
}

Caller(): i32 {
    var x: i32 = 1
    y: i32 = 2
    r := EvenRef(&x, &y, 3)
    x = 9
    return *r
}
`,
		})
		res := frontCheck(t, Config{Root: writeTree(t, files), CacheDir: t.TempDir(), Target: types.X86_64Windows, Jobs: 1})
		if got := codes(res); !slices.Equal(got, []string{"E0502"}) {
			t.Fatalf("codes = %q, want [E0502]\n%s", got, res.Report.Text(res.Sources))
		}
	})

	t.Run("deferred E0608 checked after private summary settles", func(t *testing.T) {
		files := pkgFiles(map[string]string{
			"app/app.mk": `Id(x: &i32): &i32 {
    return x
}

ApplyGeneric[T](f: fn(&i32): T): int {
    return 0
}

ApplyClosed(f: fn(&i32): &i32): int {
    return 0
}

export RunBad(): int {
    return ApplyGeneric(Id)
}

export RunOk(): int {
    return ApplyClosed(Id)
}
`,
		})
		res := frontCheck(t, Config{Root: writeTree(t, files), CacheDir: t.TempDir(), Target: types.X86_64Windows})
		if got := codes(res); !slices.Equal(got, []string{"E0608"}) {
			t.Fatalf("codes = %q, want [E0608]\n%s", got, res.Report.Text(res.Sources))
		}
	})
}

func TestFlowSCC_IncrementalInvalidationAndCacheVerify(t *testing.T) {
	base := `Leaf(a: &i32, b: &i32, take_first: bool): &i32 {
    return a
}

export Wrap(a: &i32, b: &i32, take_first: bool): &i32 from a {
    return Leaf(a, b, take_first)
}

Even(a: &i32, b: &i32, n: i32): &i32 {
    if n <= 0 {
        return a
    }
    return Odd(a, b, n - 1)
}

Odd(a: &i32, b: &i32, n: i32): &i32 {
    if n <= 0 {
        return a
    }
    return Even(a, b, n - 1)
}

export WrapCycle(a: &i32, b: &i32): &i32 from a {
    return Even(a, b, 2)
}

export Unrelated(): i32 {
    return 42
}
`
	dir := writeTree(t, pkgFiles(map[string]string{"app/app.mk": base}))
	cfg := Config{Root: dir, CacheDir: t.TempDir(), Target: types.X86_64Windows}
	appPath := filepath.Join(dir, "app", "app.mk")

	cold := frontCheck(t, cfg)
	if len(cold.Report.Diags) != 0 || len(cold.Trace.NotStored) != 0 {
		t.Fatalf("cold failed: notStored=%q\n%s", cold.Trace.NotStored, cold.Report.Text(cold.Sources))
	}

	// 1. Edit Leaf body while preserving BoundarySummary H(1): Wrap, Even, Odd, WrapCycle stay cached!
	sameSum := strings.Replace(base, "return a\n}\n\nexport Wrap", "if take_first {\n        return a\n    }\n    return a\n}\n\nexport Wrap", 1)
	if err := os.WriteFile(appPath, []byte(sameSum), 0o644); err != nil {
		t.Fatal(err)
	}
	warmSame := frontCheck(t, cfg)
	if len(warmSame.Report.Diags) != 0 {
		t.Fatalf("warmSame diags:\n%s", warmSame.Report.Text(warmSame.Sources))
	}
	checkedSame := pkgKeysOnly(warmSame.Trace.ItemsChecked)
	reusedSame := pkgKeysOnly(warmSame.Trace.ItemsFromCache)
	if !slices.Contains(checkedSame, "app.Leaf") {
		t.Errorf("checkedSame = %q, want app.Leaf", checkedSame)
	}
	for _, wantCached := range []string{"app.Wrap", "app.Even", "app.Odd", "app.WrapCycle", "app.Unrelated"} {
		if !slices.Contains(reusedSame, wantCached) {
			t.Errorf("reusedSame = %q, want %s", reusedSame, wantCached)
		}
	}
	freshSame := frontCheck(t, Config{Root: dir, CacheDir: t.TempDir(), Target: cfg.Target})
	if !bytes.Equal(jsonOf(t, warmSame), jsonOf(t, freshSame)) {
		t.Errorf("warmSame JSON differs from cold")
	}

	// Verify MK_CACHE_VERIFY=1 passes on the incrementally cached module.
	t.Run("verify same summary", func(t *testing.T) {
		t.Setenv("MK_CACHE_VERIFY", "1")
		verified := frontCheck(t, cfg)
		if len(verified.Report.Diags) != 0 {
			t.Fatalf("verify failed:\n%s", verified.Report.Text(verified.Sources))
		}
	})

	// 2. Edit Leaf body to return b (changing BoundarySummary H(1) -> H(2)) AND edit Odd to return b (breaking WrapCycle):
	// both Wrap and Even/Odd/WrapCycle must invalidate and report E0602 cleanly, matching fresh cold build.
	changedSum := strings.Replace(sameSum, "    return a\n}\n\nexport Wrap", "    return b\n}\n\nexport Wrap", 1)
	changedSum = strings.Replace(changedSum, "Odd(a: &i32, b: &i32, n: i32): &i32 {\n    if n <= 0 {\n        return a\n    }", "Odd(a: &i32, b: &i32, n: i32): &i32 {\n    if n <= 0 {\n        return b\n    }", 1)
	if err := os.WriteFile(appPath, []byte(changedSum), 0o644); err != nil {
		t.Fatal(err)
	}
	warmChanged := frontCheck(t, cfg)
	if got := codes(warmChanged); !slices.Equal(got, []string{"E0602", "E0602"}) {
		t.Fatalf("warmChanged codes = %q, want [E0602 E0602]\n%s", got, warmChanged.Report.Text(warmChanged.Sources))
	}
	checkedChanged := pkgKeysOnly(warmChanged.Trace.ItemsChecked)
	for _, wantChecked := range []string{"app.Leaf", "app.Wrap", "app.Even", "app.Odd", "app.WrapCycle"} {
		if !slices.Contains(checkedChanged, wantChecked) {
			t.Errorf("checkedChanged = %q, want %s", checkedChanged, wantChecked)
		}
	}
	if !slices.Contains(pkgKeysOnly(warmChanged.Trace.ItemsFromCache), "app.Unrelated") {
		t.Errorf("Unrelated should remain cached, got %q", pkgKeysOnly(warmChanged.Trace.ItemsFromCache))
	}
	freshChanged := frontCheck(t, Config{Root: dir, CacheDir: t.TempDir(), Target: cfg.Target})
	if !bytes.Equal(jsonOf(t, warmChanged), jsonOf(t, freshChanged)) {
		t.Errorf("warmChanged JSON differs from cold:\nwarm: %s\ncold: %s", jsonOf(t, warmChanged), jsonOf(t, freshChanged))
	}

	t.Run("verify changed summary", func(t *testing.T) {
		t.Setenv("MK_CACHE_VERIFY", "1")
		verified := frontCheck(t, cfg)
		if got := codes(verified); !slices.Equal(got, []string{"E0602", "E0602"}) {
			t.Fatalf("verify changed summary codes = %q, want [E0602 E0602]\n%s", got, verified.Report.Text(verified.Sources))
		}
	})
}
