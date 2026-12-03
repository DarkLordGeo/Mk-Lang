// Why: workspace commands must visit exactly the selected members, without
// letting worker completion order change diagnostics or the files written.
// What: the workspace selection, output, and publication tests.
// How: use three distinct package roots and compare serial and parallel CLI
// runs over the same workspace.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mk/internal/driver"
	"mk/internal/toolchain"
)

func workspaceJunction(t *testing.T, alias, target string) {
	t.Helper()
	if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", filepath.Clean(alias), filepath.Clean(target)).CombinedOutput(); err != nil {
		if strings.Contains(strings.ToLower(string(out)), "privilege") {
			t.Skipf("cannot create a directory junction without privilege: %v\n%s", err, out)
		}
		t.Fatalf("create directory junction: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if err := os.Remove(alias); err != nil {
			t.Errorf("remove junction: %v", err)
		}
	})
}

func TestWorkspace_JunctionLinkInput(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("needs a Windows directory junction and runs a Windows executable")
	}
	for _, layout := range []string{"workspace through junction", "cwd through junction", "input through junction"} {
		t.Run(layout, func(t *testing.T) {
			cwd := t.TempDir()
			linkInput := "api.dll"
			if layout == "input through junction" {
				linkInput = "j/api.dll"
			}
			var bins strings.Builder
			for i := range 8 {
				fmt.Fprintf(&bins, "        pkg.Bin(name: \"pre%d\", root: \".\", kind: \"static\", runtime: \"none\"),\n", i)
			}
			ws := writeFiles(t, map[string]string{
				"producer/pkg.mk": fmt.Sprintf(`const Package = pkg.Package(
    name: "producer",
    bins: [
%s        pkg.Bin(name: "api", root: ".", kind: "dynamic", runtime: "none"),
    ],
)
`, bins.String()),
				"producer/api.mk": "export extern OldApi(): i32 {\n    return 11\n}\n",
				"consumer/pkg.mk": fmt.Sprintf(`const Package = pkg.Package(
    name: "consumer",
    bins: [pkg.Bin(name: "consumer", root: ".")],
    links: [pkg.Link(name: "api.dll", kind: "dynamic", path: %q, target: "x86_64-windows")],
    unsafe_modules: ["."],
)
`, linkInput),
				"consumer/main.mk": `extern Api(): i32

export Main(sys: &System): int {
    unsafe "Api takes no arguments and returns an integer" {
        return int(Api())
    }
}
`,
			})
			consumer := filepath.Join(ws, "consumer")
			alias, target := filepath.Join(t.TempDir(), "junction"), ws
			workspace := ws
			switch layout {
			case "workspace through junction":
				cwd, workspace = consumer, alias
			case "cwd through junction":
				cwd = filepath.Join(alias, "consumer")
			case "input through junction":
				alias, target = filepath.Join(consumer, "j"), cwd
			}
			workspaceJunction(t, alias, target)
			t.Chdir(cwd)

			producer := filepath.Join(ws, "producer")
			const targetFlag = "--target=x86_64-windows"
			if st, out, errOut := mk("build", targetFlag, "--bin", "api", producer); st != 0 {
				t.Fatalf("seed library: %d, stdout %q, stderr %q", st, out, errOut)
			}
			old, err := os.ReadFile("api.dll")
			if err != nil {
				t.Fatal(err)
			}
			for path, src := range map[string]string{
				filepath.Join(ws, "pkg.mk"):       "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"producer\", \"consumer\"],\n)\n",
				filepath.Join(producer, "api.mk"): "export extern Api(): i32 {\n    return 22\n}\n",
			} {
				if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, jobs := range []string{"1", "8"} {
				t.Run("j"+jobs, func(t *testing.T) {
					if err := os.WriteFile("api.dll", old, 0o644); err != nil {
						t.Fatal(err)
					}
					if st, out, errOut := mk("build", targetFlag, "--no-cache", "-j", jobs, workspace+"/..."); st != 0 {
						t.Fatalf("build via junction: %d, stdout %q, stderr %q", st, out, errOut)
					}
					cmd := exec.Command(filepath.Join(cwd, "consumer.exe"))
					out, err := cmd.CombinedOutput()
					if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 22 {
						t.Fatalf("consumer exit = %v, want 22: %v\n%s", cmd.ProcessState, err, out)
					}
				})
			}
		})
	}
}

