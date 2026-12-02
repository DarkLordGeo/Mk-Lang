// Why: the SCC solver recomputes a member only when a member it read has
// changed, from the latest values; it must settle where rounds settle, at
// a fraction of their evaluations.
// What: TestSCCSolveSynthetic (monotone bitset systems of many shapes,
// both ways, values and evaluation counts) and
// TestSCCGaussSeidelEqualsJacobi (real packages with ring SCCs, both ways:
// --json, every cache file and evaluation counts).
// How: the synthetic systems are table-driven and seeded; the real one
// toggles sccJacobi, so it does not run in parallel.

package driver

import (
	"bytes"
	"fmt"
	"io/fs"
	"math/bits"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mk/internal/types"
)

// bitSystem is member i = gen[i] | each read member's value rotated by
// rot[i][k]: monotone, and a bit may need many steps to travel.
type bitSystem struct {
	gen  []uint64
	deps [][]int
	rot  [][]int
}

// solveBits solves sys one way and returns the values and evaluations.
func solveBits(sys bitSystem, jacobi bool) ([]uint64, int) {
	n := len(sys.gen)
	val := make([]uint64, n)
	next := make([]uint64, n)
	evals := sccSolve(n, jacobi, func(i int, read func(int)) {
		v := sys.gen[i]
		for k, j := range sys.deps[i] {
			read(j)
			v |= bits.RotateLeft64(val[j], sys.rot[i][k])
		}
		next[i] = v | val[i]
	}, func(i int) bool {
		changed := next[i] != val[i]
		val[i] = next[i]
		return changed
	})
	return val, evals
}

func chainSystem(n int, reverse bool) bitSystem {
	s := bitSystem{gen: make([]uint64, n), deps: make([][]int, n), rot: make([][]int, n)}
	for i := range n {
		if j := i - 1; !reverse && j >= 0 {
			s.deps[i], s.rot[i] = []int{j}, []int{0}
		}
		if j := i + 1; reverse && j < n {
			s.deps[i], s.rot[i] = []int{j}, []int{0}
		}
	}
	if reverse {
		s.gen[n-1] = 1
	} else {
		s.gen[0] = 1
	}
	return s
}

func ringSystem(n, rot int) bitSystem {
	s := bitSystem{gen: make([]uint64, n), deps: make([][]int, n), rot: make([][]int, n)}
	for i := range n {
		s.deps[i], s.rot[i] = []int{(i + n - 1) % n}, []int{rot}
	}
	s.gen[0] = 1
	return s
}

func randomSystem(seed uint64, n int) bitSystem {
	r := rand.New(rand.NewPCG(seed, 7))
	s := bitSystem{gen: make([]uint64, n), deps: make([][]int, n), rot: make([][]int, n)}
	for i := range n {
		if r.IntN(4) == 0 {
			s.gen[i] = 1 << r.IntN(64)
		}
		for range r.IntN(4) {
			s.deps[i] = append(s.deps[i], r.IntN(n))
			s.rot[i] = append(s.rot[i], r.IntN(5))
		}
	}
	return s
}

// TestSCCSolveSynthetic: on every system the solver's values equal the
// rounds' values, with no more evaluations; on a chain in member order it
// evaluates each member once where rounds evaluate n(n+1) times.
func TestSCCSolveSynthetic(t *testing.T) {
	t.Parallel()
	type tc struct {
		name     string
		sys      bitSystem
		evals    int // the solver's, when not 0
		jacobi   int // the rounds', when not 0
		strictly bool
	}
	cases := []tc{
		{name: "chain 64", sys: chainSystem(64, false), evals: 64, jacobi: 64 * 65, strictly: true},
		{name: "chain 64 against member order", sys: chainSystem(64, true), strictly: true},
		{name: "ring 64", sys: ringSystem(64, 0), evals: 65, strictly: true},
		{name: "ring 9, rotating", sys: ringSystem(9, 7), strictly: true},
		{name: "one member", sys: chainSystem(1, false), evals: 1, jacobi: 2},
		{name: "self loop", sys: bitSystem{gen: []uint64{1}, deps: [][]int{{0}}, rot: [][]int{{1}}}, evals: 65, jacobi: 65},
	}
	for seed := range uint64(200) {
		cases = append(cases, tc{name: fmt.Sprintf("random %d", seed), sys: randomSystem(seed, 1+int(seed%40))})
	}
	var se, je int
	for _, c := range cases {
		gv, ge := solveBits(c.sys, false)
		jv, jeach := solveBits(c.sys, true)
		if !slices.Equal(gv, jv) {
			t.Fatalf("%s: values %x, rounds %x", c.name, gv, jv)
		}
		if ge > jeach || (c.strictly && ge >= jeach) {
			t.Fatalf("%s: %d evaluations, rounds %d", c.name, ge, jeach)
		}
		if c.evals != 0 && ge != c.evals {
			t.Fatalf("%s: %d evaluations, want %d", c.name, ge, c.evals)
		}
		if c.jacobi != 0 && jeach != c.jacobi {
			t.Fatalf("%s: rounds made %d evaluations, want %d", c.name, jeach, c.jacobi)
		}
		se, je = se+ge, je+jeach
	}
	t.Logf("%d systems: %d evaluations, rounds %d", len(cases), se, je)
}

