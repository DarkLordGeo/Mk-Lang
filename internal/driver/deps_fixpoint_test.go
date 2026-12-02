// Why: a fetched source package can reach a source requirement through a
// url package, a kit or a path replacement, and the version choice must see
// that requirement as surely as one its manifest states directly.
//
// What: TestSourceFixpoint_HiddenRequirements (a table over url, kit and
// path replacement, each with a new identity or a raised version, with and
// without a cache, and a chain that needs three rounds of the choice),
// TestSourceFixpoint_SameTreeAndMissingVersion,
// TestSourceFixpoint_SupersededParentRepointed, and mixedClient, an HTTP
// client that reaches the git server for https and plain HTTP servers
// directly.
//
// How: source s v1.0.0 names package u by the variant's way; u requires t
// 1.1.0, which exports New where 1.0.0 does not; t 1.1.0 names a url
// package u2, which requires w 1.0.0. The root requires s (and t 1.0.0 when
// the variant raises a version). The build must be clean and list s
// 1.0.0, t 1.1.0 and w 1.0.0 alone, and an offline repeat must be clean and
// leave pkg.sum as it was.

package driver

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// mixedClient is gs.client for https (the git server, for any host) and the
// default transport for plain HTTP (an archiveServer).
func mixedClient(gs *gitServer) *http.Client {
	git := gs.client()
	return &http.Client{Transport: schemeRouter{https: git.Transport, http: http.DefaultTransport}}
}

// schemeRouter sends a request by its URL's scheme.
type schemeRouter struct{ https, http http.RoundTripper }

func (r schemeRouter) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "https" {
		return r.https.RoundTrip(req)
	}
	return r.http.RoundTrip(req)
}

// sourceVersions is the "source@version" of every source package in the
// build list, sorted.
func sourceVersions(s *Session) []string {
	var out []string
	for _, dp := range s.deps {
		if dp.source != "" {
			out = append(out, dp.source+"@"+dp.version)
		}
	}
	slices.Sort(out)
	return out
}