func TestWorkspace_ColdSharedExecutable(t *testing.T) {
	files := map[string]string{}
	names := []string{"third", "first", "second"}
	for i, name := range names {
		files[name+"/pkg.mk"] = fmt.Sprintf("const Package = pkg.Package(\n    name: \"pkg%s\",\n    bins: [pkg.Bin(name: \"shared\", root: \".\")],\n)\n", name)
		var src strings.Builder
		if i == 0 {
			// Keep the first member compiling after the other two reach
			// placement, even though it owns the first output turn.
			for k := range 400 {
				fmt.Fprintf(&src, "F%d(x: int): int {\n    var s := x\n    for i in 0..%d {\n        s = (s * 3 + i) %% 1000\n    }\n    return s\n}\n\n", k, k)
			}
			src.WriteString("export Main(sys: &System): int {\n    var t := 0\n")
			for k := range 400 {
				fmt.Fprintf(&src, "    t = (t + F%d(%d)) %% 7\n", k, k)
			}
			src.WriteString("    return 40 + t - t\n}\n")
		} else {
			fmt.Fprintf(&src, "export Main(sys: &System): int {\n    return %d\n}\n", i+40)
		}
		files[name+"/main.mk"] = src.String()
	}
	ws := memberFixture(t, files)
	read := func(t *testing.T) []byte {
		t.Helper()
		b, err := os.ReadFile("shared.exe")
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Chdir(t.TempDir())
	args := []string{"build", "--target=x86_64-windows", "--no-cache"}
	for _, name := range names {
		if st, out, errOut := mk(append(args, "-j", "1", filepath.Join(ws, name))...); st != 0 {
			t.Fatalf("serial member %s: %d, stdout %q, stderr %q", name, st, out, errOut)
		}
	}
	want := read(t)
	t.Chdir(t.TempDir())
	if st, out, errOut := mk(append(args, "-j", "8", ws+"/...")...); st != 0 {
		t.Fatalf("parallel build: %d, stdout %q, stderr %q", st, out, errOut)
	}
	if !bytes.Equal(read(t), want) {
		t.Fatal("the final cold shared.exe differs from the last member's serial output")
	}
}

func memberFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	files["pkg.mk"] = "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"third\", \"first\", \"second\"],\n)\n"
	for _, name := range []string{"first", "second", "third"} {
		if _, ok := files[name+"/pkg.mk"]; !ok {
			files[name+"/pkg.mk"] = fmt.Sprintf("const Package = pkg.Package(\n    name: \"pkg%s\",\n)\n", name)
		}
	}
	return writeFiles(t, files)
}

func brokenMemberFixture(t *testing.T) string {
	t.Helper()
	return memberFixture(t, map[string]string{
		"third/code.mk":  "import missing.three\n",
		"first/code.mk":  "import missing.one\n",
		"second/code.mk": "import missing.two\n",
	})
}

func memberSentinels(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, word := range want {
		i := strings.Index(out, word)
		if i < 0 {
			t.Fatalf("missing or out of order %q in %q", word, out)
		}
		out = out[i+len(word):]
	}
}

