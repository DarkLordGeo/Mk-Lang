// Why: which names a macOS library supplies decides what goes on the link
// line and which extern vars are refused, so the stub and dylib readers
// must read what ld64.lld reads, for each TAPI version and architecture.
//
// What: TestReadTAPI (the YAML and JSON stub forms and their faults),
// TestReadTAPIAgainstLLD (the names read for an architecture are the ones
// ld64.lld resolves), TestReadDylib (thin and universal dylibs and their
// faults), TestMachoMemberReading (an archive member's symbols and faults)
// and TestMachoNameFault; the helper fatDylib.
//
// How: stubs are written inline; dylibs and objects are cross-built with
// the discovered clang and ld64.lld, and a universal file is put together
// from two thin ones in the fat layout.

package driver

import (
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// sortedKeys is a name set's names, sorted.
func sortedKeys(m map[string]bool) []string { return slices.Sorted(maps.Keys(m)) }

const tapiPerTarget = `--- !tapi-tbd
tbd-version:     4
targets:         [ x86_64-macos, arm64-macos ]
# a comment line
install-name:    "/usr/lib/libmkpt.dylib"
exports:
  - targets:         [ arm64-macos ]
    symbols:         [ _ArmOnly ]
  - targets:         [ x86_64-macos ]
    symbols:         [ _X86Only ]
  - targets:         [ x86_64-macos, arm64-macos ]
    symbols:         [ '_Quoted', "_DoubleQuoted",
                       _Both ]
    objc-classes:    [ MkClass ]
    objc-ivars:      [ MkClass._ivar ]
    weak-symbols:    [ _Weak ]
    thread-local-symbols: [ _Tls ]
reexports:
  - targets:         [ arm64-macos ]
    symbols:         [ _ReArm ]
...
`

const tapiV3Reexport = `--- !tapi-tbd-v3
archs:           [ x86_64, arm64 ]
platform:        macosx
install-name:    /usr/lib/libmkouter.dylib
exports:
  - archs:           [ x86_64, arm64 ]
    re-exports:      [ /usr/lib/system/libmkin.dylib ]
    symbols:         [ _Outer ]
    weak-def-symbols: [ _OuterWeak ]
--- !tapi-tbd-v3
archs:           [ x86_64, arm64 ]
platform:        macosx
install-name:    /usr/lib/system/libmkin.dylib
exports:
  - archs:           [ arm64 ]
    symbols:         [ _InnerArm ]
--- !tapi-tbd-v3
archs:           [ x86_64, arm64 ]
platform:        macosx
install-name:    /usr/lib/system/libmknot.dylib
exports:
  - archs:           [ x86_64, arm64 ]
    symbols:         [ _NotReexported ]
...
`

const tapiV5Full = `{
  "tapi_tbd_version": 5,
  "main_library": {
    "target_info": [{"target": "x86_64-macos", "min_deployment": "11"}, {"target": "arm64-macos"}],
    "install_names": [{"name": "/usr/lib/libmkv5.dylib"}],
    "exported_symbols": [
      {"targets": ["arm64-macos"], "text": {"global": ["_V5Arm"]}},
      {"text": {"global": ["_V5Fn"], "weak": ["_V5Weak"]}, "data": {"global": ["_V5Data"], "thread_local": ["_V5Tls"], "objc_class": ["MkClass"]}}
    ],
    "reexported_libraries": [{"names": ["/usr/lib/system/libmkv5in.dylib"]}]
  },
  "libraries": [
    {"target_info": [{"target": "arm64-macos"}], "install_names": [{"name": "/usr/lib/system/libmkv5in.dylib"}],
     "exported_symbols": [{"text": {"global": ["_V5Inner"]}}]}
  ]
}
`

// TestReadTAPI: each stub form gives its install name and, for the
// architecture, the functions and data it exports as C names; Objective-C
// names and other architectures' names are left out; each malformed stub is
// an error.
func TestReadTAPI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, stub, arch, install string
		funcs, data               []string
	}{
		{"v4 per target arm64", tapiPerTarget, "arm64", "/usr/lib/libmkpt.dylib",
			[]string{"ArmOnly", "Both", "DoubleQuoted", "Quoted", "ReArm", "Weak"}, []string{"Tls"}},
		{"v4 per target x86_64", tapiPerTarget, "x86_64", "/usr/lib/libmkpt.dylib",
			[]string{"Both", "DoubleQuoted", "Quoted", "Weak", "X86Only"}, []string{"Tls"}},
		{"v4 CRLF", strings.ReplaceAll(tapiPerTarget, "\n", "\r\n"), "arm64", "/usr/lib/libmkpt.dylib",
			[]string{"ArmOnly", "Both", "DoubleQuoted", "Quoted", "ReArm", "Weak"}, []string{"Tls"}},
		{"v4 framework", machoTBD("/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "_MTLCopyAllDevices", "_MTLCreateSystemDefaultDevice"), "x86_64",
			"/System/Library/Frameworks/Metal.framework/Versions/A/Metal", []string{"MTLCopyAllDevices", "MTLCreateSystemDefaultDevice", "MkWeakThing"}, nil},
		{"v4 umbrella", umbrellaTBD, "arm64", "/usr/lib/libmkumb.dylib", []string{"MkInner", "MkUmbrella"}, nil},
		{"v3 re-exports arm64", tapiV3Reexport, "arm64", "/usr/lib/libmkouter.dylib", []string{"InnerArm", "Outer", "OuterWeak"}, nil},
		{"v3 re-exports x86_64", tapiV3Reexport, "x86_64", "/usr/lib/libmkouter.dylib", []string{"Outer", "OuterWeak"}, nil},
		{"v2", strings.Replace(v3TBD, "!tapi-tbd-v3", "!tapi-tbd-v2", 1), "arm64", "/usr/lib/libmkv3.dylib", []string{"MkV3"}, nil},
		{"v5 arm64", tapiV5Full, "arm64", "/usr/lib/libmkv5.dylib", []string{"V5Arm", "V5Fn", "V5Inner", "V5Weak"}, []string{"V5Data", "V5Tls"}},
		{"v5 x86_64", tapiV5Full, "x86_64", "/usr/lib/libmkv5.dylib", []string{"V5Fn", "V5Weak"}, []string{"V5Data", "V5Tls"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readMachoLib([]byte(tc.stub), ".tbd", tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			if got.install != tc.install {
				t.Errorf("install name %q, want %q", got.install, tc.install)
			}
			if f := sortedKeys(got.funcs); !slices.Equal(f, tc.funcs) {
				t.Errorf("functions %q, want %q", f, tc.funcs)
			}
			if d := sortedKeys(got.data); !slices.Equal(d, tc.data) && len(d)+len(tc.data) > 0 {
				t.Errorf("data %q, want %q", d, tc.data)
			}
		})
	}
	for _, tc := range []struct{ name, stub, arch, want string }{
		{"empty", "", "arm64", "no TAPI document"},
		{"open list", "--- !tapi-tbd\ntbd-version: 4\ntargets: [ arm64-macos,\ninstall-name: /x\n...\n", "arm64", "not closed"},
		{"stray close", "--- !tapi-tbd\ntargets: [ arm64-macos ] ]\n...\n", "arm64", "closes no list"},
		{"no install name", "--- !tapi-tbd\ntbd-version: 4\ntargets: [ arm64-macos ]\n...\n", "arm64", "install-name"},
		{"outside", "install-name: /x\n--- !tapi-tbd\n...\n", "arm64", "outside a TAPI document"},
		{"not key value", "--- !tapi-tbd\njust words\n...\n", "arm64", "not key: value"},
		{"indented first", "--- !tapi-tbd\n  install-name: /x\n...\n", "arm64", "outside a list"},
		{"other arch", strings.Replace(machoTBD("/usr/lib/libmka.dylib", "_A"), "x86_64-macos, x86_64-maccatalyst, arm64-macos,\n                   arm64-maccatalyst", "arm64-macos", 1), "x86_64", "not x86_64-macos"},
		{"catalyst only", "--- !tapi-tbd\ntbd-version: 4\ntargets: [ arm64-maccatalyst ]\ninstall-name: /x\n...\n", "arm64", "not arm64-macos"},
		{"v3 ios", strings.Replace(v3TBD, "macosx", "ios", 1), "arm64", "platform ios"},
		{"v5 version", strings.Replace(tapiV5Full, `"tapi_tbd_version": 5`, `"tapi_tbd_version": 6`, 1), "arm64", "version 6"},
		{"v5 target", strings.Replace(tapiV5Full, `{"target": "arm64-macos"}`, `{"target": "arm64-ios"}`, 1), "arm64", "not arm64-macos"},
		{"v4 re-export not held", strings.Replace(umbrellaTBD, "install-name:    '/usr/lib/system/libmkinner.dylib'", "install-name:    '/usr/lib/system/libmkother.dylib'", 1), "arm64", "re-exports /usr/lib/system/libmkinner.dylib"},
		{"v3 re-export not held", strings.Replace(tapiV3Reexport, "install-name:    /usr/lib/system/libmkin.dylib", "install-name:    /usr/lib/system/libmkelse.dylib", 1), "x86_64", "re-exports /usr/lib/system/libmkin.dylib"},
		{"v5 re-export not held", strings.Replace(tapiV5Full, `"name": "/usr/lib/system/libmkv5in.dylib"}]`, `"name": "/usr/lib/system/libmkv5else.dylib"}]`, 1), "arm64", "re-exports /usr/lib/system/libmkv5in.dylib"},
		{"v5 syntax", `{"tapi_tbd_version": 5,`, "arm64", "unexpected end"},
		{"v5 no install name", strings.Replace(tapiV5Full, `"install_names": [{"name": "/usr/lib/libmkv5.dylib"}],`, "", 1), "arm64", "no install name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readMachoLib([]byte(tc.stub), ".tbd", tc.arch)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one holding %q", err, tc.want)
			}
		})
	}
}

