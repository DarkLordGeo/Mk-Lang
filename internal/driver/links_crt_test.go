// Why: a static C or C++ archive built for a hosted C runtime (HarfBuzz,
// ICU, ANGLE) holds constructors in .CRT$XCU and thread-local storage in
// .tls; linked with kind "static-crt" it must run them, and linked
// "static" it must still be refused with a diagnostic that names the opt-in.
//
// What: TestLinkCRT_Validate, TestLinkCRT_Runs, TestLinkCRT_Dependency,
// TestLinkCRT_Refused, TestLinkCRT_Terminators, TestLinkCRT_Atexit,
// TestLinkCRT_Library and TestLinkCRT_LinkLine, with the C texts crtCtor,
// crtTLS, crtPlainReady and crtPlainBump.
//
// How: the archives are built with the discovered clang and llvm-lib in
// t.TempDir(); the executables run on a Windows host only.

package driver

import (
	"debug/pe"
	"path/filepath"
	"strings"
	"testing"

	"mk/internal/toolchain"
	"mk/internal/types"
)

// crtCtor is an archive member whose state a constructor sets: Ready is 42
// once the constructor in .CRT$XCU has run, 0 before.
const crtCtor = "static volatile int seed = 41;\nstatic int ready;\n" +
	"__attribute__((constructor)) static void Init(void) { ready = seed + 1; }\nint Ready(void) { return ready; }\n"

// crtTLS is an archive member with a thread-local counter, 5 in every new
// thread: Bump increments the calling thread's copy and returns it, and
// Last is the value the latest Bump returned, on any thread.
const crtTLS = "_Thread_local int counter = 5;\nstatic volatile int last;\n" +
	"int Bump(void) { last = ++counter; return last; }\nint Last(void) { return last; }\n"

// crtPlainReady and crtPlainBump are crtCtor and crtTLS with neither a
// constructor nor thread-local storage.
const (
	crtPlainReady = "int Ready(void) { return 42; }\n"
	crtPlainBump  = "int Bump(void) { return 6; }\nint Last(void) { return 6; }\n"
)

// crtMain prints Ready, two Bumps on the main thread, the Bump of a second
// thread (a fresh counter), then a third Bump on the main thread: "42 6 7 6
// 8" when the constructor ran and every thread has its own counter.
const crtMain = `import std.runtime

extern Ready(): i32
extern Bump(): i32
extern Last(): i32

Worker(io: Io) {
    unsafe "a C function of this test" {
        _ = Bump()
    }
}

Join(j: runtime.Joined, io: Io) {
    j.Join(io) else {
        Join(j, io.NoCancel())
    }
}

export Main(sys: &System): WriteError!void {
    var out := sys.Stdout()
    var r: i32 = 0
    var a: i32 = 0
    var b: i32 = 0
    unsafe "C functions of this test" {
        r = Ready()
        a = Bump()
        b = Bump()
    }
    Join(runtime.Thread(sys.io, Worker), sys.io)
    var c: i32 = 0
    var d: i32 = 0
    unsafe "C functions of this test" {
        c = Last()
        d = Bump()
    }
    try Print(mut out, "{r} {a} {b} {c} {d}\n", (r: r, a: a, b: b, c: c, d: d))
}
`

// crtRoot is a package "ffi" whose bin calls Ready, Bump and Last from the
// archive lib/crt.lib, linked with kind; the archive's members are srcs.
func crtRoot(t *testing.T, kind string, srcs ...string) string {
	t.Helper()
	root := writeTree(t, map[string]string{
		"pkg.mk":      ffiManifest([]string{linkLit("crt", kind, "lib/crt.lib", types.X86_64Windows.Name)}),
		"app/main.mk": crtMain,
	})
	cArchive(t, needTools(t), filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, srcs)
	return root
}