func TestWorkspace_MemberSelection(t *testing.T) {
	ws := brokenMemberFixture(t)
	for _, name := range []string{"check", "build", "test"} {
		t.Run(name, func(t *testing.T) {
			for _, root := range []string{ws + "/...", filepath.Join(ws, "first")} {
				st, out, errOut := mk(name, "--member", "pkgsecond", root, "--member=third", "--member", "pkgthird", "-j", "8")
				if st != 1 || out != "" {
					t.Fatalf("%s: status %d stdout %q stderr %q, want member diagnostics", root, st, out, errOut)
				}
				memberSentinels(t, errOut, "missing.three", "missing.two")
				if strings.Contains(errOut, "missing.one") || strings.Count(errOut, ": E0202 ") != 2 {
					t.Fatalf("unexpected member output %q", errOut)
				}
			}
			st, out, errOut := mk(name, ws+"/...", "--member", "third", "--member", "bogus")
			if st != 2 || out != "" || !strings.Contains(errOut, "no such member") || !strings.Contains(errOut, "bogus") ||
				!strings.Contains(errOut, "pkgfirst") || strings.Contains(errOut, "missing.three") {
				t.Fatalf("unknown member: status %d stdout %q stderr %q", st, out, errOut)
			}
		})
	}
	t.Chdir(ws)
	if st, _, errOut := mk("check", "--member", "pkgfirst"); st != 1 || !strings.Contains(errOut, "missing.one") ||
		strings.Contains(errOut, "missing.two") || strings.Contains(errOut, "missing.three") {
		t.Errorf("current workspace: status %d stderr %q", st, errOut)
	}
	if st, _, errOut := mk("test", "--std=std.rt", "--member", "third"); st != 2 || !strings.Contains(errOut, "--std") ||
		strings.Contains(errOut, "not defined") {
		t.Errorf("--std with a member: status %d stderr %q", st, errOut)
	}
	if st, _, errOut := mk("check", "--all-targets", "./...", "--member", "third"); st != 1 || !strings.Contains(errOut, "missing.three") {
		t.Errorf("--all-targets with a member: status %d stderr %q", st, errOut)
	}
	standalone := writeFiles(t, map[string]string{
		"pkg.mk":  "const Package = pkg.Package(\n    name: \"standalone\",\n)\n",
		"code.mk": "import missing.standalone\n",
	})
	if st, _, errOut := mk("check", "--member", "standalone", standalone+"/..."); st != 1 || !strings.Contains(errOut, "missing.standalone") {
		t.Errorf("standalone selector: status %d stderr %q", st, errOut)
	}
	if st, _, errOut := mk("run", "--member", "third"); st != 2 || !strings.Contains(errOut, "flag provided but not defined: -member") {
		t.Errorf("run should not accept member selection: status %d stderr %q", st, errOut)
	}
}

func TestWorkspace_ExactMemberNameBeforeAlias(t *testing.T) {
	ws := writeFiles(t, map[string]string{
		"pkg.mk":    "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk":  "const Package = pkg.Package(\n    name: \"renamed\",\n)\n",
		"b/pkg.mk":  "const Package = pkg.Package(\n    name: \"a\",\n)\n",
		"a/code.mk": "import missing.fromdir\n",
		"b/code.mk": "import missing.fromname\n",
	})
	for _, command := range []string{"check", "build", "test"} {
		t.Run(command, func(t *testing.T) {
			for _, tc := range []struct{ root, name string }{
				{ws + "/...", "a"},
				{filepath.Join(ws, "a"), "a"},
				{ws, "b"}, // an unshadowed alias still works
			} {
				st, out, errOut := mk(command, tc.root, "--member", tc.name, "-j", "8")
				if st != 1 || out != "" || !strings.Contains(errOut, "missing.fromname") || strings.Contains(errOut, "missing.fromdir") {
					t.Errorf("from %s, --member %s: %d, stdout %q, stderr %q", tc.root, tc.name, st, out, errOut)
				}
			}
		})
	}
}

func TestWorkspace_TargetManifestDiagnostics(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the Windows GUI manifest must be valid on the discovery host")
	}
	ws := writeFiles(t, map[string]string{
		"pkg.mk":    "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk":  "const Package = pkg.Package(\n    name: \"a\",\n    bins: [pkg.Bin(name: \"gui\", root: \".\", subsystem: \"windows\")],\n)\n",
		"a/main.mk": "export Main(sys: &System): int {\n    return 0\n}\n",
		"b/pkg.mk":  "const Package = pkg.Package(\n    name: \"b\",\n)\n",
	})
	for _, tc := range []struct {
		cmd   string
		flags []string
		count int
	}{
		{"check", nil, 2},
		{"build", nil, 2},
		{"test", nil, 2},
		{"check", []string{"--member", "b"}, 1},
	} {
		t.Run(tc.cmd+strings.Join(tc.flags, " "), func(t *testing.T) {
			st, out, errOut := mk(append([]string{tc.cmd, "--json", "--target=x86_64-linux", "-j", "8", ws + "/..."}, tc.flags...)...)
			docs, other := out, errOut
			if tc.cmd == "test" {
				docs, other = errOut, out
			}
			if st != 1 || other != "" {
				t.Fatalf("want compile diagnostics: %d, stdout %q, stderr %q", st, out, errOut)
			}
			d := json.NewDecoder(strings.NewReader(docs))
			for range tc.count {
				var doc json.RawMessage
				if err := d.Decode(&doc); err != nil || !strings.Contains(string(doc), `"code":"E0202"`) || !strings.Contains(string(doc), "subsystem") {
					t.Fatalf("want E0202 for the subsystem: %s (%v)", doc, err)
				}
			}
			if err := d.Decode(new(json.RawMessage)); err != io.EOF {
				t.Fatalf("after the member documents: %v, want EOF", err)
			}
		})
	}
}