// TestReadTAPIAgainstLLD: for each architecture, an object calling every
// function the reader finds in tapiPerTarget links against the stub with
// ld64.lld, and one calling a name the reader leaves out for the
// architecture does not.
func TestReadTAPIAgainstLLD(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	dir := t.TempDir()
	stub := filepath.Join(dir, "libmkpt.tbd")
	sys := filepath.Join(dir, "libSystem.tbd")
	for p, s := range map[string]string{stub: tapiPerTarget, sys: toolchain.TBD(nil)} {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tg := range macosTargets {
		arch := machoArch(tg)
		lib, err := readMachoLib([]byte(tapiPerTarget), ".tbd", arch)
		if err != nil {
			t.Fatal(err)
		}
		other := map[string]string{"arm64": "X86Only", "x86_64": "ArmOnly"}[arch]
		if lib.funcs[other] {
			t.Fatalf("%s: the reader gives %s", arch, other)
		}
		link := func(names []string) error {
			var src strings.Builder
			for _, n := range names {
				src.WriteString("extern int " + n + "(void);\n")
			}
			src.WriteString("int main(void) { return 0")
			for _, n := range names {
				src.WriteString(" + " + n + "()")
			}
			src.WriteString("; }\n")
			sub := t.TempDir()
			obj := cObject(t, tools, sub, "main", machoTriple(tg), src.String())
			return machoToolRun(tools, sub, "ld64.lld", "-arch", arch, "-platform_version", "macos", "11.0", "11.0",
				"-e", "_main", "-o", filepath.Join(sub, "a.out"), obj, sys, stub)
		}
		if err := link(sortedKeys(lib.funcs)); err != nil {
			t.Errorf("%s: the names read do not all link: %v", arch, err)
		}
		if err := link([]string{other}); err == nil {
			t.Errorf("%s: %s, which the reader leaves out, links", arch, other)
		}
	}
}

// machoToolRun runs one LLVM tool of tools' directory with args in dir and
// returns its failure with its output.
func machoToolRun(tools *toolchain.Tools, dir, tool string, args ...string) error {
	exe := filepath.Join(tools.Dir, tool)
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %v\n%s", tool, err, out)
	}
	return nil
}

