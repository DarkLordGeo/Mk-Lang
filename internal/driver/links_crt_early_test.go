// Why: a "static-crt" archive's startup code runs before the Mk runtime
// starts, and its thread-local variables live in a block per thread; an
// export extern reached from that code, or an extern var bound to such a
// variable, links clean and then misbehaves, so mk refuses both. The link
// key must also follow the kind, or a cache serves the other kind's
// executable.
//
// What: TestLinkCRT_ExternVarTLS, TestLinkCRT_EarlyMkCall,
// TestLinkCRT_LibraryEarlyCall, TestLinkCRT_MkCallInMain,
// TestLinkCRT_Priority and TestLinkCRT_Cache, with the Mk text crtHookMain
// and the helper pkgCSource.
//
// How: the archives and C sources are built with the discovered clang and
// llvm-lib in t.TempDir(); the executables run on a Windows host only.

package driver

import (
	"debug/pe"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/types"
)

// crtHookMain is an app/main.mk with an export extern MkHook, n + 1, that C
// may call, and a Main that prints Ready.
var crtHookMain = ffiMain("extern Ready(): i32\n\nexport extern MkHook(n: i32): i32 {\n    return n + 1\n}", "Ready()")

// TestLinkCRT_ExternVarTLS: an extern var bound to a thread-local variable,
// a "static-crt" member's or a C source's, initialized or zero, is E0001 at
// the var: it would read the image's initial copy, not the calling thread's.
// An extern var bound to a plain global of the same member reads it.
func TestLinkCRT_ExternVarTLS(t *testing.T) {
	const w = "x86_64-windows"
	src := pkgCSource("csrc/t.c")
	for _, tc := range []struct {
		name, decls, expr, member, csrc string
	}{
		{"initialized", "extern var counter: i32\nextern Bump(): i32", "counter + Bump()", crtTLS, ""},
		{"zero", "extern var zero: i32", "zero", "_Thread_local int zero;\nint Ready(void) { return zero; }\n", ""},
		{"var only", "extern var counter: i32", "counter", crtTLS, ""},
		{"c source", "extern var ccount: i32", "ccount", crtPlainReady, "_Thread_local int ccount = 3;\nint CBump(void) { return ++ccount; }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"pkg.mk": ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", w)}),
				"app/main.mk": ffiMain(tc.decls, tc.expr)}
			if tc.csrc != "" {
				files["pkg.mk"] = ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", w)}, src)
				files["csrc/t.c"] = tc.csrc
			}
			root := writeTree(t, files)
			cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, []string{tc.member})
			r, _ := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{})
			got := lines(r)
			if len(got) != 1 || !strings.HasPrefix(got[0], "app") || !strings.HasSuffix(got[0], ":E0001") {
				t.Fatalf("want one E0001 at the extern var, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			if d := r.Report.Diags[0].Diag; fact(d, "symbol") == "" || !strings.Contains(d.Message, "thread-local") || !strings.Contains(d.Message, fact(d, "symbol")) {
				t.Errorf("%s (symbol %q)", d.Message, fact(d, "symbol"))
			}
		})
	}
	t.Run("plain global", func(t *testing.T) {
		needWindows(t)
		root := writeTree(t, map[string]string{"pkg.mk": ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", w)}),
			"app/main.mk": ffiMain("extern var plain: i32\nextern Bump(): i32", "plain + Bump()")})
		cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, []string{crtTLS + "int plain = 30;\n"})
		if got := runOut(t, mustBuild(t, root, types.X86_64Windows, types.Dev)); got != "36\n" {
			t.Errorf("output %q, want 36 (the global 30 and the thread's counter 6)", got)
		}
	})
}

// pkgCSource is the pkg.CSource of the package-relative C file path.
func pkgCSource(path string) string { return `pkg.CSource(path: "` + path + `", flags: [])` }