func TestWorkspace_BlockedLibraryOutput(t *testing.T) {
	ws := writeFiles(t, map[string]string{
		"pkg.mk": "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk": `const Package = pkg.Package(
    name: "a",
    bins: [
        pkg.Bin(name: "api", root: "lib", kind: "dynamic", runtime: "none"),
        pkg.Bin(name: "next", root: "bin"),
    ],
)
`,
		"a/lib/api.mk":  "export extern Api(): i32 {\n    return 0\n}\n",
		"a/bin/main.mk": "export Main(sys: &System): int {\n    return 0\n}\n",
		"b/pkg.mk":      "const Package = pkg.Package(\n    name: \"b\",\n    bins: [pkg.Bin(name: \"last\", root: \".\")],\n)\n",
		"b/main.mk":     "export Main(sys: &System): int {\n    return 0\n}\n",
	})
	outputs := []string{"api.dll", "api.h", "api.lib", "api.pdb"}
	for i, blocked := range outputs {
		t.Run(blocked, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.Mkdir(blocked, 0o755); err != nil {
				t.Fatal(err)
			}
			st, out, errOut := mk("build", "--target=x86_64-windows", "--release", "--symbols", "-j", "8", ws+"/...")
			if st != 2 || out != "" || strings.Count(errOut, ": E0001 ") != 1 || !strings.Contains(errOut, "cannot write the executable ") ||
				!strings.Contains(errOut, blocked+"\n") {
				t.Fatalf("want one placement failure for %s: %d, stdout %q, stderr %q", blocked, st, out, errOut)
			}
			for j, name := range outputs {
				fi, err := os.Stat(name)
				switch {
				case j < i && (err != nil || !fi.Mode().IsRegular()):
					t.Errorf("earlier %s was not published: %v", name, err)
				case j == i && (err != nil || !fi.IsDir()):
					t.Errorf("blocking directory %s was replaced: %v", name, err)
				case j > i && !os.IsNotExist(err):
					t.Errorf("later %s was published after %s failed: %v", name, blocked, err)
				}
			}
			for _, name := range []string{"next.exe", "next.pdb", "last.exe", "last.pdb"} {
				if fi, err := os.Stat(name); err != nil || !fi.Mode().IsRegular() {
					t.Errorf("independent %s was not published: %v", name, err)
				}
			}
		})
	}
}

func TestWorkspace_BuildContinuesWithoutPlacement(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		status       int
	}{
		{"compile error", "import missing.first\n", 1},
		{"zero bins", "export Value(): int {\n    return 1\n}\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := writeFiles(t, map[string]string{
				"pkg.mk":        "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"first\", \"next\"],\n)\n",
				"first/pkg.mk":  "const Package = pkg.Package(\n    name: \"first\",\n)\n",
				"first/code.mk": tc.source,
				"next/pkg.mk":   "const Package = pkg.Package(\n    name: \"next\",\n    bins: [pkg.Bin(name: \"next\", root: \".\")],\n)\n",
				"next/main.mk":  "export Main(sys: &System): int {\n    return 0\n}\n",
			})
			for _, jobs := range []string{"1", "8"} {
				t.Run("j"+jobs, func(t *testing.T) {
					t.Chdir(t.TempDir())
					st, out, errOut := mk("build", "--target=x86_64-windows", "-j", jobs, "--no-cache", ws+"/...")
					if st != tc.status || out != "" || (st == 0 && errOut != "") ||
						(st == 1 && !strings.Contains(errOut, "missing.first")) {
						t.Fatalf("build: %d, stdout %q, stderr %q", st, out, errOut)
					}
					if fi, err := os.Stat("next.exe"); err != nil || !fi.Mode().IsRegular() {
						t.Fatalf("second member's executable was not placed: %v", err)
					}
				})
			}
		})
	}
}

