// Why: borrow checks generic bodies before the impl reached through a bound
// is known, so its shared-before-failure restriction must survive dispatch.
// What: TestBoundSharedBeforeFail_Build and
// TestBoundSharedBeforeFail_CommandsAndVariants.
// How: build the closed calls and check their source anchors and instance
// facts. Run safe versions to check that the test reaches the same method.

package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/types"
)

const boundSharedOwn = "WT-e0411-bound-method-own.mk"
const boundSharedImpl = "WT-e0411-bound-impl-param.mk"

func boundSharedSource(t testing.TB, name string) string {
	t.Helper()
	dir := filepath.Join("testdata", "bound_sharedfail")
	if name == boundSharedOwn || name == boundSharedImpl {
		dir = filepath.Join("..", "..", "tests", "soundness", "witness")
	}
	src, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(src), "\r\n", "\n")
}

func boundSharedSession(t testing.TB, cfg Config) *Session {
	t.Helper()
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func boundSharedBuild(t *testing.T, cfg Config) Result {
	t.Helper()
	res, _, err := boundSharedSession(t, cfg).Build(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func boundSharedLine(t testing.TB, file, src, at, code string) string {
	t.Helper()
	i := strings.Index(src, at)
	if i < 0 {
		t.Fatalf("%s has no %q", file, at)
	}
	return fmt.Sprintf("%s:%d:%s", file, 1+strings.Count(src[:i], "\n"), code)
}

func boundSharedDiags(t *testing.T, r Result, want []string, instance, callee string) {
	t.Helper()
	if got := fileLineCodes(r); !slices.Equal(got, want) {
		t.Fatalf("diagnostics %q, want %q\n%s", got, want, r.Report.Text(r.Sources))
	}
	if instance != "" {
		d := r.Report.Diags[0].Diag
		if got := fact(d, "instance"); !strings.Contains(got, instance) {
			t.Errorf("instance fact %q, want %q", got, instance)
		}
		if !strings.HasPrefix(d.Message, callee+" is used with ") ||
			!strings.Contains(d.Message, "the instance may change that cell through a shared borrow before an error edge returns the value") {
			t.Errorf("unexpected diagnostic text %q", d.Message)
		}
	}
}

func TestBoundSharedBeforeFail_Build(t *testing.T) {
	for _, tc := range []struct {
		name, source, instance, callee string
	}{
		{"method-generic", boundSharedOwn, "main.Go[", "Put"},
		{"impl-generic", boundSharedImpl, "main.Go[", "Take"},
		{"direct", "direct.mk", "", ""},
		{"method-generic-with-error-branch", "method_own.mk", "main.Go[", "Put"},
		{"fallible-reference-receiver", "fallible.mk", "main.Go[", "Take"},
		{"argument-forms", "argument_forms.mk", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := boundSharedSource(t, tc.source)
			const file = "main.mk"
			root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
			cfg := Config{Root: root, Jobs: 2}
			var want []string
			if tc.source == "argument_forms.mk" {
				for _, c := range []struct{ at, code string }{
					{"q.Put(MakeW()", "E0411"}, {"q.Put(MakeW()", "E0402"},
					{"q.Put(h.w", "E0409"}, {"q.Put(w,", "E0411"},
				} {
					want = append(want, boundSharedLine(t, file, src, c.at, c.code))
				}
				slices.Sort(want)
			} else {
				want = []string{boundSharedLine(t, file, src, "// <- E0411", "E0411")}
			}
			if tc.instance != "" {
				clean(t, boundSharedSession(t, cfg).Check())
			}
			boundSharedDiags(t, boundSharedBuild(t, cfg), want, tc.instance, tc.callee)
		})
	}
}

func TestBoundSharedBeforeFail_CommandsAndVariants(t *testing.T) {
	own := boundSharedSource(t, boundSharedOwn)
	const file = "main.mk"
	t.Run("run", func(t *testing.T) {
		root := filepath.Join(writeTree(t, map[string]string{file: own}), file)
		s := boundSharedSession(t, Config{Root: root, Jobs: 2})
		var out bytes.Buffer
		r, _, err := s.Run(nil, RunIO{Stdout: &out})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{boundSharedLine(t, file, own, "// <- E0411", "E0411")}
		boundSharedDiags(t, r, want, "main.Go[", "Put")
		if out.Len() != 0 {
			t.Errorf("ran a rejected program: %q", out.String())
		}
	})
	t.Run("test", func(t *testing.T) {
		pre, _, _ := strings.Cut(own, "export Main(")
		src := pre + "test \"closed bound\" {\n    Go(&P(n: 1))\n}\n"
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		s := boundSharedSession(t, Config{Root: root, Jobs: 2})
		r, rep, err := s.Test(TestOptions{Run: "closed bound"})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{boundSharedLine(t, file, src, "// <- E0411", "E0411")}
		boundSharedDiags(t, r, want, "main.Go[", "Put")
		if rep != nil {
			t.Error("ran a rejected test")
		}
	})
	for _, tc := range []struct {
		name, source string
	}{
		{"method-generic", boundSharedOwn},
		{"impl-generic", boundSharedImpl},
		{"direct", "direct.mk"},
		{"method-with-branch", "method_own.mk"},
		{"fallible", "fallible.mk"},
		{"argument-forms", "argument_forms.mk"},
	} {
		t.Run("safe-"+tc.name, func(t *testing.T) {
			src := boundSharedSource(t, tc.source)
			if tc.source == "argument_forms.mk" {
				start, _, _ := strings.Cut(src, "GoTemp[")
				_, main, _ := strings.Cut(src, "export Main(")
				src = start + "export Main(" + strings.Replace(main, "GoConcrete(&b, false) else {}", "w := MakeW()\n    onerr w.Close()\n    try b.Put(w, true)", 1)
			} else {
				src = strings.Replace(src, "    x.Drain()\n", "", 1)
			}
			root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
			out, status, _ := runDriverProgram(t, root, Config{Jobs: 2})
			if status != 0 || !strings.Contains(out, "spent 1 times") {
				t.Errorf("exit %d, stdout %q, want one consumption", status, out)
			}
		})
	}
	t.Run("plain-cell", func(t *testing.T) {
		src := boundSharedSource(t, "method_own.mk")
		src = strings.Replace(src, "q.Put(MakeW())", "q.Put(MakeN())", 1)
		root := filepath.Join(writeTree(t, map[string]string{file: src}), file)
		out, status, _ := runDriverProgram(t, root, Config{Jobs: 2})
		if status != 0 || !strings.Contains(out, "spent 0 times") {
			t.Errorf("exit %d, stdout %q, want no consumption", status, out)
		}
	})
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"release", Config{Profile: types.Release}},
		{"native", Config{Backend: BackendNative}},
		{"x86_64-linux", Config{Target: types.X86_64Linux}},
		{"aarch64-linux", Config{Target: types.Aarch64Linux}},
		{"aarch64-macos", Config{Target: types.Aarch64Macos}},
		{"x86_64-macos", Config{Target: types.X86_64Macos}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			cfg.Root = filepath.Join(writeTree(t, map[string]string{file: own}), file)
			cfg.Jobs = 2
			want := []string{boundSharedLine(t, file, own, "// <- E0411", "E0411")}
			boundSharedDiags(t, boundSharedBuild(t, cfg), want, "main.Go[", "Put")
		})
	}
}

