// Why: a warm release build can revisit instance bodies even when it needs
// no new object code.
// What: TestCGBodyCensus_WarmRelease and TestCGBodyCensus_IdentityThreshold.
// How: build two workloads in fresh sessions over private caches and count
// the work done on whole-build hits, pack hits and after a local body edit.

package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

const cgBodyStdSource = `// Why: exercise substantial standard-library bodies in a release build.
// What: Main parses JSON and a URL, then hashes the results.
// How: combine digest bytes from the decoded string and serialized URL.

import std.hash
import std.json
import std.url

/// Parses JSON and a URL and combines their digest bytes.
export Main(sys: &System): json.Error|url.Error!int {
    value := try json.Parse(sys.arena, "\"some text\"")
    text := value.Str() else { return 0 }
    u := try url.Parse(sys.arena, "https://example.test/path?query=value", none)
    json_digest := hash.Sha256(text.AsBytes())
    url_digest := hash.Sha256(u.Href().AsBytes())
    return int(json_digest[0]) +% int(url_digest[0]) +% 11
}
`

// cgBodyManyModules builds a package whose app reaches every leaf. The
// functions have distinct bodies and take a runtime input, so collection
// cannot share them or leave them unvisited.
func cgBodyManyModules(n int) map[string]string {
	files := map[string]string{
		"pkg.mk": "// Why: describe the generated package's executable.\n" +
			"// What: Package declares the app bin.\n" +
			"// How: app is the root, with no external dependencies.\n\n" +
			manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: "app", link_script: "", cpu: "", subsystem: "console")]`}),
	}
	var app, calls strings.Builder
	app.WriteString("// Why: make each leaf module reachable from the bin.\n" +
		"// What: Main combines the results of all leaves.\n" +
		"// How: pass the argument count to each leaf and add its result.\n\n")
	for i := 1; i < n; i++ {
		mod := fmt.Sprintf("leaf%03d", i)
		fmt.Fprintf(&app, "import %s\n", mod)
		fmt.Fprintf(&calls, "    total +%%= %s.Value(x)\n", mod)
		files[mod+"/value.mk"] = fmt.Sprintf(`// Why: give the bin a reachable body in this module.
// What: Value offsets the caller's input.
// How: use a module-specific literal and wrapping addition.

