// Why: a macOS package links Apple frameworks, system and third-party
// dylibs and static archives through pkg.Link, and no Mac runs the result
// here, so the manifest check, the link job and the Mach-O file are what
// can be verified.
//
// What: TestMacOSLinkValidate (each fault of a macOS link, and the good
// forms checking clean), TestMacOSLinkBuild (the link job and the load
// commands of a cross-linked executable for both macOS targets, dev and
// release, and a second build's bytes), TestMacOSLinkRelink (a changed stub
// relinks), and the E0001 tests of an extern var, an archive constructor and
// an undefined symbol; the helpers machoTBD, machoDylib and machoArchive.
//
// How: stubs are TAPI text written by the test; dylibs and archives are
// cross-built from C in t.TempDir() with the discovered clang, ld64.lld and
// llvm-ar, and the executables read with debug/macho.

package driver

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// machoTBD is a TAPI version 4 stub for both macOS architectures with the
// install name and the exported symbols (Mach-O names, '_' included), the
// list broken over two lines as Apple's stubs break theirs.
func machoTBD(install string, syms ...string) string {
	var b strings.Builder
	b.WriteString("--- !tapi-tbd\ntbd-version:     4\ntargets:         [ x86_64-macos, x86_64-maccatalyst, arm64-macos,\n                   arm64-maccatalyst ]\n")
	b.WriteString("install-name:    '" + install + "'\ncurrent-version: 343.14\n")
	b.WriteString("exports:\n  - targets:         [ x86_64-macos, arm64-macos ]\n    symbols:         [ ")
	for i, s := range syms {
		if i > 0 {
			b.WriteString(",\n                       ")
		}
		b.WriteString(s)
	}
	b.WriteString(" ]\n    objc-classes:    [ MkObjcThing ]\n    weak-symbols:    [ _MkWeakThing ]\n...\n")
	return b.String()
}

// umbrellaTBD is a two-document stub: libmkumb.dylib re-exports
// libmkinner.dylib, whose document is inlined and which exports MkInner.
const umbrellaTBD = `--- !tapi-tbd
tbd-version:     4
targets:         [ x86_64-macos, arm64-macos ]
install-name:    '/usr/lib/libmkumb.dylib'
current-version: 7
reexported-libraries:
  - targets:         [ x86_64-macos, arm64-macos ]
    libraries:       [ '/usr/lib/system/libmkinner.dylib' ]
exports:
  - targets:         [ x86_64-macos, arm64-macos ]
    symbols:         [ _MkUmbrella ]
--- !tapi-tbd
tbd-version:     4
targets:         [ x86_64-macos, arm64-macos ]
install-name:    '/usr/lib/system/libmkinner.dylib'
parent-umbrella:
  - targets:         [ x86_64-macos, arm64-macos ]
    umbrella:        mkumb
exports:
  - targets:         [ x86_64-macos, arm64-macos ]
    symbols:         [ _MkInner ]
...
`

// v3TBD is a TAPI version 3 stub (archs, not targets).
const v3TBD = `--- !tapi-tbd-v3
archs:           [ x86_64, arm64 ]
platform:        macosx
install-name:    /usr/lib/libmkv3.dylib
current-version: 2
exports:
  - archs:           [ x86_64, arm64 ]
    symbols:         [ _MkV3 ]
...
`

// v5TBD is a TAPI version 5 stub (JSON).
const v5TBD = `{"tapi_tbd_version": 5, "main_library": {"target_info": [{"target": "x86_64-macos"}, {"target": "arm64-macos"}],
 "install_names": [{"name": "/usr/lib/libmkv5.dylib"}],
 "exported_symbols": [{"text": {"global": ["_MkV5Fn"]}, "data": {"global": ["_MkV5Data"]}}]}}
`

// machoTriple is clang's triple for a macOS target.
func machoTriple(target types.Target) string {
	if target.Arch == types.ArchArm64 {
		return "arm64-apple-macos11"
	}
	return "x86_64-apple-macos11"
}