// fatDylib puts thin Mach-O files together into a universal one at out.
func fatDylib(t *testing.T, out string, thins ...string) {
	t.Helper()
	const align = 14
	hdr := make([]byte, 8+20*len(thins))
	binary.BigEndian.PutUint32(hdr, 0xcafebabe)
	binary.BigEndian.PutUint32(hdr[4:], uint32(len(thins)))
	body := []byte{}
	off := uint32(1 << align)
	for i, p := range thins {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		e := hdr[8+20*i:]
		copy(e[0:4], []byte{b[7], b[6], b[5], b[4]}) // cputype, big-endian
		copy(e[4:8], []byte{b[11], b[10], b[9], b[8]})
		binary.BigEndian.PutUint32(e[8:], off)
		binary.BigEndian.PutUint32(e[12:], uint32(len(b)))
		binary.BigEndian.PutUint32(e[16:], align)
		for uint32(len(hdr)+len(body)) < off {
			body = append(body, 0)
		}
		body = append(body, b...)
		off = (uint32(len(hdr)+len(body)) + 1<<align - 1) &^ (1<<align - 1)
	}
	if err := os.WriteFile(out, append(hdr, body...), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestReadDylib: a cross-linked dylib gives its install name, its
// functions and its data; a universal one gives the architecture asked for;
// an executable, another architecture and a file that is not Mach-O are
// errors.
func TestReadDylib(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	dir := t.TempDir()
	const src = "int MkData = 3;\nint MkFooAdd(int a, int b) { return a + b + MkData; }\nstatic int mkhidden(void) { return 1; }\nint MkUse(void) { return mkhidden(); }\n"
	arm := filepath.Join(dir, "arm", "libmkfoo.dylib")
	x86 := filepath.Join(dir, "x86", "libmkfoo.dylib")
	machoDylib(t, tools, arm, types.Aarch64Macos, "@executable_path/libmkfoo.dylib", src)
	machoDylib(t, tools, x86, types.X86_64Macos, "@executable_path/libmkfoo.dylib", src)
	fat := filepath.Join(dir, "libmkfat.dylib")
	fatDylib(t, fat, x86, arm)
	for _, tc := range []struct{ name, file, arch string }{
		{"thin arm64", arm, "arm64"}, {"thin x86_64", x86, "x86_64"}, {"fat arm64", fat, "arm64"}, {"fat x86_64", fat, "x86_64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			got, err := readMachoLib(raw, ".dylib", tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			if got.install != "@executable_path/libmkfoo.dylib" || !slices.Equal(sortedKeys(got.funcs), []string{"MkFooAdd", "MkUse"}) ||
				!slices.Equal(sortedKeys(got.data), []string{"MkData"}) {
				t.Errorf("install %q, functions %q, data %q", got.install, sortedKeys(got.funcs), sortedKeys(got.data))
			}
		})
	}
	armOnly := filepath.Join(dir, "libmkarm.dylib")
	fatDylib(t, armOnly, arm)
	exe := buildMachOExe(t, tools, dir)
	reex := filepath.Join(dir, "reex", "libmkouter.dylib")
	machoReexportDylib(t, tools, reex, arm)
	for _, tc := range []struct{ name, file, arch, want string }{
		{"thin other arch", arm, "x86_64", "built for"},
		{"fat other arch", armOnly, "x86_64", "holds"},
		{"executable", exe, "arm64", "not a dylib"},
		{"re-export", reex, "arm64", "re-exports @executable_path/libmkfoo.dylib"},
		{"not Mach-O", filepath.Join(dir, "junk"), "arm64", "not a Mach-O file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "not Mach-O" {
				if err := os.WriteFile(tc.file, []byte("junk junk junk junk junk junk"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := readMachoLib(raw, ".dylib", tc.arch); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one holding %q", err, tc.want)
			}
		})
	}
}

// machoReexportDylib cross-links an arm64 dylib at out that re-exports the
// dylib inner (LC_REEXPORT_DYLIB).
func machoReexportDylib(t *testing.T, tools *toolchain.Tools, out, inner string) {
	t.Helper()
	sub := filepath.Dir(out)
	obj := cObject(t, tools, sub, "outer", "arm64-apple-macos11", "int MkOuter(void) { return 1; }\n")
	sys := filepath.Join(sub, "libSystem.tbd")
	if err := os.WriteFile(sys, []byte(toolchain.TBD(nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	cTool(t, tools, sub, "ld64.lld", "-dylib", "-arch", "arm64", "-platform_version", "macos", "11.0", "11.0",
		"-install_name", "/usr/lib/libmkouter.dylib", "-o", out, obj, sys, "-reexport_library", inner)
}

// buildMachOExe cross-links a minimal arm64 executable in dir.
func buildMachOExe(t *testing.T, tools *toolchain.Tools, dir string) string {
	t.Helper()
	sub := filepath.Join(dir, "exe")
	obj := cObject(t, tools, sub, "main", "arm64-apple-macos11", "int main(void) { return 0; }\n")
	sys := filepath.Join(sub, "libSystem.tbd")
	if err := os.WriteFile(sys, []byte(toolchain.TBD(nil)), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(sub, "a.out")
	cTool(t, tools, sub, "ld64.lld", "-arch", "arm64", "-platform_version", "macos", "11.0", "11.0", "-e", "_main", "-o", out, obj, sys)
	return out
}

// TestMachoMemberReading: a Mach-O archive member's defined, common and
// undefined external symbols come back as C names, and a constructor, a
// destructor or a thread-local variable is a member fault, for both macOS
// architectures.
func TestMachoMemberReading(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	for _, tg := range macosTargets {
		dir := t.TempDir()
		obj := cObject(t, tools, dir, "sym", machoTriple(tg), "extern int MkNothere(int);\nint mkcommon;\nstatic int mklocal(int a) { return a; }\nint MkTwice(int a) { return MkNothere(mklocal(a)) * 2 + mkcommon; }\n", "-fcommon")
		b, err := os.ReadFile(obj)
		if err != nil {
			t.Fatal(err)
		}
		def, undef := memberSymbols(b)
		slices.Sort(def)
		if !slices.Equal(def, []string{"MkTwice", "mkcommon"}) || !slices.Equal(undef, []string{"MkNothere"}) {
			t.Errorf("%s: defined %q, undefined %q", tg.Name, def, undef)
		}
		if what, _ := memberFault(b); what != "" {
			t.Errorf("%s: a plain member is faulted: %s", tg.Name, what)
		}
		for _, fc := range []struct{ name, src, want string }{
			{"constructor", "static volatile int s;\n__attribute__((constructor)) static void mkinit(void) { s = 1; }\nint F(void) { return s; }\n", "constructors"},
			{"destructor", "static volatile int s;\n__attribute__((destructor)) static void mkfini(void) { s = 1; }\nint F(void) { return s; }\n", "constructors"},
			{"thread-local", "_Thread_local int mkcount;\nint F(void) { return ++mkcount; }\n", "thread-local"},
		} {
			o := cObject(t, tools, dir, fc.name, machoTriple(tg), fc.src)
			b, err := os.ReadFile(o)
			if err != nil {
				t.Fatal(err)
			}
			if what, hint := memberFault(b); !strings.Contains(what, fc.want) || hint == "" {
				t.Errorf("%s %s: fault %q, hint %q", tg.Name, fc.name, what, hint)
			}
		}
	}
}

// TestMachoNameFault: the field and the text of each mismatch between a
// link and its file's install name.
func TestMachoNameFault(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ kind, name, install, field, want string }{
		{"framework", "Metal", "/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "", ""},
		{"framework", "AppKit", "/System/Library/Frameworks/AppKit.framework/Versions/C/AppKit", "", ""},
		{"framework", "QuartzCore", "/System/Library/Frameworks/QuartzCore.framework/QuartzCore", "", ""},
		{"framework", "Metal", "/System/Library/Frameworks/CoreText.framework/Versions/A/CoreText", ".name", "name the link CoreText"},
		{"framework", "Metal", "/usr/lib/libMetal.dylib", ".kind", "not a framework's"},
		{"framework", "Metal", "@rpath/Metal.framework/Metal", ".path", "run-path"},
		{"framework", "A/Metal", "/System/Library/Frameworks/Metal.framework/Metal", "", ""},
		{"dynamic", "libobjc.A.dylib", "/usr/lib/libobjc.A.dylib", "", ""},
		{"dynamic", "Metal", "/System/Library/Frameworks/Metal.framework/Versions/A/Metal", "", ""},
		{"dynamic", "libmkfoo.dylib", "@executable_path/libmkfoo.dylib", "", ""},
		{"dynamic", "libmkfoo.dylib", "@executable_path/libmkbar.dylib", ".name", "name the link libmkbar.dylib"},
		{"dynamic", "libmkfoo.dylib", "@rpath/libmkfoo.dylib", ".path", "run-path"},
		{"dynamic", "", "/usr/lib/libz.1.dylib", "", ""},
	} {
		field, msg := machoNameFault(Link{Name: tc.name, Kind: tc.kind, Path: "x.tbd"}, tc.install)
		if field != tc.field || !strings.Contains(msg, tc.want) || (tc.want == "") != (msg == "") {
			t.Errorf("%s %q for %s: %q %q, want %q holding %q", tc.kind, tc.name, tc.install, field, msg, tc.field, tc.want)
		}
	}
}