func TestWorkspace_OrderedOutput(t *testing.T) {
	broken := brokenMemberFixture(t) + "/..."
	testable := memberFixture(t, map[string]string{
		"third/code.mk":  "test \"third test\" {\n    Assert(true)\n}\n",
		"first/code.mk":  "test \"first test\" {\n    Assert(true)\n}\n",
		"second/code.mk": "test \"second test\" {\n    Assert(true)\n}\n",
	}) + "/..."
	for _, tc := range []struct {
		name, cmd, root  string
		status           int
		textOut, jsonOut bool
		sentinels        []string
	}{
		{"check", "check", broken, 1, false, true, []string{"missing.three", "missing.one", "missing.two"}},
		{"build", "build", broken, 1, false, true, []string{"missing.three", "missing.one", "missing.two"}},
		{"test diagnostics", "test", broken, 1, false, false, []string{"missing.three", "missing.one", "missing.two"}},
		{"test reports", "test", testable, 0, true, true, []string{"third test", "first test", "second test"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, format := range []string{"text", "json"} {
				t.Run(format, func(t *testing.T) {
					args := []string{tc.cmd, tc.root}
					if format == "json" {
						args = append(args, "--json")
					}
					s1, o1, e1 := mk(append(args, "-j", "1")...)
					s8, o8, e8 := mk(append(args, "-j", "8")...)
					if s1 != tc.status || s8 != s1 || o8 != o1 || e8 != e1 {
						t.Fatalf("-j 1: %d %q %q\n-j 8: %d %q %q", s1, o1, e1, s8, o8, e8)
					}
					chosen, other := e8, o8
					if format == "json" && tc.jsonOut || format == "text" && tc.textOut {
						chosen, other = o8, e8
					}
					if other != "" {
						t.Fatalf("unexpected output on other stream %q", other)
					}
					memberSentinels(t, chosen, tc.sentinels...)
					if format == "json" {
						d := json.NewDecoder(strings.NewReader(chosen))
						for range tc.sentinels {
							var doc json.RawMessage
							if err := d.Decode(&doc); err != nil {
								t.Fatal(err)
							}
						}
						if err := d.Decode(new(json.RawMessage)); err != io.EOF {
							t.Fatalf("after the member documents: %v, want EOF", err)
						}
					}
				})
			}
		})
	}
	// A usage failure in the middle does not stop a later compilation error.
	root := memberFixture(t, map[string]string{
		"third/code.mk":  "import missing.three\n",
		"first/code.mk":  "export F() {\n}\n",
		"second/code.mk": "import missing.two\n",
	})
	st, _, errOut := mk("build", root+"/...", "--bin", "unknown", "-j", "8")
	if st != 2 {
		t.Fatalf("status %d, want 2: %s", st, errOut)
	}
	memberSentinels(t, errOut, "missing.three", "no bin named unknown", "missing.two")
}

func TestWorkspace_CLIOverlapsMembers(t *testing.T) {
	llvm := workspaceTestLLVM(t)
	for _, env := range []string{"pinned", "MK_LLVM", "PATH"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("LIB", "")
			if env == "pinned" {
				t.Setenv("PATH", llvm)
				workspaceTestOverlap(t, "--llvm", llvm)
				return
			}
			if runtime.GOOS != "windows" {
				t.Skip("requires a Windows directory junction")
			}
			if env == "PATH" {
				clang := "clang"
				if runtime.GOOS == "windows" {
					clang += ".exe"
				}
				for _, d := range toolchain.DefaultDirs(runtime.GOOS) {
					if fi, err := os.Stat(filepath.Join(d, clang)); err == nil && !fi.IsDir() {
						t.Skipf("default LLVM directory %s precedes PATH discovery", d)
					}
				}
			}
			alias := filepath.Join(t.TempDir(), "junction")
			workspaceJunction(t, alias, llvm)
			t.Setenv("MK_LLVM", "")
			t.Setenv("PATH", llvm)
			t.Setenv(env, alias)
			workspaceTestOverlap(t)
		})
	}
}