// TestLinkCRT_EarlyMkCall: a "static-crt" member whose initializer,
// constructor or TLS callback reaches an export extern, itself or through
// another member or a C source, is E0001 naming the export: that code runs
// before the Mk runtime starts, where the call ends the program.
func TestLinkCRT_EarlyMkCall(t *testing.T) {
	const w = "x86_64-windows"
	const ready = "static int ready;\nint Ready(void) { return ready; }\n"
	for _, tc := range []struct {
		name    string
		members []string
		csrc    string
	}{
		{"constructor", []string{"int MkHook(int);\n" + ready + "__attribute__((constructor)) static void Init(void) { ready = MkHook(41); }\n"}, ""},
		{"initializer", []string{"int MkHook(int);\n" + ready + "static int Init(void) { ready = MkHook(41); return 0; }\n" +
			"__attribute__((section(\".CRT$XIU\"), used)) static int (*const init)(void) = Init;\n"}, ""},
		{"tls callback", []string{"int MkHook(int);\n" + ready + "static void Cb(void *h, unsigned long r, void *p) { if (r == 1) ready = MkHook(41); }\n" +
			"__attribute__((section(\".CRT$XLB\"), used)) static void (*const cb)(void *, unsigned long, void *) = Cb;\n"}, ""},
		{"through a member", []string{"int Helper(int);\n" + ready + "__attribute__((constructor)) static void Init(void) { ready = Helper(41); }\n",
			"int MkHook(int);\nint Helper(int n) { return MkHook(n); }\n"}, ""},
		{"through a c source", []string{"int Helper(int);\n" + ready + "__attribute__((constructor)) static void Init(void) { ready = Helper(41); }\n"},
			"int MkHook(int);\nint Helper(int n) { return MkHook(n); }\n"},
		{"c source constructor", []string{crtPlainBump},
			"int MkHook(int);\n" + ready + "__attribute__((constructor)) static void Init(void) { ready = MkHook(41); }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"pkg.mk": ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", w)}), "app/main.mk": crtHookMain}
			if tc.csrc != "" {
				files["pkg.mk"] = ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", w)}, pkgCSource("csrc/h.c"))
				files["csrc/h.c"] = tc.csrc
			}
			root := writeTree(t, files)
			cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, tc.members)
			r, _ := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{})
			got := lines(r)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0001") {
				t.Fatalf("want one E0001, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			archive := "crt (links[0])"
			if tc.name == "c source constructor" {
				archive = ""
			}
			if fact(d, "symbol") != "MkHook" || fact(d, "archive") != archive || fact(d, "member") == "" || !strings.Contains(d.Message, "before the Mk runtime starts") {
				t.Errorf("%s (symbol %q archive %q member %q)", d.Message, fact(d, "symbol"), fact(d, "archive"), fact(d, "member"))
			}
		})
	}
}

// TestLinkCRT_LibraryEarlyCall: a static library bin whose "static-crt"
// member's constructor calls the library's export extern builds: the
// host's C runtime runs the constructor, and the library's runtime starts
// on its first call.
func TestLinkCRT_LibraryEarlyCall(t *testing.T) {
	tools := needTools(t)
	root := writeTree(t, map[string]string{
		"pkg.mk": manifest(map[string]string{"name": `"sl"`, "bins": "[" + libBin("sl", ".", "static", "") + "]",
			"unsafe_modules": `["."]`, "links": "[" + linkLit("crt", "static-crt", "lib/crt.lib", types.X86_64Windows.Name) + "]"}),
		"lib.mk": "extern Ready(): i32\n\nexport extern Use(n: i32): i32 {\n    unsafe \"Ready is pure\" {\n        return Ready() + n\n    }\n}\n",
	})
	cArchive(t, tools, filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows,
		[]string{"int Use(int);\nstatic int ready;\n__attribute__((constructor)) static void Init(void) { ready = Use(0) + 1; }\nint Ready(void) { return ready; }\n"})
	b := libBuildIn(t, root, types.X86_64Windows, types.Dev, t.TempDir(), t.TempDir(), false)
	if b.err != nil {
		t.Fatal(b.err)
	}
	if got := lines(b.r); len(got) != 0 || len(b.paths) == 0 {
		t.Fatalf("static library: %q\n%s", got, b.r.Report.Text(b.r.Sources))
	}
}

