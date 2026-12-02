// Why: workspace commands must visit exactly the selected members, without
// letting worker completion order change diagnostics or the files written.
// What: the workspace selection, output, and publication tests.
// How: use three distinct package roots and compare serial and parallel CLI
// runs over the same workspace.

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
				if strings.Contains(errOut, "missing.one") || strings.Count(errOut, "E0202 module-not-found:") != 2 {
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
			if !strings.Contains(want["api.h"], "Api2(") || strings.Contains(want["api.h"], "Api0(") {
				t.Fatalf("serial header does not come from the last member: %q", want["api.h"])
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