func workspaceTestLLVM(t *testing.T) string {
	t.Helper()
	tools, err := toolchain.Discover(toolchain.Options{})
	if err != nil {
		t.Fatalf("discover LLVM: %v", err)
	}
	return tools.Dir
}

func workspaceTestOverlap(t *testing.T, flags ...string) {
	t.Helper()
	dir := filepath.ToSlash(t.TempDir())
	started, release := dir+"/started", dir+"/release"
	const wait = `import std.fs
import std.time

Wait(io: Io, path: str): Canceled!void {
    for true {
        _ = fs.Stat(io, path) else {
            try io.Sleep(time.Millis(10))
            continue
        }
        return
    }
}

`
	ws := memberFixture(t, map[string]string{
		"third/code.mk": wait + fmt.Sprintf(`test "held member" (sys: &System) {
    try fs.WriteAll(sys.io, %q, "started".AsBytes())
    try Wait(sys.io, %q)
}
`, started, release),
		"first/code.mk": wait + fmt.Sprintf(`test "overlapping member" (sys: &System) {
    try Wait(sys.io, %q)
}
`, started),
		"second/code.mk": fmt.Sprintf(`import std.fs

test "releasing member" (sys: &System) {
    try fs.WriteAll(sys.io, %q, "done".AsBytes())
}
`, release),
	})
	// With two worker slots, the releaser cannot start until the second
	// member finishes, and the first cannot finish until it is released.
	// Allow for cold test-runner builds on a loaded host before the releaser
	// runs. The timeout only breaks a stuck barrier.
	st, out, errOut := mk(append([]string{"test", ws + "/...", "-j", "4", "--timeout", "2m"}, flags...)...)
	if st != 0 || errOut != "" {
		t.Fatalf("workspace members did not complete the barrier: %d, stdout %q, stderr %q", st, out, errOut)
	}
	memberSentinels(t, out, `PASS main "held member"`, `PASS main "overlapping member"`, `PASS main "releasing member"`)
}

func TestWorkspace_TestReadsEarlierGeneratedView(t *testing.T) {
	llvm := workspaceTestLLVM(t)
	t.Setenv("PATH", llvm)
	t.Setenv("LIB", "")
	target := driver.HostTarget().Name
	const gen = `export Make(g: mut Gen) {
    var s := 0
    for i in 0..250000 {
        s = (s + i) % 1000003
    }
    g.Emit(quote {
        export const Helper: int = $(s)
    })
}
`
	type report struct {
		status         int
		stdout, stderr string
	}
	run := func(jobs string) report {
		files := map[string]string{
			"pkg.mk":          "const Package = pkg.Package(\n    name: \"workspace\",\n    members: [\"producer\", \"reader\"],\n)\n",
			"producer/pkg.mk": "const Package = pkg.Package(\n    name: \"producer\",\n)\n",
			"producer/g/g.mk": gen,
			"producer/a/a.mk": "import g\n\ngen g.Make()\n",
			"reader/pkg.mk":   "const Package = pkg.Package(\n    name: \"reader\",\n)\n",
		}
		var load strings.Builder
		for i := range 3000 {
			fmt.Fprintf(&load, "export F%d(x: int): int {\n    return x + %d\n}\n\n", i, i)
		}
		files["producer/g/load.mk"] = load.String()
		for i := range 400 {
			files[fmt.Sprintf("producer/b%d/b.mk", i)] = files["producer/a/a.mk"]
		}
		ws := writeFiles(t, files)
		view := filepath.ToSlash(filepath.Join(ws, "producer", "a", "gen", target, "gen.mk"))
		reader := fmt.Sprintf(`import std.fs

test "read earlier view" (sys: &System) {
    text := try fs.ReadText(sys.arena, sys.io, %q)
    Assert(text.Len() > 0)
}
`, view)
		if err := os.WriteFile(filepath.Join(ws, "reader", "t.mk"), []byte(reader), 0o644); err != nil {
			t.Fatal(err)
		}
		st, out, errOut := mk("test", "--llvm", llvm, "--target", target, "-j", jobs, ws+"/...")
		return report{st, out, errOut}
	}
	parallel, serial := run("8"), run("1")
	if serial.status != 0 || !strings.Contains(serial.stdout, `PASS main "read earlier view"`) {
		t.Fatalf("-j 1 did not read the generated view: %+v", serial)
	}
	if parallel != serial {
		t.Fatalf("-j 8 differs from -j 1:\nparallel: %+v\nserial: %+v", parallel, serial)
	}
}

