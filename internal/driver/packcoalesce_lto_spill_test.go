// Why: combining hash buckets can create extra bitcode packs when the
// combined module order hits the MIR ops cap.
// What: a cold Windows release build that counts launches when buckets spill.
// How: interleave unevenly sized leaves from two buckets that collide under
// the smaller budget, then count compile and ThinLTO processes.

package driver

import (
	"fmt"
	"strings"
	"testing"

	"mk/internal/types"
)

type coffSpillModule struct {
	path string
	ops  uint32
}

func coffCapSpillLeaves() []coffSpillModule {
	// The first seven modules hash to 8, 0, 0, 0, 8, 8, 8 with 16 buckets.
	// The rest fill the other seven buckets without spilling.
	return []coffSpillModule{
		{"leaf0025", 2000}, {"leaf0058", 3600}, {"leaf0061", 3600}, {"leaf0111", 3600},
		{"leaf0119", 3600}, {"leaf0120", 3600}, {"leaf0133", 2000}, {"leaf0141", 8},
		{"leaf0156", 8}, {"leaf0162", 8}, {"leaf0171", 8}, {"leaf0176", 8}, {"leaf0187", 8},
		{"leaf0195", 8}, {"leaf0202", 8}, {"leaf0207", 8}, {"leaf0208", 8},
	}
}

func TestCoalescePacks_COFFThinLTOCapSpillProcesses(t *testing.T) {
	skipUnderCacheVerify(t)
	files := map[string]string{
		"pkg.mk": manifest(map[string]string{"bins": `[pkg.Bin(name: "app", root: "app", link_script: "", cpu: "", subsystem: "console")]`}),
	}
	var imports, calls strings.Builder
	for i, leaf := range coffCapSpillLeaves() {
		fmt.Fprintf(&imports, "import %s\n", leaf.path)
		fmt.Fprintf(&calls, "    sum = sum +%% %s.Value(n)\n", leaf.path)
		files[leaf.path+"/value.mk"] = fmt.Sprintf(`export Value(n: int): int {
    var v := n
%s    return v +%% %d
}
`, strings.Repeat("    v = v +% n\n", int(leaf.ops)), i+1)
	}
	files["app/main.mk"] = imports.String() + `
export Main(sys: &System): int {
    n := sys.args.Len()
    var sum := n
` + calls.String() + strings.Repeat("    sum = sum +% n\n", 4400) + `    return sum
}
`

	run := buildProcessCount(t, Config{Root: writeTree(t, files), Tools: needTools(t), Target: types.X86_64Windows,
		Profile: types.Release, CacheDir: t.TempDir(), Jobs: 2}, true, false)
	run.log(t, "cold Windows release")
	// Nine leaf packs, one app pack, four std packs and one native support
	// compile. The support compile does not launch a ThinLTO backend.
	if c, b := run.counts["compile"], run.counts["thin-backend"]; c != 15 || b != 14 {
		t.Errorf("got %d compiles and %d ThinLTO backends, want 15 and 14", c, b)
	}
}
