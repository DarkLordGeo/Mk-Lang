// Why: element accesses through two slice fields of a `mut` struct parameter
// are disjoint only while each field keeps its buffer. A call that receives
// the parameter may swap or replace the fields, after which the same memory
// is reached under the other field's name; the caller's field alias scopes
// must not span such a call, or LLVM forwards stale values in release.
// What: TestAliasSwapProgramRun runs tests/programs/aliasswap in dev, release
// and (on x86-64 Windows) the native backend and compares each with
// aliasswap.out; TestAliasSwapProgramScopes builds it in release for four
// targets and checks which functions carry parameter field scopes. The
// helpers runAliasProgram and aliasProgramScopes serve every such program.
// How: both drive the mk command built by simdMkExe. The scope test reads the
// pack IR of the hidden --emit-ll dump and collects the scope names codegen
// gives each function's parameter regions ("<fn>: param N...").

package codegen

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// aliasTargets are the targets whose release IR the scope tests read.
var aliasTargets = []string{"x86_64-windows", "x86_64-linux", "aarch64-linux", "aarch64-macos"}

func aliasProgramDir(t *testing.T, name string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "tests", "programs", name))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// runAliasProgram runs tests/programs/<name> in every mode and compares
// its stdout with <name>.out (written from a dev run): dev, release,
// release without ThinLTO, the size profile and, on x86-64 Windows, the
// native backend.
func runAliasProgram(t *testing.T, name string) {
	exe := simdMkExe(t)
	dir := aliasProgramDir(t, name)
	want, err := os.ReadFile(filepath.Join(filepath.Dir(dir), name+".out"))
	if err != nil {
		t.Fatal(err)
	}
	wantLines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(want), "\r\n", "\n")), "\n")
	modes := []struct {
		name string
		args []string
	}{
		{"dev", nil},
		{"release", []string{"--release"}},
		{"release-nolto", []string{"--release", "--lto", "off"}},
		{"size", []string{"--profile", "size"}},
	}
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		modes = append(modes, struct {
			name string
			args []string
		}{"native", []string{"--backend=native"}})
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			args := append(append([]string{"run"}, m.args...), dir)
			cmd := exec.Command(exe, args...)
			cmd.Dir = t.TempDir()
			cmd.WaitDelay = waitDelay
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("mk %v: %v\n%s%s", args, err, out, stderr.Bytes())
			}
			got := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")), "\n")
			if len(got) != len(wantLines) {
				t.Fatalf("mk %v: %d lines, want %d:\n%s", args, len(got), len(wantLines), out)
			}
			for i := range got {
				if got[i] != wantLines[i] {
					t.Errorf("mk %v: pattern line %q, want %q", args, got[i], wantLines[i])
				}
			}
		})
	}
}

var paramScopeName = regexp.MustCompile(`!"(mk\.main\.[A-Za-z0-9_.]+): (param [0-9]+[^"]*)"`)

// aliasProgramScopes builds tests/programs/<name> in release for target and
// returns, per function symbol, the labels of its parameter scopes
// ("param 0 header", "param 1", ...).
func aliasProgramScopes(t *testing.T, name, target string) map[string]map[string]bool {
	t.Helper()
	exe := simdMkExe(t)
	dir := aliasProgramDir(t, name)
	tmp := t.TempDir()
	llDir := filepath.Join(tmp, "ll")
	args := []string{"build", "--release", "--target", target, "--emit-ll", llDir, "-o", filepath.Join(tmp, name+".bin"), dir}
	cmd := exec.Command(exe, args...)
	cmd.Dir = tmp
	cmd.WaitDelay = waitDelay
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mk %v: %v\n%s", args, err, out)
	}
	packs, err := filepath.Glob(filepath.Join(llDir, name, "*.ll"))
	if err != nil || len(packs) == 0 {
		t.Fatalf("no pack IR in %s: %v", llDir, err)
	}
	have := map[string]map[string]bool{}
	for _, p := range packs {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range paramScopeName.FindAllSubmatch(b, -1) {
			fn := string(m[1])
			if have[fn] == nil {
				have[fn] = map[string]bool{}
			}
			have[fn][string(m[2])] = true
		}
	}
	return have
}

// aliasScopesOf returns the scope labels of fn: a plain function's symbol
// is mk.main.<fn>, a generic instance's the name plus a hash.
func aliasScopesOf(have map[string]map[string]bool, fn string) map[string]bool {
	out := map[string]bool{}
	for name, labels := range have {
		if name == "mk.main."+fn || strings.HasPrefix(name, "mk.main."+fn+".") {
			for l := range labels {
				out[l] = true
			}
		}
	}
	return out
}

// TestAliasSwapProgramRun: every pattern of aliasswap prints the same hash
// in each mode as in aliasswap.out. Field scopes that spanned the swapping
// call would let release GVN forward the first read of p.a[i] past the
// write to p.b[j].
func TestAliasSwapProgramRun(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	runAliasProgram(t, "aliasswap")
}

// TestAliasSwapProgramScopes: in release, a function that lends its `mut`
// struct parameter, whole (V1..V4, V6..V9, V11, V13..V15, Rot), as an
// explicit reborrow (V5, V10) or field by field to Swap (V12), has no field
// scopes for it, while Direct, which lends nothing, keeps them. The check
// runs per target since the scopes are emitted the same way for each.
func TestAliasSwapProgramScopes(t *testing.T) {
	t.Parallel()
	needLLVM(t)
	without := []string{"V1", "V2", "V3", "V4", "V5", "V6", "V7", "V8", "V9", "V10", "V11", "V12", "V13", "V14", "V15", "Rot"}
	for _, target := range aliasTargets {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			have := aliasProgramScopes(t, "aliasswap", target)
			if len(aliasScopesOf(have, "Direct")) == 0 {
				t.Errorf("Direct has no parameter field scopes; scopes seen: %v", have)
			}
			for _, fn := range without {
				if s := aliasScopesOf(have, fn); len(s) != 0 {
					t.Errorf("%s has parameter field scopes %v although it passes its mut struct parameter to a call", fn, s)
				}
			}
		})
	}
}
