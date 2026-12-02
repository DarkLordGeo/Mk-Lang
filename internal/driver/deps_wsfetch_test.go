// Why: in a workspace the version choice runs over every member's
// requirements, but building one member must fetch only the trees that
// member builds: another member's dependency is chosen, not fetched.
//
// What: TestWorkspace_FetchesOnlyWhatTheMemberBuilds and
// TestWorkspace_HiddenRequirementOfMember.
//
// How: members a and b; a requires toml 1.0.0; b requires toml 1.1.0, which
// requires n, and golden, which a never reaches. Building a must build toml
// 1.1.0 and n and record their trees, read golden's manifest and record its
// /pkg.mk line, and neither fetch nor record golden's tree; building b then
// records it.

package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// treeLines is the "<source> v<version>" of every source package's tree
// line of dir's pkg.sum (no url package's), sorted.
func treeLines(t *testing.T, dir string) []string {
	t.Helper()
	sum, err := readPkgSum(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range sum.sorted() {
		f := strings.Fields(l.String())
		if f[1] != "-" && strings.HasPrefix(f[3], "tree-sha256:") {
			out = append(out, f[0]+" "+f[1])
		}
	}
	slices.Sort(out)
	return out
}

// cachedTrees is the number of trees in cache's package cache.
func cachedTrees(t *testing.T, cache string) int {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(cache, "pkg"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range ents {
		if e.IsDir() && len(e.Name()) == 64 {
			n++
		}
	}
	return n
}

func TestWorkspace_FetchesOnlyWhatTheMemberBuilds(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	tsrc, nsrc, gsrc := gs.source("someone/toml"), gs.source("someone/n"), gs.source("someone/golden")
	gs.tag("someone/toml", "1.0.0", tomlFiles("10"))
	gs.tag("someone/toml", "1.1.0", map[string]string{"pkg.mk": depManifest("toml", srcDep("n", nsrc, "1.0.0")),
		"src/toml.mk": "import n.src\n\nexport V(): int {\n    return src.N()\n}\n"})
	gs.tag("someone/n", "1.0.0", map[string]string{"pkg.mk": depManifest("n"),
		"src/n.mk": "export N(): int {\n    return 2\n}\n"})
	gs.tag("someone/golden", "1.0.0", map[string]string{"pkg.mk": depManifest("golden"),
		"src/g.mk": "export G(): int {\n    return 3\n}\n"})
	ws := writeTree(t, map[string]string{
		"pkg.mk":   "const Package = pkg.Package(\n    name: \"ws\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk": depManifest("a", srcDep("toml", tsrc, "1.0.0")),
		"a/a.mk":   "import toml.src\n\nexport A(): int {\n    return src.V()\n}\n",
		"b/pkg.mk": depManifest("b", srcDep("toml", tsrc, "1.1.0"), srcDep("golden", gsrc, "1.0.0")),
		"b/b.mk":   "import toml.src\nimport g = golden.src\n\nexport B(): int {\n    return src.V() + g.G()\n}\n",
	})
	cache := t.TempDir()
	std := fakeStd(t)
	build := func(member string, offline bool) *Session {
		cfg := sourceCfg(gs, cache)
		cfg.Root, cfg.StdDir, cfg.Offline = filepath.Join(ws, member), std, offline
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		clean(t, s.Check())
		return s
	}
	s := build("a", false)
	if got, want := sourceVersions(s), []string{nsrc + "@1.0.0", tsrc + "@1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("a: build list %q, want %q", got, want)
	}
	if got, want := treeLines(t, ws), []string{nsrc + " v1.0.0", tsrc + " v1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("a: pkg.sum tree lines %q, want %q", got, want)
	}
	if sum, _ := os.ReadFile(filepath.Join(ws, sumFile)); !strings.Contains(string(sum), gsrc+" v1.0.0/pkg.mk ") {
		t.Errorf("a: pkg.sum does not record golden's manifest:\n%s", sum)
	}
	if n := cachedTrees(t, cache); n != 2 {
		t.Errorf("a: %d trees cached, want 2", n)
	}
	// a again, offline: the same, from the cache.
	build("a", true)
	// b fetches golden and records its tree.
	s = build("b", false)
	if got, want := sourceVersions(s), []string{gsrc + "@1.0.0", nsrc + "@1.0.0", tsrc + "@1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("b: build list %q, want %q", got, want)
	}
	if got, want := treeLines(t, ws), []string{gsrc + " v1.0.0", nsrc + " v1.0.0", tsrc + " v1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("b: pkg.sum tree lines %q, want %q", got, want)
	}
}

// In a workspace, a requirement a member's fetched package reaches through
// a url package names an identity another member raised: building the
// member fetches that identity at the chosen version, and still not what
// only the other member needs.
func TestWorkspace_HiddenRequirementOfMember(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	ssrc, tsrc, gsrc := gs.source("someone/s"), gs.source("someone/t"), gs.source("someone/golden")
	u := tarGzOf(t, "", map[string]string{"pkg.mk": depManifest("u", srcDep("t", tsrc, "1.0.0")),
		"src/u.mk": "import t.src\n\nexport U(): int {\n    return src.New()\n}\n"})
	srv, _ := archiveServer(t, map[string][]byte{"/u.tar.gz": u})
	gs.tag("someone/s", "1.0.0", map[string]string{"pkg.mk": depManifest("s", urlDep("u", srv.URL+"/u.tar.gz", sha(u))),
		"src/s.mk": "import u.src\n\nexport S(): int {\n    return src.U()\n}\n"})
	gs.tag("someone/t", "1.0.0", map[string]string{"pkg.mk": depManifest("t"), "src/t.mk": "export V(): int {\n    return 1\n}\n"})
	gs.tag("someone/t", "1.1.0", map[string]string{"pkg.mk": depManifest("t"),
		"src/t.mk": "export V(): int {\n    return 1\n}\n\nexport New(): int {\n    return 2\n}\n"})
	gs.tag("someone/golden", "1.0.0", map[string]string{"pkg.mk": depManifest("golden"),
		"src/g.mk": "export G(): int {\n    return 3\n}\n"})
	ws := writeTree(t, map[string]string{
		"pkg.mk":   "const Package = pkg.Package(\n    name: \"ws\",\n    members: [\"a\", \"b\"],\n)\n",
		"a/pkg.mk": depManifest("a", srcDep("s", ssrc, "1.0.0")),
		"a/a.mk":   "import s.src\n\nexport A(): int {\n    return src.S()\n}\n",
		"b/pkg.mk": depManifest("b", srcDep("t", tsrc, "1.1.0"), srcDep("golden", gsrc, "1.0.0")),
		"b/b.mk":   "import t.src\nimport g = golden.src\n\nexport B(): int {\n    return src.New() + g.G()\n}\n",
	})
	cfg := Config{Root: filepath.Join(ws, "a"), StdDir: fakeStd(t), CacheDir: t.TempDir(),
		TestHooks: TestHooks{HTTPClient: mixedClient(gs)}}
	s, err := NewSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clean(t, s.Check())
	if got, want := sourceVersions(s), []string{ssrc + "@1.0.0", tsrc + "@1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("build list %q, want %q", got, want)
	}
	if got, want := treeLines(t, ws), []string{ssrc + " v1.0.0", tsrc + " v1.1.0"}; !slices.Equal(got, want) {
		t.Errorf("pkg.sum tree lines %q, want %q", got, want)
	}
}