// machoArch is ld64's -arch for a macOS target.
func machoArch(target types.Target) string {
	if target.Arch == types.ArchArm64 {
		return "arm64"
	}
	return "x86_64"
}

// machoDylib cross-links the C text src into a dylib for target at out,
// whose install name is install, against a libSystem stub.
func machoDylib(t *testing.T, tools *toolchain.Tools, out string, target types.Target, install, src string) {
	t.Helper()
	dir := t.TempDir()
	obj := cObject(t, tools, dir, "dy", machoTriple(target), src)
	sys := filepath.Join(dir, "libSystem.tbd")
	if err := os.WriteFile(sys, []byte(toolchain.TBD(nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	cTool(t, tools, dir, "ld64.lld", "-dylib", "-arch", machoArch(target), "-platform_version", "macos", "11.0", "11.0",
		"-install_name", install, "-o", out, obj, sys)
}

// machoArchive cross-builds a static archive of the C texts srcs (one member
// each, m0.o, m1.o, ...) for target at out, in the Darwin ar format.
func machoArchive(t *testing.T, tools *toolchain.Tools, out string, target types.Target, srcs ...string) {
	t.Helper()
	dir := t.TempDir()
	var objs []string
	for i, src := range srcs {
		objs = append(objs, cObject(t, tools, dir, "m"+string(rune('0'+i)), machoTriple(target), src))
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}
	cTool(t, tools, dir, "llvm-ar", append([]string{"rcs", "--format=darwin", out}, objs...)...)
}

var macosTargets = []types.Target{types.Aarch64Macos, types.X86_64Macos}

// TestMacOSLinkValidate: every macOS form of pkg.Link checks clean (a
// framework's stub, a dylib's stub of version 3, 4 and 5, a multi-document
// stub, a static archive, on both macOS targets), and each fault is one E0202
// reason link at the field that is wrong.
func TestMacOSLinkValidate(t *testing.T) {
	t.Parallel()
	const a, x = "aarch64-macos", "x86_64-macos"
	files := map[string]string{
		"app/main.mk":        "export Main(sys: &System) {\n}\n",
		"sdk/Metal.tbd":      machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCreateSystemDefaultDevice"),
		"sdk/AppKit.tbd":     machoTBD("/System/Library/Frameworks/AppKit.framework/Versions/C/AppKit", "_NSApplicationMain"),
		"sdk/libobjc.tbd":    machoTBD("/usr/lib/libobjc.A.dylib", "_objc_getClass", "_sel_registerName"),
		"sdk/umb.tbd":        umbrellaTBD,
		"sdk/v3.tbd":         v3TBD,
		"sdk/v5.tbd":         v5TBD,
		"sdk/rpath.tbd":      machoTBD("@rpath/libmkr.dylib", "_MkR"),
		"sdk/armonly.tbd":    strings.Replace(machoTBD("/usr/lib/libmkarm.dylib", "_MkArm"), "targets:         [ x86_64-macos, x86_64-maccatalyst, arm64-macos,\n                   arm64-maccatalyst ]", "targets:         [ arm64-macos ]", 1),
		"sdk/bad.tbd":        "--- !tapi-tbd\ntbd-version: 4\ntargets: [ arm64-macos\n",
		"sdk/noinstall.tbd":  "--- !tapi-tbd\ntbd-version:     4\ntargets:         [ arm64-macos ]\n...\n",
		"sdk/reexgone.tbd":   strings.Replace(umbrellaTBD, "install-name:    '/usr/lib/system/libmkinner.dylib'", "install-name:    '/usr/lib/system/libmkother.dylib'", 1),
		"lib/fake.dylib":     "not a Mach-O file",
		"lib/x.def":          "MkX\n",
		"lib/libmkx.a":       "!<arch>\n",
		"lib/x.lib":          "!<arch>\n",
		"sdk/Metal-copy.tbd": machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCreateSystemDefaultDevice"),
	}
	for _, tc := range []struct {
		name, link, field string
	}{
		{"framework on x86_64-linux", linkLit("Metal", "framework", "sdk/Metal.tbd", "x86_64-linux"), "links[0].kind"},
		{"framework on aarch64-linux", linkLit("Metal", "framework", "sdk/Metal.tbd", "aarch64-linux"), "links[0].kind"},
		{"framework on windows", linkLit("Metal", "framework", "sdk/Metal.tbd", "x86_64-windows"), "links[0].kind"},
		{"framework separator", linkLit("Frameworks/Metal", "framework", "sdk/Metal.tbd", a), "links[0].name"},
		{"framework no path", linkLit("Metal", "framework", "", a), "links[0].path"},
		{"framework def", linkLit("Metal", "framework", "lib/x.def", a), "links[0].path"},
		{"framework other name", linkLit("CoreText", "framework", "sdk/Metal.tbd", a), "links[0].name"},
		{"framework dotted name", linkLit("Metal.framework", "framework", "sdk/Metal.tbd", a), "links[0].name"},
		{"framework of a dylib", linkLit("libobjc.A.dylib", "framework", "sdk/libobjc.tbd", x), "links[0].kind"},
		{"dynamic no path", linkLit("libobjc.A.dylib", "dynamic", "", a), "links[0].path"},
		{"dynamic def", linkLit("libobjc.A.dylib", "dynamic", "lib/x.def", x), "links[0].path"},
		{"dynamic so", linkLit("libobjc.A.dylib", "dynamic", "lib/x.so", a), "links[0].path"},
		{"dynamic separator", linkLit("/usr/lib/libobjc.A.dylib", "dynamic", "sdk/libobjc.tbd", a), "links[0].name"},
		{"dynamic other name", linkLit("libobjc.dylib", "dynamic", "sdk/libobjc.tbd", a), "links[0].name"},
		{"dynamic rpath", linkLit("libmkr.dylib", "dynamic", "sdk/rpath.tbd", a), "links[0].path"},
		{"dynamic arch missing", linkLit("libmkarm.dylib", "dynamic", "sdk/armonly.tbd", x), "links[0].path"},
		{"dynamic malformed", linkLit("libmkbad.dylib", "dynamic", "sdk/bad.tbd", a), "links[0].path"},
		{"dynamic no install name", linkLit("libmkbad.dylib", "dynamic", "sdk/noinstall.tbd", a), "links[0].path"},
		{"dynamic re-export not held", linkLit("libmkumb.dylib", "dynamic", "sdk/reexgone.tbd", a), "links[0].path"},
		{"dynamic not Mach-O", linkLit("libfake.dylib", "dynamic", "lib/fake.dylib", a), "links[0].path"},
		{"dynamic missing", linkLit("libnone.dylib", "dynamic", "sdk/none.tbd", a), "links[0].path"},
		{"static no path", linkLit("mkx", "static", "", a), "links[0].path"},
		{"static lib", linkLit("mkx", "static", "lib/x.lib", x), "links[0].path"},
		{"static tbd", linkLit("mkx", "static", "sdk/libobjc.tbd", a), "links[0].path"},
		{"static missing", linkLit("mkx", "static", "lib/none.a", a), "links[0].path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree := map[string]string{"pkg.mk": ffiManifest([]string{tc.link})}
			for p, s := range files {
				tree[p] = s
			}
			r := check(t, Config{Root: writeTree(t, tree), StdDir: fakeStd(t)})
			got := lines(r)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0202") || !strings.HasPrefix(got[0], "pkg.mk:") {
				t.Fatalf("want one E0202 in pkg.mk, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			if fact(d, "reason") != "link" || fact(d, "manifest") != tc.field {
				t.Errorf("reason %q at %q, want link at %s: %s", fact(d, "reason"), fact(d, "manifest"), tc.field, d.Message)
			}
		})
	}
	var good []string
	for _, tg := range []string{a, x} {
		good = append(good,
			linkLit("Metal", "framework", "sdk/Metal.tbd", tg),
			linkLit("AppKit", "framework", "sdk/AppKit.tbd", tg),
			linkLit("libobjc.A.dylib", "dynamic", "sdk/libobjc.tbd", tg),
			linkLit("libmkumb.dylib", "dynamic", "sdk/umb.tbd", tg),
			linkLit("libmkv3.dylib", "dynamic", "sdk/v3.tbd", tg),
			linkLit("libmkv5.dylib", "dynamic", "sdk/v5.tbd", tg),
			linkLit("mkx", "static", "lib/libmkx.a", tg))
	}
	good = append(good, linkLit("libmkarm.dylib", "dynamic", "sdk/armonly.tbd", a))
	tree := map[string]string{"pkg.mk": ffiManifest(good)}
	for p, s := range files {
		tree[p] = s
	}
	clean(t, check(t, Config{Root: writeTree(t, tree), StdDir: fakeStd(t)}))
}

// macosLinkFiles is a package using every kind of macOS link, for target
// tg's architecture: Metal (a framework, used), CoreText (a framework, no
// name of it used), libmkumb.dylib (a two-document stub, used through its
// re-exported library), libmkfoo.dylib (a cross-linked dylib whose install
// name is @executable_path/libmkfoo.dylib, used) and mktwice (a static
// archive whose member calls strlen, which std.libc defines). Links for
// both macOS targets are listed; only the build target's apply.
func macosLinkFiles(t *testing.T, tools *toolchain.Tools) map[string]string {
	t.Helper()
	files := map[string]string{
		"sdk/Metal.tbd":    machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCopyAllDevices", "_MTLCreateSystemDefaultDevice"),
		"sdk/CoreText.tbd": machoTBD("/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText", "_CTFontCreateWithName"),
		"sdk/umb.tbd":      umbrellaTBD,
		"app/main.mk": ffiMain("extern MTLCreateSystemDefaultDevice(): i64\nextern MkInner(a: i64): i64\nextern MkFooAdd(a: i32, b: i32): i32\nextern MkTwice(a: i32): i32",
			"MTLCreateSystemDefaultDevice() + MkInner(1) + i64(MkFooAdd(1, 2)) + i64(MkTwice(3))"),
	}
	var links []string
	for _, tg := range macosTargets {
		dir := t.TempDir()
		dylib := filepath.Join(dir, "libmkfoo.dylib")
		machoDylib(t, tools, dylib, tg, "@executable_path/libmkfoo.dylib", "int MkFooAdd(int a, int b) { return a + b; }\n")
		ar := filepath.Join(dir, "libmktwice.a")
		machoArchive(t, tools, ar, tg, "extern unsigned long strlen(const char *);\nint MkTwice(int a) { return (int)strlen(\"ab\") * a; }\n")
		for rel, src := range map[string]string{"lib/" + tg.Name + "/libmkfoo.dylib": dylib, "lib/" + tg.Name + "/libmktwice.a": ar} {
			b, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			files[rel] = string(b)
		}
		links = append(links,
			linkLit("Metal", "framework", "sdk/Metal.tbd", tg.Name),
			linkLit("CoreText", "framework", "sdk/CoreText.tbd", tg.Name),
			linkLit("libmkumb.dylib", "dynamic", "sdk/umb.tbd", tg.Name),
			linkLit("libmkfoo.dylib", "dynamic", "lib/"+tg.Name+"/libmkfoo.dylib", tg.Name),
			linkLit("mktwice", "static", "lib/"+tg.Name+"/libmktwice.a", tg.Name))
	}
	files["pkg.mk"] = ffiManifest(links)
	return files
}

// macosBuild builds root for target and profile with the cache cacheDir
// ("" for the session's default), recording the link job, and returns the
// executable ("" on a diagnostic) and the result.
func macosBuild(t *testing.T, root string, target types.Target, prof types.Profile, cacheDir string) (string, toolchain.LinkJob, Result) {
	t.Helper()
	tools := needTools(t)
	var job toolchain.LinkJob
	cfg := Config{Root: root, StdDir: ffiStd(), Target: target, Profile: prof, Tools: tools, Jobs: 4, CacheDir: cacheDir}
	cfg.TestHooks.OnLink = func(j toolchain.LinkJob) { job = j }
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r, paths, err := s.Build(filepath.Join(t.TempDir(), "ffi"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Report.Diags) > 0 || len(paths) != 1 {
		return "", job, r
	}
	return paths[0], job, r
}

// loadDylibs is the install names of a Mach-O file's LC_LOAD_DYLIB
// commands, in order, with each one's current version.
func loadDylibs(t *testing.T, f *macho.File) (names []string, versions []uint32) {
	t.Helper()
	for _, l := range f.Loads {
		if d, ok := l.(*macho.Dylib); ok {
			names = append(names, d.Name)
			versions = append(versions, d.CurrentVersion)
		}
	}
	return names, versions
}

// TestMacOSLinkBuild: for aarch64-macos and x86_64-macos, dev and release,
// the link job takes libSystem's stub, then Metal's and CoreText's stubs
// (CoreText, a framework, though no name of it is used), the umbrella stub
// and libmkfoo.dylib as inputs, and the archive after the objects. The
// executable loads libSystem, Metal, CoreText, libmkumb and
// @executable_path/libmkfoo.dylib, in that order, imports the
// three functions from them, defines MkTwice and strlen itself, has LC_MAIN
// (and LC_CODE_SIGNATURE on arm64), has libmkfoo.dylib copied beside it,
// and a second build of a copy of the package, from another cache, gives
// the same bytes.
func TestMacOSLinkBuild(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	files := macosLinkFiles(t, tools)
	root, copyRoot := writeTree(t, files), writeTree(t, files)
	for _, tg := range macosTargets {
		for _, prof := range []types.Profile{types.Dev, types.Release} {
			t.Run(tg.Name+"/"+prof.String(), func(t *testing.T) {
				exe, job, r := macosBuild(t, root, tg, prof, filepath.Join(t.TempDir(), "cache"))
				if exe == "" {
					t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
				}
				if len(job.Libs) != 5 || filepath.Base(job.Libs[0]) != "libSystem.tbd" {
					t.Fatalf("link inputs %q, want libSystem's stub and four libraries", job.Libs)
				}
				wantLibs := []string{filepath.Join(root, "sdk", "Metal.tbd"), filepath.Join(root, "sdk", "CoreText.tbd"), filepath.Join(root, "sdk", "umb.tbd"),
					filepath.Join(root, "lib", tg.Name, "libmkfoo.dylib")}
				if !slices.Equal(job.Libs[1:], wantLibs) {
					t.Errorf("link inputs %q, want %q after libSystem's stub", job.Libs[1:], wantLibs)
				}
				if want := []string{filepath.Join(root, "lib", tg.Name, "libmktwice.a")}; !slices.Equal(job.Archives, want) {
					t.Errorf("archives %q, want %q", job.Archives, want)
				}
				f, err := macho.Open(exe)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				libs, _ := loadDylibs(t, f)
				want := []string{toolchain.LibSystemPath, "/System/Library/Frameworks/Metal.framework/Versions/A/Metal",
					"/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText", "/usr/lib/libmkumb.dylib", "@executable_path/libmkfoo.dylib"}
				if !slices.Equal(libs, want) {
					t.Errorf("LC_LOAD_DYLIB %q, want %q", libs, want)
				}
				syms, err := f.ImportedSymbols()
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range []string{"_MTLCreateSystemDefaultDevice", "_MkInner", "_MkFooAdd"} {
					if !slices.Contains(syms, s) {
						t.Errorf("imports %q, want %s among them", syms, s)
					}
				}
				for _, s := range []string{"_MkTwice", "_strlen", "_CTFontCreateWithName", "_MTLCopyAllDevices"} {
					if slices.Contains(syms, s) {
						t.Errorf("imports %s", s)
					}
				}
				cmds := map[uint32]bool{}
				for _, l := range f.Loads {
					if b := l.Raw(); len(b) >= 4 {
						cmds[binary.LittleEndian.Uint32(b)] = true
					}
				}
				if !cmds[lcMain] || cmds[lcCodeSignature] != (tg.Arch == types.ArchArm64) {
					t.Errorf("LC_MAIN %v, LC_CODE_SIGNATURE %v on %s", cmds[lcMain], cmds[lcCodeSignature], tg.Name)
				}
				copied, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "libmkfoo.dylib"))
				if err != nil {
					t.Fatalf("libmkfoo.dylib not beside the executable: %v", err)
				}
				if src, _ := os.ReadFile(filepath.Join(root, "lib", tg.Name, "libmkfoo.dylib")); !bytes.Equal(copied, src) {
					t.Errorf("the copy of libmkfoo.dylib differs from the link's file")
				}
				again, _, r2 := macosBuild(t, copyRoot, tg, prof, filepath.Join(t.TempDir(), "cache2"))
				if again == "" {
					t.Fatalf("second build:\n%s", r2.Report.Text(r2.Sources))
				}
				a, _ := os.ReadFile(exe)
				b, _ := os.ReadFile(again)
				if !bytes.Equal(a, b) {
					t.Errorf("two builds differ: %d and %d bytes", len(a), len(b))
				}
			})
		}
	}
}

// TestMacOSLinkRelink: a stub whose content changes relinks on a warm
// cache: the executable records the new current version of Metal.
func TestMacOSLinkRelink(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	files := macosLinkFiles(t, tools)
	root := writeTree(t, files)
	cache := filepath.Join(t.TempDir(), "cache")
	version := func() uint32 {
		exe, _, r := macosBuild(t, root, types.Aarch64Macos, types.Dev, cache)
		if exe == "" {
			t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
		}
		f, err := macho.Open(exe)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		names, versions := loadDylibs(t, f)
		i := slices.Index(names, "/System/Library/Frameworks/Metal.framework/Versions/A/Metal")
		if i < 0 {
			t.Fatalf("no Metal in %q", names)
		}
		return versions[i]
	}
	before := version()
	stub := strings.Replace(files["sdk/Metal.tbd"], "current-version: 343.14", "current-version: 355.1", 1)
	if err := os.WriteFile(filepath.Join(root, "sdk", "Metal.tbd"), []byte(stub), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := version(); after == before || after != 355<<16|1<<8 {
		t.Errorf("Metal's current version %#x after the stub changed (before %#x), want %#x", after, before, 355<<16|1<<8)
	}
}

// macosFault builds the package of files for aarch64-macos and returns the
// diagnostics, failing when the build succeeds.
func macosFault(t *testing.T, files map[string]string) Result {
	t.Helper()
	_, _, r := macosBuild(t, writeTree(t, files), types.Aarch64Macos, types.Dev, "")
	if len(r.Report.Diags) == 0 {
		t.Fatal("the build succeeded")
	}
	return r
}

// TestMacOSLinkExternVar: an extern var that a macOS library's stub names
// is E0001 at its declaration: only functions resolve to a library.
func TestMacOSLinkExternVar(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, path, stub string }{
		{"v4", "sdk/libmkdata.tbd", machoTBD("/usr/lib/libmkdata.dylib", "_MkData")},
		{"v5 data", "sdk/libmkdata.tbd", strings.ReplaceAll(strings.ReplaceAll(v5TBD, "libmkv5", "libmkdata"), "_MkV5Data", "_MkData")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := macosFault(t, map[string]string{
				"pkg.mk":      ffiManifest([]string{linkLit("libmkdata.dylib", "dynamic", tc.path, "aarch64-macos")}),
				tc.path:       tc.stub,
				"app/main.mk": ffiMain("extern var MkData: i32", "MkData"),
			})
			if got := codes(r); len(got) != 1 || got[0] != "E0001" {
				t.Fatalf("codes %q, want one E0001\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			if fact(d, "symbol") != "MkData" || !strings.HasPrefix(lines(r)[0], "app") {
				t.Errorf("symbol %q at %q: %s", fact(d, "symbol"), lines(r), d.Message)
			}
		})
	}
}

// TestMacOSLinkArchiveFaults: a pulled Mach-O archive member with a static
// constructor, with thread-local storage, or calling a name nothing
// supplies is E0001 naming the archive and the member; the undefined
// symbol is named as C spells it, without Mach-O's '_'.
func TestMacOSLinkArchiveFaults(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	for _, tc := range []struct{ name, src, symbol, text string }{
		{"constructor", "static volatile int mkstate;\n__attribute__((constructor)) static void mkinit(void) { mkstate = 2; }\nint MkTwice(int a) { return a * mkstate; }\n", "", "constructors"},
		{"thread-local", "_Thread_local int mkcount;\nint MkTwice(int a) { mkcount += a; return mkcount; }\n", "", "thread-local"},
		{"undefined", "extern int MkNothere(int);\nint MkTwice(int a) { return MkNothere(a) * 2; }\n", "MkNothere", "member m0.o, calls MkNothere"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ar := filepath.Join(t.TempDir(), "libmktwice.a")
			machoArchive(t, tools, ar, types.Aarch64Macos, tc.src)
			b, err := os.ReadFile(ar)
			if err != nil {
				t.Fatal(err)
			}
			r := macosFault(t, map[string]string{
				"pkg.mk":           ffiManifest([]string{linkLit("mktwice", "static", "lib/libmktwice.a", "aarch64-macos")}),
				"lib/libmktwice.a": string(b),
				"app/main.mk":      ffiMain("extern MkTwice(a: i32): i32", "MkTwice(3)"),
			})
			if got := codes(r); len(got) != 1 || got[0] != "E0001" {
				t.Fatalf("codes %q, want one E0001\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			if !strings.Contains(d.Message, tc.text) || !strings.Contains(d.Message, "mktwice") || fact(d, "symbol") != tc.symbol && tc.symbol != "" {
				t.Errorf("message %q, symbol %q; want %q and symbol %q", d.Message, fact(d, "symbol"), tc.text, tc.symbol)
			}
		})
	}
}

// TestMacOSLinkUndefined: an extern no library of the bin supplies fails
// the link with E0001 naming the symbol as Mk spells it and the libraries
// searched.
func TestMacOSLinkUndefined(t *testing.T) {
	t.Parallel()
	r := macosFault(t, map[string]string{
		"pkg.mk":        ffiManifest([]string{linkLit("Metal", "framework", "sdk/Metal.tbd", "aarch64-macos")}),
		"sdk/Metal.tbd": machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCreateSystemDefaultDevice"),
		"app/main.mk":   ffiMain("extern MTLCreateSystemDefaultDevice(): i64\nextern MkMissing(): i64", "MTLCreateSystemDefaultDevice() + MkMissing()"),
	})
	if got := codes(r); len(got) != 1 || got[0] != "E0001" {
		t.Fatalf("codes %q, want one E0001\n%s", got, r.Report.Text(r.Sources))
	}
	d := r.Report.Diags[0].Diag
	if fact(d, "symbol") != "MkMissing" || !strings.Contains(d.Message, "searched") || !strings.Contains(d.Message, "Metal (links[0])") {
		t.Errorf("symbol %q: %s", fact(d, "symbol"), d.Message)
	}
}

// TestMacOSLinkOrder: extern resolution on macOS. Of two libraries
// exporting one name the first in manifest order is loaded, and the other
// is left off the line; a library whose only used name std's libSystem
// list holds (write) is left off; two links whose stubs record one install
// name load it once; a universal dylib links for either architecture and is
// copied beside the executable; a dependency's framework link applies to
// the root's bin, after the root's own libraries.
func TestMacOSLinkOrder(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	ws := t.TempDir()
	dir := t.TempDir()
	var thins []string
	for _, tg := range macosTargets {
		p := filepath.Join(dir, tg.Name, "libmkfat.dylib")
		machoDylib(t, tools, p, tg, "@executable_path/libmkfat.dylib", "int MkFat(void) { return 5; }\n")
		thins = append(thins, p)
	}
	fat := filepath.Join(ws, "app", "lib", "libmkfat.dylib")
	if err := os.MkdirAll(filepath.Dir(fat), 0o755); err != nil {
		t.Fatal(err)
	}
	fatDylib(t, fat, thins...)
	metal := machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCreateSystemDefaultDevice")
	var links, depLinks []string
	for _, tg := range macosTargets {
		links = append(links,
			linkLit("libmkfirst.dylib", "dynamic", "sdk/first.tbd", tg.Name),
			linkLit("libmksecond.dylib", "dynamic", "sdk/second.tbd", tg.Name),
			linkLit("libmkwrite.dylib", "dynamic", "sdk/write.tbd", tg.Name),
			linkLit("Metal", "framework", "sdk/Metal.tbd", tg.Name),
			linkLit("Metal", "framework", "sdk/Metal-copy.tbd", tg.Name),
			linkLit("libmkfat.dylib", "dynamic", "lib/libmkfat.dylib", tg.Name))
		depLinks = append(depLinks, linkLit("CoreText", "framework", "sdk/CoreText.tbd", tg.Name))
	}
	writeFiles(t, ws, map[string]string{
		"app/pkg.mk": manifest(map[string]string{"name": `"ffi"`,
			"bins":           `[pkg.Bin(name: "ffi", root: "app", link_script: "", cpu: "", subsystem: "console")]`,
			"unsafe_modules": `["app"]`, "deps": "[" + pathDep("dep", "../dep") + "]", "links": "[" + strings.Join(links, ", ") + "]"}),
		"app/app/main.mk": ffiMain("import dep.src\n\nextern Pick(): i32\nextern MTLCreateSystemDefaultDevice(): i64\nextern MkFat(): i32",
			"i64(Pick()) + MTLCreateSystemDefaultDevice() + i64(MkFat()) + i64(src.Dep())"),
		"app/sdk/first.tbd":      machoTBD("/usr/lib/libmkfirst.dylib", "_Pick"),
		"app/sdk/second.tbd":     machoTBD("/usr/lib/libmksecond.dylib", "_Pick"),
		"app/sdk/write.tbd":      machoTBD("/usr/lib/libmkwrite.dylib", "_write"),
		"app/sdk/Metal.tbd":      metal,
		"app/sdk/Metal-copy.tbd": metal,
		"dep/pkg.mk": manifest(map[string]string{"name": `"dep"`, "unsafe_modules": `["src"]`,
			"links": "[" + strings.Join(depLinks, ", ") + "]"}),
		"dep/sdk/CoreText.tbd": machoTBD("/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText", "_CTFontCreateWithName"),
		"dep/src/d.mk":         "extern CTFontCreateWithName(): i64\n\nexport Dep(): int {\n    var n := 0\n    unsafe \"a C function\" {\n        n = int(CTFontCreateWithName())\n    }\n    return n\n}\n",
	})
	root := filepath.Join(ws, "app")
	for _, tc := range []struct {
		target types.Target
		prof   types.Profile
	}{{types.Aarch64Macos, types.Dev}, {types.X86_64Macos, types.Dev}, {types.Aarch64Macos, types.Release}} {
		t.Run(tc.target.Name+"/"+tc.prof.String(), func(t *testing.T) {
			exe, job, r := macosBuild(t, root, tc.target, tc.prof, filepath.Join(t.TempDir(), "cache"))
			if exe == "" {
				t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
			}
			want := []string{filepath.Join(root, "sdk", "first.tbd"), filepath.Join(root, "sdk", "Metal.tbd"), fat,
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
			wantLibs := []string{toolchain.LibSystemPath, "/usr/lib/libmkfirst.dylib", "/System/Library/Frameworks/Metal.framework/Versions/A/Metal",
				"@executable_path/libmkfat.dylib", "/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText"}
			if !slices.Equal(libs, wantLibs) {
				t.Errorf("LC_LOAD_DYLIB %q, want %q", libs, wantLibs)
			}
			if b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "libmkfat.dylib")); err != nil || len(b) == 0 {
				t.Errorf("libmkfat.dylib not beside the executable: %v", err)
			}
		})
	}
}