func TestWorkspace_BuildOutputs(t *testing.T) {
	files := map[string]string{}
	for i, name := range []string{"third", "first", "second"} {
		files[name+"/pkg.mk"] = fmt.Sprintf(`const Package = pkg.Package(
    name: "pkg%s",
    bins: [
        pkg.Bin(name: "same", root: "bin"),
        pkg.Bin(name: "api", root: "lib", kind: "static"),
    ],
)
`, name)
		files[name+"/bin/main.mk"] = fmt.Sprintf("export Main(sys: &System): int {\n    return %d\n}\n", i)
		files[name+"/lib/api.mk"] = fmt.Sprintf("export extern Api%d(): i32 {\n    return %d\n}\n", i, i)
	}
	ws := memberFixture(t, files)
	cwd := t.TempDir()
	t.Chdir(cwd)
	for _, tc := range []struct {
		name, target string
		flags        []string
	}{
		{"llvm-dev", "x86_64-windows", nil},
		{"coff-release", "x86_64-windows", []string{"--release", "--symbols"}},
		{"native", "x86_64-windows", []string{"--backend=native"}},
		{"elf", "x86_64-linux", nil},
		{"arm64-elf", "aarch64-linux", nil},
		{"arm64-macho", "aarch64-macos", []string{"--bin", "same"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serial, parallel := t.TempDir(), t.TempDir()
			read := func(dir string) map[string]string {
				t.Helper()
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				got := make(map[string]string, len(entries))
				for _, entry := range entries {
					b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
					if err != nil {
						t.Fatal(err)
					}
					got[entry.Name()] = string(b)
				}
				return got
			}
			args := append([]string{"build", "--target", tc.target}, tc.flags...)
			t.Chdir(serial)
			for _, name := range []string{"third", "first", "second"} {
				if st, out, errOut := mk(append(args, "-j", "1", filepath.Join(ws, name))...); st != 0 {
					t.Fatalf("%s: %d %q %q", name, st, out, errOut)
				}
			}
			want := read(serial)
			if tc.target != "aarch64-macos" && (!strings.Contains(want["api.h"], "Api2(") || strings.Contains(want["api.h"], "Api0(")) {
				t.Fatalf("serial header does not come from the last member: %q", want["api.h"])
			}
			if tc.name == "coff-release" && want["same.pdb"] == "" {
				t.Fatal("release reference build did not produce a PDB")
			}
			t.Chdir(parallel)
			if st, out, errOut := mk(append(args, "-j", "8", ws+"/...")...); st != 0 {
				t.Fatalf("workspace: %d %q %q", st, out, errOut)
			}
			got := read(parallel)
			if !maps.Equal(got, want) {
				t.Errorf("parallel artifacts differ from serial")
				for name, b := range want {
					if got[name] != b {
						t.Errorf("%s differs", name)
					}
				}
			}
		})
	}
	one := filepath.Join(cwd, "chosen.exe")
	st, _, errOut := mk("build", "--target=x86_64-windows", "--bin", "same", "-o", one, ws+"/...", "--member", "first")
	if st != 0 {
		t.Fatalf("one selected member -o: %d %q", st, errOut)
	}
	if _, err := os.Stat(one); err != nil {
		t.Fatal(err)
	}
	if st, _, errOut := mk("build", "-o", one, ws+"/...", "--member", "first", "--member", "third"); st != 2 ||
		!strings.Contains(errOut, "names 2 members") {
		t.Errorf("two selected members -o: %d %q", st, errOut)
	}
}

