// Why: a macOS program reaches AppKit's and QuartzCore's classes through
// the Objective-C runtime (objc_getClass), by a string no extern names, so
// a framework it links must be loaded whether or not the bin calls a C
// function of it.
//
// What: TestMacOSFrameworkKept (every framework link is loaded, the root's
// and a dependency's, while an unused dynamic link stays off the line) and
// TestMacOSFrameworkArchiveWins (a name an archive defines binds to the
// archive's member, not to a kept framework that exports it too).
//
// How: stubs are TAPI text written by the test; the executables are
// cross-linked for both macOS targets, dev and release, and read with
// debug/macho.

package driver

import (
	"debug/macho"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

const (
	appKitInstall     = "/System/Library/Frameworks/AppKit.framework/Versions/C/AppKit"
	quartzCoreInstall = "/System/Library/Frameworks/QuartzCore.framework/Versions/A/QuartzCore"
	metalInstall      = "/System/Library/Frameworks/Metal.framework/Versions/A/Metal"
)

// TestMacOSFrameworkKept: a bin that calls only objc_getClass (libobjc's)
// and links AppKit and QuartzCore as frameworks loads libSystem, libobjc,
// AppKit and QuartzCore, in that order, with the frameworks' stubs on the
// link line; Metal, linked "dynamic" by its stub first and "framework" by a
// copy of it, is loaded once; a dependency's framework is loaded after the
// root's libraries; libmkunused.dylib, a dynamic link nothing uses, stays
// off the line.
func TestMacOSFrameworkKept(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	var links, depLinks []string
	for _, tg := range macosTargets {
		links = append(links,
			linkLit("libobjc.A.dylib", "dynamic", "sdk/libobjc.tbd", tg.Name),
			linkLit("AppKit", "framework", "sdk/AppKit.tbd", tg.Name),
			linkLit("libmkunused.dylib", "dynamic", "sdk/unused.tbd", tg.Name),
			linkLit("Metal", "dynamic", "sdk/Metal.tbd", tg.Name),
			linkLit("Metal", "framework", "sdk/Metal-copy.tbd", tg.Name),
			linkLit("QuartzCore", "framework", "sdk/QuartzCore.tbd", tg.Name))
		depLinks = append(depLinks, linkLit("CoreText", "framework", "sdk/CoreText.tbd", tg.Name))
	}
	metal := machoTBD(metalInstall, "_MTLCreateSystemDefaultDevice")
	writeFiles(t, ws, map[string]string{
		"app/pkg.mk": manifest(map[string]string{"name": `"ffi"`,
			"bins":           `[pkg.Bin(name: "ffi", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"unsafe_modules": `["app"]`, "deps": "[" + pathDep("dep", "../dep") + "]", "links": "[" + joinLinks(links) + "]"}),
		"app/app/main.mk":        ffiMain("import dep.src\n\nextern objc_getClass(name: i64): i64", "objc_getClass(0) + i64(src.Dep())"),
		"app/sdk/libobjc.tbd":    machoTBD("/usr/lib/libobjc.A.dylib", "_objc_getClass", "_sel_registerName", "_objc_msgSend"),
		"app/sdk/AppKit.tbd":     machoTBD(appKitInstall, "_NSApplicationMain", "_NSApp"),
		"app/sdk/QuartzCore.tbd": machoTBD(quartzCoreInstall, "_CACurrentMediaTime"),
		"app/sdk/unused.tbd":     machoTBD("/usr/lib/libmkunused.dylib", "_MkUnused"),
		"app/sdk/Metal.tbd":      metal,
		"app/sdk/Metal-copy.tbd": metal,
		"dep/pkg.mk": manifest(map[string]string{"name": `"dep"`, "unsafe_modules": `["src"]`,
			"links": "[" + joinLinks(depLinks) + "]"}),
		"dep/sdk/CoreText.tbd": machoTBD("/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText", "_CTFontCreateWithName"),
		"dep/src/d.mk":         "export Dep(): int {\n    return 1\n}\n",
	})
	root := filepath.Join(ws, "app")
	for _, tg := range macosTargets {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(tg.Name+"/"+prof.String(), func(t *testing.T) {
				exe, job, r := macosBuild(t, root, tg, prof, filepath.Join(t.TempDir(), "cache"))
				if exe == "" {
					t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
				}
				want := []string{filepath.Join(root, "sdk", "libobjc.tbd"), filepath.Join(root, "sdk", "AppKit.tbd"),
					filepath.Join(root, "sdk", "Metal.tbd"), filepath.Join(root, "sdk", "QuartzCore.tbd"),
					filepath.Join(ws, "dep", "sdk", "CoreText.tbd")}
				if len(job.Libs) < 1 || !slices.Equal(job.Libs[1:], want) {
					t.Errorf("link inputs %q, want libSystem's stub then %q", job.Libs, want)
				}
				f, err := macho.Open(exe)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				libs, _ := loadDylibs(t, f)
				wantLibs := []string{toolchain.LibSystemPath, "/usr/lib/libobjc.A.dylib", appKitInstall, metalInstall, quartzCoreInstall,
					"/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText"}
				if !slices.Equal(libs, wantLibs) {
					t.Errorf("LC_LOAD_DYLIB %q, want %q", libs, wantLibs)
				}
			})
		}
	}
}

// joinLinks is a manifest's list of link literals.
func joinLinks(links []string) string {
	out := ""
	for i, l := range links {
		if i > 0 {
			out += ", "
		}
		out += l
	}
	return out
}

// readText is the file p's bytes as a string.
func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestMacOSFrameworkArchiveWins: MkTwice, which the static link's member
// defines and the framework MkKit's stub exports too, is the executable's
// own definition, not an import, while MkKit is still loaded.
func TestMacOSFrameworkArchiveWins(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	const kit = "/Library/Frameworks/MkKit.framework/Versions/A/MkKit"
	for _, tg := range macosTargets {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(tg.Name+"/"+prof.String(), func(t *testing.T) {
				ar := filepath.Join(t.TempDir(), "libmktwice.a")
				machoArchive(t, tools, ar, tg, plainSrc)
				files := map[string]string{
					"pkg.mk": ffiManifest([]string{linkLit("mktwice", "static", "lib/libmktwice.a", tg.Name),
						linkLit("MkKit", "framework", "sdk/MkKit.tbd", tg.Name)}),
					"lib/libmktwice.a": readText(t, ar),
					"sdk/MkKit.tbd":    machoTBD(kit, "_MkTwice", "_MkKitOther"),
					"app/main.mk":      ffiMain("extern MkTwice(a: i32): i32", "MkTwice(3)"),
				}
				exe, _, r := macosBuild(t, writeTree(t, files), tg, prof, filepath.Join(t.TempDir(), "cache"))
				if exe == "" {
					t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
				}
				f, err := macho.Open(exe)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if libs, _ := loadDylibs(t, f); !slices.Contains(libs, kit) {
					t.Errorf("LC_LOAD_DYLIB %q, want %s", libs, kit)
				}
				if syms, _ := f.ImportedSymbols(); slices.Contains(syms, "_MkTwice") {
					t.Errorf("imports _MkTwice (%q): the framework took the archive's name", syms)
				}
				defined := false
				for _, s := range f.Symtab.Syms {
					if s.Name == "_MkTwice" && s.Type&0x0e == 0x0e {
						defined = true
					}
				}
				if !defined && prof == types.Dev {
					t.Errorf("_MkTwice is not defined in the executable")
				}
			})
		}
	}
}