// TestLinkCRT_Validate: kind "static-crt" is an archive's kind for
// x86_64-windows: there it takes a .lib as "static" does, and for any
// other target it is E0202 reason link at the kind.
func TestLinkCRT_Validate(t *testing.T) {
	t.Parallel()
	const w = "x86_64-windows"
	for _, tc := range []struct{ name, link, field, msg string }{
		{"linux", linkLit("x", "static-crt", "lib/y.a", "x86_64-linux"), "links[0].kind", "x86_64-windows only"},
		{"aarch64 linux", linkLit("x", "static-crt", "lib/y.a", "aarch64-linux"), "links[0].kind", "x86_64-windows only"},
		{"macos", linkLit("x", "static-crt", "lib/y.a", "aarch64-macos"), "links[0].kind", "x86_64-windows only"},
		{"x86_64 macos", linkLit("x", "static-crt", "lib/y.a", "x86_64-macos"), "links[0].kind", "x86_64-windows only"},
		{"no path", linkLit("x", "static-crt", "", w), "links[0].path", "names no archive"},
		{"elf archive", linkLit("x", "static-crt", "lib/y.a", w), "links[0].path", ".lib"},
		{"missing file", linkLit("x", "static-crt", "lib/none.lib", w), "links[0].path", "does not exist"},
		{"other target", linkLit("x", "static-crt", "lib/x.lib", "x86_64-freestanding"), "links[0].target", "is not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"pkg.mk":      ffiManifest([]string{tc.link}),
				"app/main.mk": "export Main(sys: &System) {\n}\n",
				"lib/x.lib":   "!<arch>\n",
				"lib/y.a":     "!<arch>\n",
			})
			r := check(t, Config{Root: root, StdDir: fakeStd(t)})
			got := lines(r)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0202") || !strings.HasPrefix(got[0], "pkg.mk:") {
				t.Fatalf("want one E0202 in pkg.mk, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			if fact(d, "reason") != "link" || fact(d, "manifest") != tc.field || !strings.Contains(d.Message, tc.msg) {
				t.Errorf("reason %q at %q, want link at %s with %q: %s", fact(d, "reason"), fact(d, "manifest"), tc.field, tc.msg, d.Message)
			}
		})
	}
	root := writeTree(t, map[string]string{
		"pkg.mk":      ffiManifest([]string{linkLit("x", "static-crt", "lib/x.lib", w), linkLit("y", "static", "lib/y.lib", w)}),
		"app/main.mk": "export Main(sys: &System) {\n}\n",
		"lib/x.lib":   "!<arch>\n",
		"lib/y.lib":   "!<arch>\n",
	})
	clean(t, check(t, Config{Root: root, StdDir: fakeStd(t)}))
}

// TestLinkCRT_Runs: an archive linked "static-crt" runs its constructor
// before Main and gives every thread its own thread-local storage, in dev,
// release and with the native backend.
func TestLinkCRT_Runs(t *testing.T) {
	needWindows(t)
	root := crtRoot(t, "static-crt", crtCtor, crtTLS)
	for _, tc := range []struct {
		name    string
		prof    types.Profile
		backend BackendMode
	}{{"dev", types.Dev, BackendLLVM}, {"release", types.Release, BackendLLVM}, {"native", types.Dev, BackendNative}} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewSession(Config{Root: root, StdDir: ffiStd(), Target: types.X86_64Windows, Profile: tc.prof, Backend: tc.backend,
				Tools: needTools(t), CacheDir: t.TempDir(), Jobs: 4})
			if err != nil {
				t.Fatal(err)
			}
			r, paths, err := s.Build(filepath.Join(t.TempDir(), "ffi.exe"))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Report.Diags) > 0 || len(paths) != 1 {
				t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
			}
			if got := runOut(t, paths[0]); got != "42 6 7 6 8\n" {
				t.Errorf("output %q, want %q (constructor run, one counter per thread)", got, "42 6 7 6 8\n")
			}
		})
	}
}

