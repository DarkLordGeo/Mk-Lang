// Why: building one workspace member fetches only the trees that member
// reaches, so a source requirement another member reaches only through a
// fetched package (a url package, a kit or a path package of its source
// dependency) never enters this member's version choice; each member's
// build must still be clean and repeatable, in either order.
//
// What: TestWorkspace_RequirementOnlyAnotherMemberReaches, a table over the
// three ways (url, kit, path replacement) and both build orders.
//
// How: source s names package u by the variant's way; u requires t 1.1.0
// and calls what only it has. Member a requires s; member b requires t
// 1.0.0 alone. Building a chooses t 1.1.0; building b reads s's manifest
// but fetches no tree but t 1.0.0's, so it chooses t 1.0.0. Both builds are
// clean in either order, pkg.sum then holds both t trees, and offline
// repeats of both builds give the same lists and leave pkg.sum as it was.

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorkspace_RequirementOnlyAnotherMemberReaches(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	ssrc, tsrc := gs.source("someone/s"), gs.source("someone/t")
	xsrc := gs.source("someone/x") // only ever replaced by a path
	uFiles := map[string]string{
		"pkg.mk":   depManifest("u", srcDep("t", tsrc, "1.1.0")),
		"src/u.mk": "import t.src\n\nexport U(): int {\n    return src.V() + src.New()\n}\n",
	}
	uArch := tarGzOf(t, "", uFiles)
	srv, _ := archiveServer(t, map[string][]byte{"/u.tar.gz": uArch})
	gs.tag("someone/t", "1.0.0", map[string]string{"pkg.mk": depManifest("t"),
		"src/t.mk": "export V(): int {\n    return 1\n}\n"})
	gs.tag("someone/t", "1.1.0", map[string]string{"pkg.mk": depManifest("t"),
		"src/t.mk": "export V(): int {\n    return 1\n}\n\nexport New(): int {\n    return 2\n}\n"})
	sFiles := func(dep string) map[string]string {
		return map[string]string{"pkg.mk": depManifest("s", dep),
			"src/s.mk": "export S(): int {\n    return 1\n}\n"}
	}
	gs.tag("someone/s", "1.0.0", sFiles(urlDep("u", srv.URL+"/u.tar.gz", sha(uArch))))
	gs.tag("someone/s", "2.0.0", sFiles(`pkg.Dep(name: "u", kit: "u")`))
	gs.tag("someone/s", "3.0.0", sFiles(srcDep("x", xsrc, "1.0.0")))

	for _, way := range []struct{ name, sVersion string }{
		{"url", "1.0.0"},
		{"kit", "2.0.0"},
		{"replaced path", "3.0.0"},
	} {
		for _, bFirst := range []bool{false, true} {
			name := way.name + " a first"
			if bFirst {
				name = way.name + " b first"
			}
			t.Run(name, func(t *testing.T) {
				files := map[string]string{
					"pkg.mk": "const Package = pkg.Package(\n    name: \"ws\",\n    members: [\"a\", \"b\"],\n" +
						"    replace: [pkg.Dep(name: \"" + xsrc + "\", path: \"x\")],\n)\n",
					"a/pkg.mk": depManifest("a", srcDep("s", ssrc, way.sVersion)),
					"a/a.mk":   "import s.src\n\nexport A(): int {\n    return src.S()\n}\n",
					"b/pkg.mk": depManifest("b", srcDep("t", tsrc, "1.0.0")),
					"b/b.mk":   "import t.src\n\nexport B(): int {\n    return src.V()\n}\n",
					// x, the path s 3.0.0's source x is replaced by, names u by
					// path; the kits directory holds u for s 2.0.0.
					"x/pkg.mk": depManifest("x", pathDep("u", "../u")),
					"x/x.mk":   "export X(): int {\n    return 1\n}\n",
				}
				for k, v := range uFiles {
					files["u/"+k] = v
					files["kits/u/"+k] = v
				}
				ws := writeTree(t, files)
				cache := t.TempDir()
				std := fakeStd(t)
				want := map[string][]string{
					"a": {ssrc + "@" + way.sVersion, tsrc + "@1.1.0"},
					"b": {tsrc + "@1.0.0"},
				}
				build := func(member string, offline bool) {
					t.Helper()
					cfg := Config{Root: filepath.Join(ws, member), StdDir: std, CacheDir: cache,
						KitsDir: filepath.Join(ws, "kits"), Offline: offline,
						TestHooks: TestHooks{HTTPClient: mixedClient(gs)}}
					s, err := NewSession(cfg)
					if err != nil {
						t.Fatal(err)
					}
					clean(t, s.Check())
					if got := sourceVersions(s); !slices.Equal(got, want[member]) {
						t.Errorf("%s (offline %v): build list %q, want %q", member, offline, got, want[member])
					}
				}
				order := []string{"a", "b"}
				if bFirst {
					order = []string{"b", "a"}
					build("b", false)
					// b fetched t 1.0.0's tree alone: s's manifest was read,
					// and neither s nor u fetched.
					if n := cachedTrees(t, cache); n != 1 {
						t.Errorf("b: %d trees cached, want 1", n)
					}
					build("a", false)
				} else {
					build("a", false)
					build("b", false)
				}
				if got, want := treeLines(t, ws), []string{ssrc + " v" + way.sVersion, tsrc + " v1.0.0", tsrc + " v1.1.0"}; !slices.Equal(got, want) {
					t.Errorf("pkg.sum tree lines %q, want %q", got, want)
				}
				sum, err := os.ReadFile(filepath.Join(ws, sumFile))
				if err != nil {
					t.Fatal(err)
				}
				// Offline, from the cache and pkg.sum alone: the same lists,
				// and pkg.sum as it was.
				for _, m := range order {
					build(m, true)
				}
				if again, _ := os.ReadFile(filepath.Join(ws, sumFile)); string(again) != string(sum) {
					t.Errorf("offline repeats changed pkg.sum:\n%s\nwas\n%s", again, sum)
				}
			})
		}
	}
}
