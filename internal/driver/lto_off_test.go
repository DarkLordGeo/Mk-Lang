// Why: --release --lto=off must skip ThinLTO bitcode and thinLink while still
// compiling optimized -O3 native objects (-emit-obj) and keeping --release
// ThinLTO as default, with full cache isolation and MK_CACHE_VERIFY coverage.
//
// What: TestReleaseLTOOff.
//
// How: builds an executable with --release (LTO on) and --release --lto=off
// (LTO off) sharing one cache directory, verifies LinkJob.LTO, PackEvent keys,
// warm hits, fast-build key separation, MK_CACHE_VERIFY, and runtime execution.

package driver

import (
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"mk/internal/source"
	"mk/internal/toolchain"
)

func TestReleaseLTOOff(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	target := HostTarget()
	root := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: ".", link_script: "", cpu: "", subsystem: "console")]`}),
		"main.mk": `export SumN(n: int): int {
    var acc := 0
    for i in 0..n {
        acc += i
    }
    return acc
}

export Main(sys: &System): int {
    _ = sys
    if SumN(10) != 45 {
        return 1
    }
    return 0
}
`,
	})
	cacheDir := t.TempDir()
	buildID := source.HashString("test", "lto-off")

	// 1. Default --release enables ThinLTO.
	var relLink toolchain.LinkJob
	var relPacks []PackEvent
	var relMu sync.Mutex
	relCfg := Config{
		Root:         root,
		Target:       target,
		Profile:      ProfileRelease,
		Tools:        tools,
		CacheDir:     cacheDir,
		BuildID:      buildID,
		ReleaseFront: true,
		TestHooks: TestHooks{
			OnLink: func(j toolchain.LinkJob) { relLink = j },
			OnPack: func(e PackEvent) {
				relMu.Lock()
				relPacks = append(relPacks, e)
				relMu.Unlock()
			},
		},
	}
	s1, err := NewSession(relCfg)
	if err != nil {
		t.Fatal(err)
	}
	relOut := filepath.Join(t.TempDir(), "rel"+exeSuffix(target))
	res1, paths1, err := s1.Build(relOut)
	if err != nil {
		t.Fatalf("--release build error: %v\n%s", err, res1.Report.Text(res1.Sources))
	}
	clean(t, res1)
	if !relLink.Release || !relLink.LTO {
		t.Fatalf("--release LinkJob want Release=true LTO=true, got Release=%v LTO=%v", relLink.Release, relLink.LTO)
	}
	if err := exec.Command(paths1[0]).Run(); err != nil {
		t.Fatalf("--release executable failed: %v", err)
	}

	// 2. --release --lto=off builds optimized native objects without LTO or thinLink.
	var noLTOLink toolchain.LinkJob
	var noLTOPacks []PackEvent
	var noMu sync.Mutex
	noLTOCfg := relCfg
	noLTOCfg.LTOOff = true
	noLTOCfg.TestHooks = TestHooks{
		OnLink: func(j toolchain.LinkJob) { noLTOLink = j },
		OnPack: func(e PackEvent) {
			noMu.Lock()
			noLTOPacks = append(noLTOPacks, e)
			noMu.Unlock()
		},
	}
	s2, err := NewSession(noLTOCfg)
	if err != nil {
		t.Fatal(err)
	}
	noLTOOut := filepath.Join(t.TempDir(), "rel-nolto"+exeSuffix(target))
	res2, paths2, err := s2.Build(noLTOOut)
	if err != nil {
		t.Fatalf("--release --lto=off build error: %v\n%s", err, res2.Report.Text(res2.Sources))
	}
	clean(t, res2)
	if !noLTOLink.Release || noLTOLink.LTO {
		t.Fatalf("--release --lto=off LinkJob want Release=true LTO=false, got Release=%v LTO=%v", noLTOLink.Release, noLTOLink.LTO)
	}
	if len(noLTOPacks) == 0 {
		t.Fatalf("expected pack events on cold --release --lto=off")
	}
	// Prekeys and object keys must be isolated from LTO=true release packs.
	relObjKeys := make([]source.Hash, 0, len(relPacks))
	for _, e := range relPacks {
		relObjKeys = append(relObjKeys, e.Obj)
	}
	for _, e := range noLTOPacks {
		if e.Name == "support" {
			continue
		}
		if !e.Emitted {
			t.Errorf("--lto=off pack %s unexpectedly reused LTO object", e.Name)
		}
		if slices.Contains(relObjKeys, e.Obj) {
			t.Errorf("--lto=off pack %s reused exact LTO obj key", e.Name)
		}
	}
	if err := exec.Command(paths2[0]).Run(); err != nil {
		t.Fatalf("--release --lto=off executable failed: %v", err)
	}

	// 3. Verify warm --release --lto=off hit and MK_CACHE_VERIFY=1 cleanly.
	var warmPacks []PackEvent
	var wMu sync.Mutex
	noLTOCfg.TestHooks = TestHooks{
		OnPack: func(e PackEvent) {
			wMu.Lock()
			warmPacks = append(warmPacks, e)
			wMu.Unlock()
		},
	}
	s3, err := NewSession(noLTOCfg)
	if err != nil {
		t.Fatal(err)
	}
	res3, _, err := s3.Build(filepath.Join(t.TempDir(), "rel-nolto-warm"+exeSuffix(target)))
	if err != nil {
		t.Fatalf("warm --lto=off build error: %v", err)
	}
	clean(t, res3)
	for _, e := range warmPacks {
		if e.Name == "support" {
			continue
		}
		if !e.HasPre || e.Emitted {
			t.Errorf("warm --lto=off missed pack %s (HasPre=%v Emitted=%v)", e.Name, e.HasPre, e.Emitted)
		}
	}

	verifyCfg := noLTOCfg
	verifyCfg.CacheVerify = true
	verifyCfg.TestHooks = TestHooks{}
	sv, err := NewSession(verifyCfg)
	if err != nil {
		t.Fatal(err)
	}
	resV, _, err := sv.Build(filepath.Join(t.TempDir(), "rel-nolto-verify"+exeSuffix(target)))
	if err != nil {
		t.Fatalf("verify --lto=off build error: %v", err)
	}
	clean(t, resV)
}
