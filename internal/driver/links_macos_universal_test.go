// Why: a third-party static library for macOS usually ships as a universal
// archive, one ar archive per architecture behind a fat header, and the
// driver must read the members of the build target's slice: their static
// constructors and thread-local storage are E0001, and the names they call
// decide which libraries go on the link line.
//
// What: TestMacOSUniversalArchive (the faults and the libraries of a
// universal archive's members, for each macOS target), TestMacOSUniversalArchiveLipo (the same with llvm-lipo's file),
// TestMacOSArchiveUnreadable (a static link whose file mk cannot read for
// the target is E0202 at its path, in mk check and mk build); the helpers
// universalFile and universalArchive.
//
// How: thin archives are cross-built from C with machoArchive and joined
// behind a fat header written here, with each slice's CPU type stated, so a
// slice can hold anything; the executables are read with debug/macho.

package driver

import (
	"debug/macho"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// fatSlice is one slice of a universal file: its CPU type and subtype and
// its bytes.
type fatSlice struct {
	cpu, sub uint32
	data     []byte
}

// machoSliceCPU is the CPU type and subtype of a macOS target's slice.
func machoSliceCPU(tg types.Target) (cpu, sub uint32) {
	if tg.Arch == types.ArchArm64 {
		return uint32(macho.CpuArm64), 0
	}
	return uint32(macho.CpuAmd64), 3
}

// universalFile is a universal file of the slices, each aligned to 4 KiB:
// the 32-bit header (0xcafebabe) or, wide, the 64-bit one (0xcafebabf).
func universalFile(wide bool, parts ...fatSlice) []byte {
	const align = 12
	entry := 20
	magic := uint32(0xcafebabe)
	if wide {
		entry, magic = 32, 0xcafebabf
	}
	out := make([]byte, 8+entry*len(parts))
	binary.BigEndian.PutUint32(out, magic)
	binary.BigEndian.PutUint32(out[4:], uint32(len(parts)))
	for i, p := range parts {
		for len(out)%(1<<align) != 0 {
			out = append(out, 0)
		}
		off := len(out)
		out = append(out, p.data...)
		e := out[8+entry*i:]
		binary.BigEndian.PutUint32(e, p.cpu)
		binary.BigEndian.PutUint32(e[4:], p.sub)
		if wide {
			binary.BigEndian.PutUint64(e[8:], uint64(off))
			binary.BigEndian.PutUint64(e[16:], uint64(len(p.data)))
			binary.BigEndian.PutUint32(e[24:], align)
		} else {
			binary.BigEndian.PutUint32(e[8:], uint32(off))
			binary.BigEndian.PutUint32(e[12:], uint32(len(p.data)))
			binary.BigEndian.PutUint32(e[16:], align)
		}
	}
	return out
}

// universalArchive is a universal archive with one slice per macOS target,
// each the thin archive of that target's C text.
func universalArchive(t *testing.T, tools *toolchain.Tools, srcs map[string]string) []byte {
	t.Helper()
	var parts []fatSlice
	for _, tg := range macosTargets {
		p := filepath.Join(t.TempDir(), "lib.a")
		machoArchive(t, tools, p, tg, srcs[tg.Name])
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		cpu, sub := machoSliceCPU(tg)
		parts = append(parts, fatSlice{cpu, sub, b})
	}
	return universalFile(false, parts...)
}

// both is the same C text for each macOS target.
func both(src string) map[string]string {
	return map[string]string{types.Aarch64Macos.Name: src, types.X86_64Macos.Name: src}
}

const (
	ctorSrc  = "static volatile int mkstate;\n__attribute__((constructor)) static void mkinit(void) { mkstate = 2; }\nint MkTwice(int a) { return a * mkstate; }\n"
	tlsSrc   = "_Thread_local int mkcount;\nint MkTwice(int a) { mkcount += a; return mkcount; }\n"
	undefSrc = "extern int MkNothere(int);\nint MkTwice(int a) { return MkNothere(a) * 2; }\n"
	innerSrc = "extern long MkInner(long);\nint MkTwice(int a) { return (int)MkInner(a) * 2; }\n"
	plainSrc = "int MkTwice(int a) { return a * 2; }\n"
)

// archiveFiles is a package whose bin calls MkTwice from the static link
// mktwice (lib/libmktwice.a, the bytes ar) for both macOS targets, with
// the extra links.
func archiveFiles(ar []byte, extra ...string) map[string]string {
	var links []string
	for _, tg := range macosTargets {
		links = append(links, linkLit("mktwice", "static", "lib/libmktwice.a", tg.Name))
		for _, l := range extra {
			links = append(links, strings.ReplaceAll(l, "TARGET", tg.Name))
		}
	}
	return map[string]string{
		"pkg.mk":           ffiManifest(links),
		"lib/libmktwice.a": string(ar),
		"app/main.mk":      ffiMain("extern MkTwice(a: i32): i32", "MkTwice(3)"),
	}
}

// TestMacOSUniversalArchive: the members of a universal archive's slice for
// the build target are read as a thin archive's are. A member with a static
// constructor, with thread-local storage, or calling a name nothing
// supplies is E0001 naming the archive and the member, on either target; a
// constructor in the arm64 slice alone is aarch64-macos's fault and not
// x86_64-macos's; of two slices for one CPU, the one whose subtype is the
// target's (arm64's, x86_64's) is read, not arm64e's or x86_64h's; a member
// calling MkInner, which only libmkumb.dylib's
// stub supplies, puts that stub on the link line and libmkumb.dylib among
// the executable's load commands, though the Mk code calls only MkTwice.
func TestMacOSUniversalArchive(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	for _, tc := range []struct{ name, src, text string }{
		{"constructor", ctorSrc, "has static constructors"},
		{"thread-local", tlsSrc, "has thread-local storage"},
		{"undefined", undefSrc, "member m0.o, calls MkNothere"},
	} {
		ar := universalArchive(t, tools, both(tc.src))
		for _, tg := range macosTargets {
			t.Run(tc.name+"/"+tg.Name, func(t *testing.T) {
				_, _, r := macosBuild(t, writeTree(t, archiveFiles(ar)), tg, types.Dev, filepath.Join(t.TempDir(), "c"))
				if got := codes(r); len(got) != 1 || got[0] != "E0001" {
					t.Fatalf("codes %q, want one E0001\n%s", got, r.Report.Text(r.Sources))
				}
				if d := r.Report.Diags[0].Diag; !strings.Contains(d.Message, tc.text) || !strings.Contains(d.Message, "mktwice") {
					t.Errorf("message %q, want %q and the archive", d.Message, tc.text)
				}
			})
		}
	}
	ar := universalArchive(t, tools, map[string]string{types.Aarch64Macos.Name: ctorSrc, types.X86_64Macos.Name: plainSrc})
	t.Run("constructor in the arm64 slice", func(t *testing.T) {
		_, _, r := macosBuild(t, writeTree(t, archiveFiles(ar)), types.Aarch64Macos, types.Dev, filepath.Join(t.TempDir(), "c"))
		if got := codes(r); len(got) != 1 || got[0] != "E0001" || !strings.Contains(r.Report.Diags[0].Diag.Message, "constructors") {
			t.Fatalf("aarch64-macos: codes %q, want one E0001 for the constructor\n%s", got, r.Report.Text(r.Sources))
		}
		if exe, _, r := macosBuild(t, writeTree(t, archiveFiles(ar)), types.X86_64Macos, types.Dev, filepath.Join(t.TempDir(), "c")); exe == "" {
			t.Fatalf("x86_64-macos, whose slice has no constructor:\n%s", r.Report.Text(r.Sources))
		}
	})
	for _, tc := range []struct {
		name  string
		tg    types.Target
		parts func(ctor, plain []byte) []fatSlice
		fault bool
	}{
		// ld64.lld takes the slice whose subtype is the -arch's (arm64's 0,
		// x86_64's 3, its capability bits aside), not the first of the CPU.
		{"arm64e slice first", types.Aarch64Macos, func(c, p []byte) []fatSlice {
			return []fatSlice{{uint32(macho.CpuArm64), 2, c}, {uint32(macho.CpuArm64), 0, p}}
		}, false},
		{"arm64e slice second", types.Aarch64Macos, func(c, p []byte) []fatSlice {
			return []fatSlice{{uint32(macho.CpuArm64), 2, p}, {uint32(macho.CpuArm64), 0x80000000, c}}
		}, true},
		{"x86_64h slice first", types.X86_64Macos, func(c, p []byte) []fatSlice {
			return []fatSlice{{uint32(macho.CpuAmd64), 8, c}, {uint32(macho.CpuAmd64), 3, p}}
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ctor, plain []byte
			for src, out := range map[string]*[]byte{ctorSrc: &ctor, plainSrc: &plain} {
				p := filepath.Join(t.TempDir(), "lib.a")
				machoArchive(t, tools, p, tc.tg, src)
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				*out = b
			}
			files := map[string]string{
				"pkg.mk":           ffiManifest([]string{linkLit("mktwice", "static", "lib/libmktwice.a", tc.tg.Name)}),
				"lib/libmktwice.a": string(universalFile(false, tc.parts(ctor, plain)...)),
				"app/main.mk":      ffiMain("extern MkTwice(a: i32): i32", "MkTwice(3)"),
			}
			exe, _, r := macosBuild(t, writeTree(t, files), tc.tg, types.Dev, filepath.Join(t.TempDir(), "c"))
			if got := codes(r); tc.fault && (len(got) != 1 || got[0] != "E0001" || !strings.Contains(r.Report.Diags[0].Diag.Message, "constructors")) {
				t.Fatalf("codes %q, want one E0001 for the constructor of the slice ld64.lld reads\n%s", got, r.Report.Text(r.Sources))
			}
			if !tc.fault && exe == "" {
				t.Fatalf("the slice ld64.lld reads has no constructor:\n%s", r.Report.Text(r.Sources))
			}
		})
	}
	inner := universalArchive(t, tools, both(innerSrc))
	for _, tg := range macosTargets {
		t.Run("member needs a library/"+tg.Name, func(t *testing.T) {
			files := archiveFiles(inner, linkLit("libmkumb.dylib", "dynamic", "sdk/umb.tbd", "TARGET"))
			files["sdk/umb.tbd"] = umbrellaTBD
			checkMemberNeedsLib(t, writeTree(t, files), tg)
		})
	}
}

// checkMemberNeedsLib builds root, whose archive member calls MkInner, for
// tg and checks that libmkumb.dylib's stub is on the link line and the
// executable loads it and imports MkInner.
func checkMemberNeedsLib(t *testing.T, root string, tg types.Target) {
	t.Helper()
	exe, job, r := macosBuild(t, root, tg, types.Dev, filepath.Join(t.TempDir(), "c"))
	if exe == "" {
		t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
	}
	if want := filepath.Join(root, "sdk", "umb.tbd"); !slices.Contains(job.Libs, want) {
		t.Errorf("link inputs %q, want %s among them", job.Libs, want)
	}
	f, err := macho.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if libs, _ := loadDylibs(t, f); !slices.Contains(libs, "/usr/lib/libmkumb.dylib") {
		t.Errorf("LC_LOAD_DYLIB %q, want /usr/lib/libmkumb.dylib", libs)
	}
	if syms, _ := f.ImportedSymbols(); !slices.Contains(syms, "_MkInner") {
		t.Errorf("imports %q, want _MkInner", syms)
	}
}

// TestMacOSUniversalArchiveLipo: llvm-lipo's universal archive, whose
// member calls MkInner, links for both macOS targets with libmkumb.dylib
// loaded, and its constructor member is E0001.
func TestMacOSUniversalArchiveLipo(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(filepath.Join(tools.Dir, "llvm-lipo.exe")); err != nil {
			t.Skipf("llvm-lipo is not in the Windows LLVM install: %v", err)
		}
	}
	lipo := func(src string) []byte {
		dir := t.TempDir()
		var thins []string
		for _, tg := range macosTargets {
			p := filepath.Join(dir, tg.Name, "libmktwice.a")
			machoArchive(t, tools, p, tg, src)
			thins = append(thins, p)
		}
		fat := filepath.Join(dir, "libmktwice.a")
		cTool(t, tools, dir, "llvm-lipo", append([]string{"-create", "-output", fat}, thins...)...)
		b, err := os.ReadFile(fat)
		if err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint32(b) != 0xcafebabe {
			t.Fatalf("llvm-lipo wrote % x, not a universal file", b[:8])
		}
		return b
	}
	inner, ctor := lipo(innerSrc), lipo(ctorSrc)
	for _, tg := range macosTargets {
		t.Run(tg.Name, func(t *testing.T) {
			files := archiveFiles(inner, linkLit("libmkumb.dylib", "dynamic", "sdk/umb.tbd", "TARGET"))
			files["sdk/umb.tbd"] = umbrellaTBD
			checkMemberNeedsLib(t, writeTree(t, files), tg)
			_, _, r := macosBuild(t, writeTree(t, archiveFiles(ctor)), tg, types.Dev, filepath.Join(t.TempDir(), "c"))
			if got := codes(r); len(got) != 1 || got[0] != "E0001" || !strings.Contains(r.Report.Diags[0].Diag.Message, "constructors") {
				t.Fatalf("codes %q, want one E0001 for the constructor\n%s", got, r.Report.Text(r.Sources))
			}
		})
	}
}