func TestWorkspace_SharedOutputs(t *testing.T) {
	files := map[string]string{}
	for i, name := range []string{"third", "first", "second"} {
		files[name+"/pkg.mk"] = fmt.Sprintf(`const Package = pkg.Package(
    name: "pkg%s",
    bins: [pkg.Bin(name: "shared", root: ".")],
)
`, name)
		files[name+"/"+name+".mk"] = fmt.Sprintf(`Value(): int {
    return %d
}

export Main(sys: &System): int {
    return Value()
}

test "%s test" {
    Assert(Value() == %d)
}
`, i, name, i)
	}
	ws := memberFixture(t, files)
	dir := t.TempDir()
	t.Chdir(dir)
	t.Run("coverage", func(t *testing.T) {
		lcov := filepath.Join(dir, "all.lcov")
		st, out, errOut := mk("test", "--cover-out", lcov, "-j", "8", ws+"/...")
		if st != 0 {
			t.Fatalf("test coverage: %d %q %q", st, out, errOut)
		}
		memberSentinels(t, out, "third test", "first test", "second test")
		b, err := os.ReadFile(lcov)
		if err != nil || !strings.Contains(string(b), "/second/second.mk") || strings.Contains(string(b), "/first/first.mk") {
			t.Fatalf("the shared lcov file should name the last member: %q (%v)", b, err)
		}
	})
	t.Run("emitted IR", func(t *testing.T) {
		want, got := filepath.Join(dir, "last-ir"), filepath.Join(dir, "all-ir")
		for _, row := range []struct{ out, root string }{{want, filepath.Join(ws, "second")}, {got, ws + "/..."}} {
			st, out, errOut := mk("build", "--emit-ll", row.out, "--target=x86_64-windows", "-j", "8", row.root)
			if st != 0 {
				t.Fatalf("emit IR: %d %q %q", st, out, errOut)
			}
		}
		lls, err := filepath.Glob(filepath.Join(want, "shared", "*.ll"))
		if err != nil || len(lls) == 0 {
			t.Fatalf("no reference IR: %v", err)
		}
		for _, file := range lls {
			expected, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(got, "shared", filepath.Base(file)))
			if err != nil || string(expected) != string(b) {
				t.Errorf("shared IR for %s differs from the last member (%v)", filepath.Base(file), err)
			}
		}
	})
}

func TestWorkspace_CopiedDLL(t *testing.T) {
	files := map[string]string{}
	for _, name := range []string{"third", "first", "second"} {
		files[name+"/pkg.mk"] = fmt.Sprintf(`const Package = pkg.Package(
    name: "pkg%s",
    bins: [pkg.Bin(name: "same", root: ".")],
    links: [pkg.Link(name: "payload.dll", kind: "dynamic", path: "ffi/payload.dll", target: "x86_64-windows")],
    unsafe_modules: ["."],
)
`, name)
		files[name+"/main.mk"] = `extern Payload(): i32

export Main(sys: &System): int {
    unsafe "Payload takes no arguments and returns an integer" {
        return int(Payload())
    }
}
`
	}
	ws := memberFixture(t, files)
	for i, name := range []string{"third", "first", "second"} {
		dll := writeFiles(t, map[string]string{
			"pkg.mk": `const Package = pkg.Package(
    name: "payload",
    bins: [pkg.Bin(name: "payload", root: ".", kind: "dynamic", runtime: "none")],
)
`,
			"payload.mk": fmt.Sprintf("export extern Payload(): i32 {\n    return %d\n}\n", i),
		})
		dest := filepath.Join(ws, name, "ffi", "payload.dll")
		if st, out, errOut := mk("build", "--target=x86_64-windows", "-o", dest, dll); st != 0 {
			t.Fatalf("build DLL: %d %q %q", st, out, errOut)
		}
	}
	t.Chdir(t.TempDir())
	if st, out, errOut := mk("build", "--target=x86_64-windows", "-j", "8", ws+"/..."); st != 0 {
		t.Fatalf("build workspace: %d %q %q", st, out, errOut)
	}
	want, err := os.ReadFile(filepath.Join(ws, "second", "ffi", "payload.dll"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("payload.dll")
	if err != nil || string(want) != string(got) {
		t.Fatalf("copied DLL differs from the last member's DLL (%v)", err)
	}
}