// TestLinkCRT_MkCallInMain: a "static-crt" member that calls an export
// extern from a function Main calls, with no startup code of its own,
// links and runs.
func TestLinkCRT_MkCallInMain(t *testing.T) {
	needWindows(t)
	root := writeTree(t, map[string]string{
		"pkg.mk":      ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", types.X86_64Windows.Name)}),
		"app/main.mk": crtHookMain,
	})
	cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows,
		[]string{"int MkHook(int);\nint Other(void);\nint Ready(void) { return MkHook(41) + Other() - 1; }\n",
			"static int one;\n__attribute__((constructor)) static void Init(void) { one = 1; }\nint Other(void) { return one; }\n"})
	if got := runOut(t, mustBuild(t, root, types.X86_64Windows, types.Dev)); got != "42\n" {
		t.Errorf("output %q, want 42", got)
	}
}

// TestLinkCRT_Priority: constructors with a priority, which clang puts in
// .CRT$XCT<priority>, run in priority order, before the default ones.
func TestLinkCRT_Priority(t *testing.T) {
	needWindows(t)
	src := "static volatile int seq;\nstatic void Add(int d) { seq = seq * 10 + d; }\n" +
		"__attribute__((constructor(101))) static void P101(void) { Add(1); }\n" +
		"__attribute__((constructor(300))) static void P300(void) { Add(2); }\n" +
		"__attribute__((constructor)) static void PDef(void) { Add(3); }\n" +
		"int Ready(void) { return seq; }\n"
	root := writeTree(t, map[string]string{
		"pkg.mk":      ffiManifest([]string{linkLit("crt", "static-crt", "lib/crt.lib", types.X86_64Windows.Name)}),
		"app/main.mk": ffiMain("extern Ready(): i32", "Ready()"),
	})
	cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, []string{src})
	if got := runOut(t, mustBuild(t, root, types.X86_64Windows, types.Dev)); got != "123\n" {
		t.Errorf("output %q, want 123", got)
	}
}

// TestLinkCRT_Cache: with one cache, switching a link between "static" and
// "static-crt" rebuilds the executable each time: the TLS directory and
// the entry follow the kind.
func TestLinkCRT_Cache(t *testing.T) {
	cache := t.TempDir()
	root := crtRoot(t, "static", crtPlainReady, crtPlainBump)
	man := filepath.Join(root, "pkg.mk")
	plain, err := os.ReadFile(man)
	if err != nil {
		t.Fatal(err)
	}
	crt := strings.Replace(string(plain), `kind: "static"`, `kind: "static-crt"`, 1)
	if crt == string(plain) {
		t.Fatal("the manifest names no static link")
	}
	entries := map[bool]uint32{}
	for i, text := range []string{string(plain), crt, string(plain), crt} {
		isCRT := i%2 == 1
		if err := os.WriteFile(man, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := NewSession(Config{Root: root, StdDir: ffiStd(), Target: types.X86_64Windows, Profile: types.Dev,
			Tools: needTools(t), CacheDir: cache, Jobs: 4})
		if err != nil {
			t.Fatal(err)
		}
		r, paths, err := s.Build(filepath.Join(t.TempDir(), "ffi.exe"))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Report.Diags) > 0 || len(paths) != 1 {
			t.Fatalf("build %d:\n%s", i, r.Report.Text(r.Sources))
		}
		f, err := pe.Open(paths[0])
		if err != nil {
			t.Fatal(err)
		}
		oh := f.OptionalHeader.(*pe.OptionalHeader64)
		dir := oh.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_TLS]
		f.Close()
		if (dir.VirtualAddress != 0) != isCRT {
			t.Errorf("build %d (static-crt %v): TLS directory %+v", i, isCRT, dir)
		}
		if e, ok := entries[isCRT]; ok && e != oh.AddressOfEntryPoint {
			t.Errorf("build %d (static-crt %v): entry %#x, was %#x", i, isCRT, oh.AddressOfEntryPoint, e)
		}
		entries[isCRT] = oh.AddressOfEntryPoint
	}
	if entries[true] == entries[false] {
		t.Errorf("one entry %#x for both kinds", entries[true])
	}
}