// TestMacOSArchiveUnreadable: a static link for a macOS target whose file
// mk cannot read for that target is one E0202 reason link at its path, in
// mk check and in mk build: a universal file with no slice for the target
// (an arm64e slice is not arm64's) or with the 64-bit header, which ld64.lld does not read,
// one whose slice is not an ar archive, one whose header is cut short or
// whose slice lies past the end, a file that is no archive, and a thin
// archive whose members are built for the other architecture or for Linux.
// A universal archive with both slices, and an empty archive, check clean.
func TestMacOSArchiveUnreadable(t *testing.T) {
	t.Parallel()
	tools := needTools(t)
	thin := map[string][]byte{}
	for _, tg := range macosTargets {
		p := filepath.Join(t.TempDir(), "lib.a")
		machoArchive(t, tools, p, tg, plainSrc)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		thin[tg.Name] = b
	}
	elfAr := filepath.Join(t.TempDir(), "libelf.a")
	cArchive(t, tools, elfAr, types.X86_64Linux, []string{plainSrc})
	elfBytes, err := os.ReadFile(elfAr)
	if err != nil {
		t.Fatal(err)
	}
	armCPU, armSub := machoSliceCPU(types.Aarch64Macos)
	x86CPU, x86Sub := machoSliceCPU(types.X86_64Macos)
	pastEnd := universalFile(false, fatSlice{armCPU, armSub, thin[types.Aarch64Macos.Name]})
	binary.BigEndian.PutUint32(pastEnd[8+12:], uint32(len(pastEnd))) // the slice's size
	const a = "aarch64-macos"
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"no slice for the target", universalFile(false, fatSlice{x86CPU, x86Sub, thin[types.X86_64Macos.Name]})},
		{"only an arm64e slice", universalFile(false, fatSlice{armCPU, 2, thin[types.Aarch64Macos.Name]}, fatSlice{x86CPU, x86Sub, thin[types.X86_64Macos.Name]})},
		{"64-bit fat header", universalFile(true, fatSlice{armCPU, armSub, thin[types.Aarch64Macos.Name]}, fatSlice{x86CPU, x86Sub, thin[types.X86_64Macos.Name]})},
		{"slice not an archive", universalFile(false, fatSlice{armCPU, armSub, []byte("not an archive at all")})},
		{"header cut short", []byte("\xca\xfe\xba\xbe\x00\x00\x00\x02\x01\x00\x00\x0c")},
		{"slice past the end", pastEnd},
		{"not an archive", []byte("not an archive")},
		{"members for x86_64", thin[types.X86_64Macos.Name]},
		{"members for Linux", elfBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"pkg.mk":           ffiManifest([]string{linkLit("mktwice", "static", "lib/libmktwice.a", a)}),
				"lib/libmktwice.a": string(tc.data),
				"app/main.mk":      ffiMain("extern MkTwice(a: i32): i32", "MkTwice(3)"),
			}
			checked := map[string]string{"app/main.mk": "export Main(sys: &System) {\n}\n"}
			for p, s := range files {
				if p != "app/main.mk" {
					checked[p] = s
				}
			}
			for _, r := range []Result{check(t, Config{Root: writeTree(t, checked), StdDir: fakeStd(t)}), macosFault(t, files)} {
				got := lines(r)
				if len(got) != 1 || !strings.HasSuffix(got[0], ":E0202") || !strings.HasPrefix(got[0], "pkg.mk:") {
					t.Fatalf("want one E0202 in pkg.mk, got %q\n%s", got, r.Report.Text(r.Sources))
				}
				if d := r.Report.Diags[0].Diag; fact(d, "reason") != "link" || fact(d, "manifest") != "links[0].path" {
					t.Errorf("reason %q at %q, want link at links[0].path: %s", fact(d, "reason"), fact(d, "manifest"), d.Message)
				}
			}
		})
	}
	var good []string
	for _, tg := range macosTargets {
		good = append(good, linkLit("mktwice", "static", "lib/libmktwice.a", tg.Name), linkLit("mkempty", "static", "lib/libmkempty.a", tg.Name))
	}
	fat := universalFile(false, fatSlice{armCPU, armSub, thin[types.Aarch64Macos.Name]}, fatSlice{x86CPU, x86Sub, thin[types.X86_64Macos.Name]})
	clean(t, check(t, Config{Root: writeTree(t, map[string]string{
		"pkg.mk":           ffiManifest(good),
		"lib/libmktwice.a": string(fat),
		"lib/libmkempty.a": "!<arch>\n",
		"app/main.mk":      "export Main(sys: &System) {\n}\n",
	}), StdDir: fakeStd(t)}))
}