func TestSourceFixpoint_HiddenRequirements(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	tsrc, wsrc, ssrc := gs.source("someone/t"), gs.source("someone/w"), gs.source("someone/s")
	xsrc := gs.source("someone/x") // only ever replaced by a path
	// u2, by url, requires w; t 1.1.0 names u2.
	u2 := tarGzOf(t, "", map[string]string{
		"pkg.mk":    depManifest("u2", srcDep("w", wsrc, "1.0.0")),
		"src/u2.mk": "import w.src\n\nexport U2(): int {\n    return src.W()\n}\n",
	})
	// u, as the variants name it, requires t 1.1.0 and calls what only it has.
	uFiles := map[string]string{
		"pkg.mk":   depManifest("u", srcDep("t", tsrc, "1.1.0")),
		"src/u.mk": "import t.src\n\nexport U(): int {\n    return src.V() + src.New()\n}\n",
	}
	uArch := tarGzOf(t, "", uFiles)
	srv, _ := archiveServer(t, map[string][]byte{"/u2.tar.gz": u2, "/u.tar.gz": uArch})
	gs.tag("someone/w", "1.0.0", map[string]string{"pkg.mk": depManifest("w"),
		"src/w.mk": "export W(): int {\n    return 3\n}\n"})
	// t 1.0.0 names a url package only it reaches: once 1.1.0 replaces it,
	// that package leaves the build too.
	old := tarGzOf(t, "", map[string]string{"pkg.mk": depManifest("old"),
		"src/o.mk": "export O(): int {\n    return 0\n}\n"})
	srvOld, _ := archiveServer(t, map[string][]byte{"/old.tar.gz": old})
	gs.tag("someone/t", "1.0.0", map[string]string{"pkg.mk": depManifest("t", urlDep("old", srvOld.URL+"/old.tar.gz", sha(old))),
		"src/t.mk": "import old.src\n\nexport V(): int {\n    return src.O() + 1\n}\n"})
	gs.tag("someone/t", "1.1.0", map[string]string{"pkg.mk": depManifest("t", urlDep("u2", srv.URL+"/u2.tar.gz", sha(u2))),
		"src/t.mk": "import u2.src\n\nexport V(): int {\n    return 1\n}\n\nexport New(): int {\n    return src.U2()\n}\n"})

	sFiles := func(dep string) map[string]string {
		return map[string]string{"pkg.mk": depManifest("s", dep),
			"src/s.mk": "export S(): int {\n    return 1\n}\n"}
	}
	gs.tag("someone/s", "1.0.0", sFiles(urlDep("u", srv.URL+"/u.tar.gz", sha(uArch))))
	gs.tag("someone/s", "2.0.0", sFiles(`pkg.Dep(name: "u", kit: "u")`))
	gs.tag("someone/s", "3.0.0", sFiles(srcDep("x", xsrc, "1.0.0")))

	type variant struct {
		name, sVersion string
		raise          bool // the root requires t 1.0.0 itself
		noCache        bool
	}
	var table []variant
	for _, v := range []variant{
		{name: "url new identity", sVersion: "1.0.0"},
		{name: "url raised version", sVersion: "1.0.0", raise: true},
		{name: "kit new identity", sVersion: "2.0.0"},
		{name: "kit raised version", sVersion: "2.0.0", raise: true},
		{name: "replaced path new identity", sVersion: "3.0.0"},
		{name: "replaced path raised version", sVersion: "3.0.0", raise: true},
	} {
		table = append(table, v)
		v.name, v.noCache = v.name+" no cache", true
		table = append(table, v)
	}
	for _, tc := range table {
		t.Run(tc.name, func(t *testing.T) {
			deps := []string{srcDep("s", ssrc, tc.sVersion)}
			use := "import s.src\n\nexport A(): int {\n    return src.S()\n}\n"
			if tc.raise {
				deps = append(deps, srcDep("t", tsrc, "1.0.0"))
				use = "import s.src\nimport ts = t.src\n\nexport A(): int {\n    return src.S() + ts.New()\n}\n"
			}
			files := map[string]string{
				"app/pkg.mk": "const Package = pkg.Package(\n    name: \"app\",\n    deps: [" + strings.Join(deps, ", ") + "],\n" +
					"    replace: [pkg.Dep(name: \"" + xsrc + "\", path: \"../x\")],\n)\n",
				"app/a.mk": use,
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
			app := filepath.Join(ws, "app")
			cache := t.TempDir()
			std := fakeStd(t)
			cfg := Config{Root: app, StdDir: std, CacheDir: cache, KitsDir: filepath.Join(ws, "kits"), NoCache: tc.noCache,
				TestHooks: TestHooks{HTTPClient: mixedClient(gs)}}
			want := []string{ssrc + "@" + tc.sVersion, tsrc + "@1.1.0", wsrc + "@1.0.0"}
			s, err := NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			clean(t, s.Check())
			if got := sourceVersions(s); !slices.Equal(got, want) {
				t.Errorf("build list %q, want %q", got, want)
			}
			for _, dp := range s.deps {
				if dp.name == "old" {
					t.Errorf("the build keeps %s, which only t 1.0.0 reached", dp.from)
				}
			}
			sum, err := os.ReadFile(filepath.Join(app, sumFile))
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range []string{tsrc + " v1.1.0 ", wsrc + " v1.0.0 "} {
				if !strings.Contains(string(sum), l) {
					t.Errorf("pkg.sum has no tree line %q:\n%s", l, sum)
				}
			}
			if tc.noCache {
				return
			}
			// Offline, from the cache and pkg.sum alone: the same build list,
			// and pkg.sum as it was.
			cfg.Offline = true
			s, err = NewSession(cfg)
			if err != nil {
				t.Fatal(err)
			}
			clean(t, s.Check())
			if got := sourceVersions(s); !slices.Equal(got, want) {
				t.Errorf("offline build list %q, want %q", got, want)
			}
			if again, _ := os.ReadFile(filepath.Join(app, sumFile)); string(again) != string(sum) {
				t.Errorf("an offline repeat changed pkg.sum:\n%s\nwas\n%s", again, sum)
			}
		})
	}
}

// A version that a hidden requirement raises to, whose tree is the older
// version's own, replaces it (one tree, read once), and a hidden requirement
// on a version with no tag is E0202 no-version at the manifest stating it.
func TestSourceFixpoint_SameTreeAndMissingVersion(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	tsrc, ssrc := gs.source("someone/t"), gs.source("someone/s")
	tFiles := map[string]string{"pkg.mk": depManifest("t"), "src/t.mk": "export V(): int {\n    return 1\n}\n"}
	gs.tag("someone/t", "1.0.0", tFiles)
	gs.tag("someone/t", "1.0.1", tFiles)
	u := func(version string) []byte {
		return tarGzOf(t, "", map[string]string{"pkg.mk": depManifest("u", srcDep("t", tsrc, version)),
			"src/u.mk": "import t.src\n\nexport U(): int {\n    return src.V()\n}\n"})
	}
	same, missing := u("1.0.1"), u("9.0.0")
	srv, _ := archiveServer(t, map[string][]byte{"/same.tar.gz": same, "/missing.tar.gz": missing})
	sFiles := func(dep string) map[string]string {
		return map[string]string{"pkg.mk": depManifest("s", dep), "src/s.mk": "export S(): int {\n    return 1\n}\n"}
	}
	gs.tag("someone/s", "1.0.0", sFiles(urlDep("u", srv.URL+"/same.tar.gz", sha(same))))
	gs.tag("someone/s", "2.0.0", sFiles(urlDep("u", srv.URL+"/missing.tar.gz", sha(missing))))
	app := func(sVersion string) string {
		ws := writeTree(t, map[string]string{
			"app/pkg.mk": depManifest("app", srcDep("s", ssrc, sVersion), srcDep("t", tsrc, "1.0.0")),
			"app/a.mk":   "import s.src\nimport ts = t.src\n\nexport A(): int {\n    return src.S() + ts.V()\n}\n",
		})
		return filepath.Join(ws, "app")
	}
	for _, noCache := range []bool{false, true} {
		cfg := Config{Root: app("1.0.0"), StdDir: fakeStd(t), CacheDir: t.TempDir(), NoCache: noCache,
			TestHooks: TestHooks{HTTPClient: mixedClient(gs)}}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		clean(t, s.Check())
		if got, want := sourceVersions(s), []string{ssrc + "@1.0.0", tsrc + "@1.0.1"}; !slices.Equal(got, want) {
			t.Errorf("no cache %v: build list %q, want %q", noCache, got, want)
		}
	}
	r := depCheck(t, app("2.0.0"), Config{TestHooks: TestHooks{HTTPClient: mixedClient(gs)}})
	e0202(t, r, "no-version", urlCID(srv.URL+"/missing.tar.gz")+"@")
}

// A package that a superseded version brought in and its replacement names
// too stays in the build, with its place (the Dep a missing grant is
// reported at) the root's Dep on the replacement, never the superseded
// version's.
func TestSourceFixpoint_SupersededParentRepointed(t *testing.T) {
	emptyNetrc(t)
	gs := newGitServer(t)
	ssrc, qsrc := gs.source("someone/s"), gs.source("someone/q")
	u := tarGzOf(t, "", map[string]string{"pkg.mk": manifest(map[string]string{"name": `"u"`, "unsafe_modules": `["src"]`}),
		"src/u.mk": "export U(): int {\n    return 1\n}\n"})
	qu := tarGzOf(t, "", map[string]string{"pkg.mk": depManifest("qu", srcDep("s", ssrc, "1.1.0")),
		"src/qu.mk": "export QU(): int {\n    return 1\n}\n"})
	srv, _ := archiveServer(t, map[string][]byte{"/u.tar.gz": u, "/qu.tar.gz": qu})
	uURL := srv.URL + "/u.tar.gz"
	for _, v := range []string{"1.0.0", "1.1.0"} {
		gs.tag("someone/s", v, map[string]string{"pkg.mk": depManifest("s", urlDep("u", uURL, sha(u))),
			"src/s.mk": "import u.src\n\nexport S(): int {\n    return src.U()\n}\n"})
	}
	gs.tag("someone/q", "1.0.0", map[string]string{"pkg.mk": depManifest("q", urlDep("qu", srv.URL+"/qu.tar.gz", sha(qu))),
		"src/q.mk": "export Q(): int {\n    return 1\n}\n"})
	deps := srcDep("s", ssrc, "1.0.0") + ", " + srcDep("q", qsrc, "1.0.0")
	for _, grant := range []bool{false, true} {
		grants := ""
		if grant {
			grants = `"` + uURL + `"`
		}
		ws := writeTree(t, map[string]string{
			"app/pkg.mk": grantRoot("app", grants, deps),
			"app/a.mk":   "import s.src\n\nexport A(): int {\n    return src.S()\n}\n",
		})
		cfg := Config{Root: filepath.Join(ws, "app"), StdDir: fakeStd(t), CacheDir: t.TempDir(),
			TestHooks: TestHooks{HTTPClient: mixedClient(gs)}}
		s, err := NewSession(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Check()
		if !grant {
			// The root's Dep on s, the first of line 3.
			col := strings.Index(grantRoot("app", "", deps), "pkg.Dep(") - strings.Index(grantRoot("app", "", deps), "    deps:") + 1
			want := "pkg.mk:3:" + strconv.Itoa(col) + ":E0215"
			if got := lines(r); len(got) != 1 || got[0] != want {
				t.Errorf("without the grant: %q, want %s\n%s", got, want, r.Report.Text(r.Sources))
			}
			continue
		}
		clean(t, r)
		if got, want := sourceVersions(s), []string{qsrc + "@1.0.0", ssrc + "@1.1.0"}; !slices.Equal(got, want) {
			t.Errorf("build list %q, want %q", got, want)
		}
		for _, dp := range s.deps {
			if dp.parent != nil && !slices.Contains(s.deps, dp.parent) {
				t.Errorf("%s's parent %s is not in the build", dp.from, dp.parent.from)
			}
		}
	}
}