// TestLinkCRT_Dependency: a dependency's "static-crt" archive runs its
// constructor in the root package's bin.
func TestLinkCRT_Dependency(t *testing.T) {
	needWindows(t)
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		"app/pkg.mk": manifest(map[string]string{"name": `"app"`,
			"bins":           `[pkg.Bin(name: "app", root: "src", link_script: "", cpu: "", subsystem: "console")]`,
			"unsafe_modules": `["src"]`, "deps": "[" + pathDep("dep", "../dep") + "]"}),
		"app/src/main.mk": "import dep.ready\n\nexport Main(sys: &System): WriteError!void {\n    var out := sys.Stdout()\n" +
			"    try Print(mut out, \"{n}\\n\", (n: ready.Ready()))\n}\n",
		"dep/pkg.mk": manifest(map[string]string{"name": `"dep"`, "unsafe_modules": `["ready"]`,
			"links": "[" + linkLit("crt", "static-crt", "lib/crt.lib", types.X86_64Windows.Name) + "]"}),
		"dep/ready/d.mk": "extern CReady(): i32\n\nexport Ready(): i32 {\n    unsafe \"a C function of this test\" {\n        return CReady()\n    }\n}\n",
	})
	cArchive(t, needTools(t), filepath.Join(base, "dep", "lib", "crt.lib"), types.X86_64Windows,
		[]string{strings.ReplaceAll(crtCtor, "int Ready(void)", "int CReady(void)")})
	exe := mustBuild(t, filepath.Join(base, "app"), types.X86_64Windows, types.Dev)
	if got := runOut(t, exe); got != "42\n" {
		t.Errorf("output %q, want 42 (the dependency's constructor ran)", got)
	}
}

// TestLinkCRT_Refused: linked "static", a member with a constructor or
// with thread-local storage is still E0001, and the hint names the opt-in.
func TestLinkCRT_Refused(t *testing.T) {
	for _, tc := range []struct{ name, ready, bump, what string }{
		{"ctor", crtCtor, crtPlainBump, "constructors"},
		{"tls", crtPlainReady, crtTLS, "thread-local storage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := crtRoot(t, "static", tc.ready, tc.bump)
			r, _ := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{})
			got := lines(r)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0001") {
				t.Fatalf("want one E0001, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			d := r.Report.Diags[0].Diag
			if !strings.Contains(d.Message, tc.what) || !strings.Contains(d.Message, `kind "static-crt"`) || fact(d, "archive") != "crt (links[0])" {
				t.Errorf("%s (archive %q)", d.Message, fact(d, "archive"))
			}
		})
	}
}

// TestLinkCRT_Terminators: opted in, a member with terminators (.CRT$XT*,
// .CRT$XP*), which run at exit, or with dynamic thread-local initializers
// (.CRT$XD*) is E0001: the init runs constructors and thread-local storage
// only.
func TestLinkCRT_Terminators(t *testing.T) {
	for _, sec := range []string{".CRT$XTU", ".CRT$XPU", ".CRT$XDU", ".CRT$XTX"} {
		t.Run(sec, func(t *testing.T) {
			t.Parallel()
			src := "static void Fini(void) {}\n__attribute__((section(\"" + sec + "\"), used)) static void (*const fini)(void) = Fini;\n"
			if sec == ".CRT$XTX" { // where clang puts a C destructor
				src = "__attribute__((destructor)) static void Fini(void) {}\n"
			}
			root := crtRoot(t, "static-crt", crtCtor+src, crtTLS)
			r, _ := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{})
			got := lines(r)
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0001") {
				t.Fatalf("want one E0001, got %q\n%s", got, r.Report.Text(r.Sources))
			}
			if d := r.Report.Diags[0].Diag; !strings.Contains(d.Message, sec) || fact(d, "member") == "" {
				t.Errorf("%s (member %q)", d.Message, fact(d, "member"))
			}
		})
	}
}