func TestBoundSharedBeforeFail_ImportedImpl(t *testing.T) {
	src := boundSharedSource(t, "method_own.mk")
	src = strings.Replace(src, "struct P {", "struct P[A] {", 1)
	src = strings.Replace(src, "impl Putter for P {", "impl[A] Putter for P[A] {", 1)
	lib, _, _ := strings.Cut(src, "export Main(")
	lib += "export Launch() {\n    Go(&P[int](n: 1))\n}\n"
	const file = "lib.mk"
	root := writeTree(t, map[string]string{
		"pkg.mk":      manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: ".", link_script: "", cpu: "", subsystem: "console")]`}),
		"lib/" + file: lib,
		"main.mk":     "import lib\n\nexport Main(sys: &System) {\n    lib.Launch()\n}\n",
	})
	cfg := Config{Root: root, Jobs: 2, CacheDir: t.TempDir()}
	want := []string{boundSharedLine(t, file, lib, "// <- E0411", "E0411")}
	for _, pass := range []string{"cold", "warm"} {
		t.Run(pass, func(t *testing.T) {
			boundSharedDiags(t, boundSharedBuild(t, cfg), want, "lib.Go[", "Put")
		})
	}
	t.Run("warm-flip-plain-and-back", func(t *testing.T) {
		libPlain := strings.Replace(lib, "q.Put(MakeW())", "q.Put(MakeN())", 1)
		writeFileAt(t, root, "lib/"+file, libPlain)
		clean(t, boundSharedBuild(t, cfg))
		writeFileAt(t, root, "lib/"+file, lib)
		boundSharedDiags(t, boundSharedBuild(t, cfg), want, "lib.Go[", "Put")
	})
}