// TestSCCGaussSeidelEqualsJacobi: packages with ring SCCs of returned and
// stored references, in both declaration orders, check to the same --json
// and leave the same cache files (the settled summaries are in the private
// unit records) with the solver and with rounds, the solver evaluating
// fewer members. Each way keeps one cache, warmed with std first, so the
// counts are the rings'. Not parallel: it sets sccJacobi.
func TestSCCGaussSeidelEqualsJacobi(t *testing.T) {
	const abc = "a: &i32, b: &i32, c: &i32"
	slot := "\nstruct Slot {\n    r: mut &i32\n}\n"
	caller := "\nUse(x: &i32, y: &i32) {\n    r := R0(x, y, x, 3)\n    _ = *r\n}\n"
	srcs := []string{"Warm(x: &i32): &i32 {\n    return x\n}\n"}
	// Each ring also with its members renamed Q(n-1-i), so that the key
	// order the members are solved in runs against the calls.
	member := regexp.MustCompile(`\bR(\d+)\(`)
	for _, n := range []int{2, 7, 8, 16} {
		for _, rot := range []string{"b, c, a", "b, a, c"} {
			for _, src := range []string{ringSource(n, abc, rot, false, false) + caller, ringSource(n, abc, rot, true, false) + slot} {
				srcs = append(srcs, src, member.ReplaceAllStringFunc(src, func(m string) string {
					i, _ := strconv.Atoi(m[1 : len(m)-1])
					return "Q" + strconv.Itoa(n-1-i) + "("
				}))
			}
		}
	}
	defer func() { sccJacobi = false }()
	dirs := [2]string{t.TempDir(), t.TempDir()}
	var evalsAll [2]int64
	for i, src := range srcs {
		root := writeTree(t, pkgFiles(map[string]string{"app/app.mk": src}))
		var out [2][]byte
		var files [2]map[string][]byte
		var evals [2]int64
		for way, jacobi := range []bool{false, true} {
			sccJacobi = jacobi
			before := sccEvals.Load()
			res := frontCheck(t, Config{Root: root, CacheDir: dirs[way], Target: types.X86_64Windows})
			evals[way] = sccEvals.Load() - before
			out[way], files[way] = jsonOf(t, res), sccCacheFiles(t, dirs[way])
		}
		if !bytes.Equal(out[0], out[1]) {
			t.Fatalf("package %d: --json differs\nsolver: %s\nrounds: %s\n%s", i, out[0], out[1], src)
		}
		if len(files[0]) == 0 || len(files[0]) != len(files[1]) {
			t.Fatalf("package %d: %d cache files, rounds %d", i, len(files[0]), len(files[1]))
		}
		for name, b := range files[0] {
			if !bytes.Equal(b, files[1][name]) {
				t.Fatalf("package %d: cache file %s differs\n%s", i, name, src)
			}
		}
		if i == 0 {
			continue // std's SCCs
		}
		if evals[0] > evals[1] || evals[0] == 0 {
			t.Fatalf("package %d: %d evaluations, rounds %d\n%s", i, evals[0], evals[1], src)
		}
		evalsAll[0], evalsAll[1] = evalsAll[0]+evals[0], evalsAll[1]+evals[1]
	}
	t.Logf("%d ring packages: %d member evaluations, rounds %d", len(srcs)-1, evalsAll[0], evalsAll[1])
	if evalsAll[0]*4 > evalsAll[1] {
		t.Fatalf("%d member evaluations, rounds %d: not below a quarter", evalsAll[0], evalsAll[1])
	}
}

// sccCacheFiles reads every file of a cache directory by its slash path,
// except the hints, which are per process, and the GC stamp, a time.
func sccCacheFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); strings.Contains(rel, "/hints/") || strings.HasSuffix(rel, "gc.stamp") {
			return nil
		}
		b, err := os.ReadFile(p)
		files[rel] = b
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