// TestLinkCRT_Atexit: opted in, a constructor that registers a function
// to run at exit, as a C++ static object with a destructor does, is E0001
// for atexit, with a hint: an Mk program runs nothing at exit.
func TestLinkCRT_Atexit(t *testing.T) {
	src := "int atexit(void (*f)(void));\nstatic void Fini(void) {}\n" +
		"__attribute__((constructor)) static void Register(void) { atexit(Fini); }\n"
	root := crtRoot(t, "static-crt", crtCtor+src, crtTLS)
	r, _ := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{})
	got := lines(r)
	if len(got) != 1 || !strings.HasSuffix(got[0], ":E0001") {
		t.Fatalf("want one E0001, got %q\n%s", got, r.Report.Text(r.Sources))
	}
	if d := r.Report.Diags[0].Diag; fact(d, "symbol") != "atexit" || fact(d, "archive") != "crt (links[0])" || !strings.Contains(d.Message, "at exit") {
		t.Errorf("%s (symbol %q archive %q)", d.Message, fact(d, "symbol"), fact(d, "archive"))
	}
}

// TestLinkCRT_Library: a dynamic library bin with a "static-crt" link is
// E0202 reason link at the link: a DLL's entry is not the program's, so
// nothing would run the constructors. A static library takes the members
// as they are, for the host's C runtime to run.
func TestLinkCRT_Library(t *testing.T) {
	tools := needTools(t)
	for _, kind := range []string{"dynamic", "static"} {
		t.Run(kind, func(t *testing.T) {
			root := writeTree(t, map[string]string{
				"pkg.mk": manifest(map[string]string{"name": `"sl"`, "bins": "[" + libBin("sl", ".", kind, "") + "]",
					"unsafe_modules": `["."]`, "links": "[" + linkLit("crt", "static-crt", "lib/crt.lib", types.X86_64Windows.Name) + "]"}),
				"lib.mk": "extern Ready(): i32\n\nexport extern Use(): i32 {\n    unsafe \"Ready is pure\" {\n        return Ready()\n    }\n}\n",
			})
			cArchive(t, tools, filepath.Join(root, "lib", "crt.lib"), types.X86_64Windows, []string{crtCtor})
			b := libBuildIn(t, root, types.X86_64Windows, types.Dev, t.TempDir(), t.TempDir(), false)
			if b.err != nil {
				t.Fatal(b.err)
			}
			got := lines(b.r)
			if kind == "static" {
				if len(got) != 0 || len(b.paths) == 0 {
					t.Fatalf("static library: %q\n%s", got, b.r.Report.Text(b.r.Sources))
				}
				return
			}
			if len(got) != 1 || !strings.HasSuffix(got[0], ":E0202") {
				t.Fatalf("want one E0202, got %q\n%s", got, b.r.Report.Text(b.r.Sources))
			}
			if d := b.r.Report.Diags[0].Diag; fact(d, "reason") != "link" || fact(d, "manifest") != "links[0].kind" || !strings.Contains(d.Message, "library") {
				t.Errorf("reason %q at %q: %s", fact(d, "reason"), fact(d, "manifest"), d.Message)
			}
		})
	}
}

// TestLinkCRT_LinkLine: opted in, the link enters through mk_crt_start and
// the image has a TLS directory; an archive linked "static" keeps the
// entry mk_start and gets no TLS directory, as a bin without links.
func TestLinkCRT_LinkLine(t *testing.T) {
	needTools(t)
	for _, tc := range []struct {
		kind, entry string
		tls         bool
	}{{"static-crt", "mk_crt_start", true}, {"static", "", false}} {
		t.Run(tc.kind, func(t *testing.T) {
			root := crtRoot(t, tc.kind, crtPlainReady, crtPlainBump)
			var job toolchain.LinkJob
			r, exe := ffiBuild(t, root, types.X86_64Windows, types.Dev, TestHooks{OnLink: func(j toolchain.LinkJob) { job = j }})
			if exe == "" {
				t.Fatalf("build:\n%s", r.Report.Text(r.Sources))
			}
			if job.Entry != tc.entry {
				t.Errorf("entry %q, want %q", job.Entry, tc.entry)
			}
			f, err := pe.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			dir := f.OptionalHeader.(*pe.OptionalHeader64).DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_TLS]
			if (dir.VirtualAddress != 0) != tc.tls || tc.tls && dir.Size != 40 {
				t.Errorf("TLS directory %+v, want one: %v", dir, tc.tls)
			}
		})
	}
}