/// Returns x plus this module's offset, wrapping if needed.
export Value(x: int): int {
    return x +%% %d
}
`, i)
	}
	app.WriteString("\n/// Returns the wrapping sum of the leaves' values.\n" +
		"export Main(sys: &System): int {\n    x := sys.args.Len()\n    var total := 0\n")
	app.WriteString(calls.String())
	app.WriteString("    return total\n}\n")
	files["app/main.mk"] = app.String()
	return files
}

type cgBodyTotals struct {
	runs, rewritten int
}

func (c cgBodyTotals) recommendation() string {
	if c.runs == 0 {
		return "no decision (no body visits)"
	}
	if 5*(c.runs-c.rewritten) >= 3*c.runs {
		return "identity-byte memo only"
	}
	return "body codec"
}

func (c cgBodyTotals) identity() string {
	if c.runs == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d/%d (%.3f)", c.runs-c.rewritten, c.runs, float64(c.runs-c.rewritten)/float64(c.runs))
}

func TestCGBodyCensus_IdentityThreshold(t *testing.T) {
	for _, tc := range []struct {
		name string
		cgBodyTotals
		want string
	}{
		{"below", cgBodyTotals{10000, 4001}, "body codec"},
		{"at", cgBodyTotals{5, 2}, "identity-byte memo only"},
		{"above", cgBodyTotals{10000, 3999}, "identity-byte memo only"},
		{"none", cgBodyTotals{}, "no decision (no body visits)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.recommendation(); got != tc.want {
				t.Errorf("recommendation = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCGBodyCensus_WarmRelease(t *testing.T) {
	if os.Getenv("MK_CENSUS") != "1" {
		t.Skip("set MK_CENSUS=1 to count the warm release workloads")
	}
	const modules = 200
	many := cgBodyManyModules(modules)
	tools := needTools(t)
	var pooled cgBodyTotals
	var below, atOrAbove bool
	for _, tc := range []struct {
		name          string
		files         map[string]string
		root          string
		edit          string
		before, after string
	}{
		{"std-heavy", map[string]string{"main.mk": cgBodyStdSource}, "main.mk", "main.mk", "+% 11", "+% 12"},
		{"200-modules", many, ".", "leaf001/value.mk", "+% 1", "+% 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeTree(t, tc.files)
			cfg := Config{Root: filepath.Join(dir, tc.root), Tools: tools, Target: types.X86_64Windows,
				Profile: types.Release, CacheDir: t.TempDir(), Jobs: 2,
				BuildID: source.HashString("test", "cgbody-census")}
			build := func(label string, packObserver bool) (processCountRun, cgBodyTotals) {
				t.Helper()
				r := buildProcessCount(t, cfg, true, packObserver)
				trace := r.r.Trace
				c := cgBodyTotals{trace.CGBodyRuns, trace.CGBodyRewritten}
				if c.rewritten < 0 || c.rewritten > c.runs {
					t.Fatalf("%s: invalid body counts %+v", label, c)
				}
				t.Logf("%s: body-runs=%d rewritten=%d identity=%s packs-cached=%d emitted=%d compiled=%d linked=%v",
					label, c.runs, c.rewritten, c.identity(), len(trace.PacksFromCache), len(trace.PacksEmitted), len(trace.PacksCompiled), trace.Linked)
				return r, c
			}
			cold, coldCounts := build("cold", false)
			if coldCounts.runs == 0 || len(cold.r.Trace.PacksCompiled) == 0 {
				t.Fatal("cold build did not visit bodies and compile packs")
			}
			if tc.root == "." {
				for i := 1; i < modules; i++ {
					name := fmt.Sprintf("leaf%03d", i)
					if !slices.Contains(cold.r.Trace.ModulesResolved, name) {
						t.Fatalf("cold build did not resolve %s", name)
					}
				}
			}
			fast, fastCounts := build("whole-build hit", false)
			warm, warmCounts := build("pack-cache warm", true)
			if fastCounts != (cgBodyTotals{}) || warmCounts != coldCounts {
				t.Errorf("unexpected body counts: cold=%+v fast=%+v pack-warm=%+v", coldCounts, fastCounts, warmCounts)
			}
			if len(fast.counts) != 0 || len(warm.counts) != 0 || len(warm.r.Trace.PacksFromCache) == 0 ||
				!bytes.Equal(cold.exe, fast.exe) || !bytes.Equal(cold.exe, warm.exe) {
				t.Fatal("unchanged builds did not hit warm caches with identical executable bytes")
			}

			changed := strings.Replace(tc.files[tc.edit], tc.before, tc.after, 1)
			if changed == tc.files[tc.edit] {
				t.Fatal("no source edit was made")
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(tc.edit)), []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
			edit, editCounts := build("body edit on warm cache", false)
			tr := edit.r.Trace
			if editCounts.runs == 0 || len(tr.PacksFromCache) == 0 || len(tr.PacksCompiled) == 0 || bytes.Equal(cold.exe, edit.exe) {
				t.Fatal("edited build must revisit bodies, hit some packs, compile others and change the executable")
			}
			decision := editCounts.recommendation()
			t.Logf("body edit: body visits retained %d/%d vs cold, workload recommendation=%s", editCounts.runs, coldCounts.runs, decision)
			pooled.runs += editCounts.runs
			pooled.rewritten += editCounts.rewritten
			below = below || decision == "body codec"
			atOrAbove = atOrAbove || decision == "identity-byte memo only"
		})
	}
	if !t.Failed() {
		t.Logf("warm edits: straddle 0.6=%v", below && atOrAbove)
		t.Logf("recommendation: %s (run-weighted identity=%s; measurement only)", pooled.recommendation(), pooled.identity())
	}
}
