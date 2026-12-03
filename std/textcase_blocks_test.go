// Why: std.simd.AsciiCasePrefix's vector forms, and str.ToLower, str.ToUpper
// and FoldCase over them, are compiled anew by each profile and backend; a
// block or tail step that goes wrong under one of them leaves output bytes
// unwritten there alone.
// What: TestTextCaseOracle_VectorBlocks, which runs std.simd's "ascii case
// copy:" blocks (std/simd/tests_casecopy.mk) and std.text's "case blocks:"
// blocks (std/text/tests_case_blocks.mk) at dev, at release and with the
// native backend.
// How: copies std (copyStd) into a temporary root, runs mk test there for
// each package and set of flags, and requires exit 0, a PASS line for every
// named block and as many passes as names.

package std

import (
	"fmt"
	"strings"
	"testing"
)

// tcbBlocks are the blocks TestTextCaseOracle_VectorBlocks runs: per
// package, the --run filter and every block it selects.
var tcbBlocks = []struct {
	pkg, run string
	names    []string
}{
	{"std.simd", "ascii case copy:", []string{
		"ascii case copy: 16 lanes: a scalar of 1 to 4 bytes at every offset of every length to 194 equals the scalar form",
		"ascii case copy: 32 lanes: a scalar of 1 to 4 bytes at every offset of every length to 194 equals the scalar form",
		"ascii case copy: 64 lanes: a scalar of 1 to 4 bytes at every offset of every length to 194 equals the scalar form",
		"ascii case copy: the dispatch: a scalar of 1 to 4 bytes at every offset of every length to 194 equals the scalar form",
		"ascii case copy: 32 ASCII bytes, U+00E9, 60 more: each form counts 32 and leaves the bytes from the scalar on unwritten",
	}},
	{"std.text", "case blocks:", []string{
		"case blocks: a scalar of 1 to 4 bytes at every offset of texts about 1 to 4 vector blocks long maps as its scalars do, in each mode",
		"case blocks: 32 ASCII bytes, U+00C9, 60 more map into stale arena bytes, each byte as its mode maps it",
	}},
}

// TestTextCaseOracle_VectorBlocks runs tcbBlocks at dev, at release and
// with the native backend.
func TestTextCaseOracle_VectorBlocks(t *testing.T) {
	t.Parallel()
	stdDir := copyStd(t, t.TempDir(), nil)
	for _, flags := range [][]string{nil, {"--release"}, {"--backend", "native"}} {
		label := strings.Join(flags, " ")
		if label == "" {
			label = "dev"
		}
		for _, b := range tcbBlocks {
			args := append([]string{"test", "--std=" + b.pkg, "-j", "2", "--run", b.run}, flags...)
			out, status := mkCmdEnv(t, stdDir, stdDir, fsrCache(stdDir), args...)
			if strings.Contains(out, "no usable LLVM") {
				t.Skipf("needs the LLVM toolchain: %s", out)
			}
			want := fmt.Sprintf("%d passed, 0 failed", len(b.names))
			if status != 0 || !strings.Contains(out, want) {
				t.Errorf("%s: mk test %s: exit %d, want %q\n%s", label, b.pkg, status, want, out)
				continue
			}
			for _, n := range b.names {
				if !strings.Contains(out, "PASS "+b.pkg+" \""+n+"\"\n") {
					t.Errorf("%s: no PASS line for %q\n%s", label, n, out)
				}
			}
		}
	}
}
