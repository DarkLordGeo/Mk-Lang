// Why: the known-divergence list keeps the quick set green while a
// divergence another area owns is open, and must fail once it is fixed.
// What: TestOracle_KnownList (the committed list parses) and
// TestOracle_KnownJudge (tolerated, unlisted and stale entries, malformed
// lines).
// How: Judge over synthetic differences.

package corpus

import (
	"fmt"
	"strings"
	"testing"
)

func TestOracle_KnownList(t *testing.T) {
	t.Parallel()
	l, err := LoadOracleKnown()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range l.Entries {
		if k.Gen != GenVersion {
			t.Errorf("oracle4_known.txt:%d: %s was written for GenVersion %d, the generator is at %d: rerun TestOracle_Quick and rewrite it", k.Line, k, k.Gen, GenVersion)
		}
		if !strings.Contains(k.Presentation, " differ") {
			t.Errorf("oracle4_known.txt:%d: %q is no presentation", k.Line, k.Presentation)
		}
	}
}

func TestOracle_KnownJudge(t *testing.T) {
	t.Parallel()
	g := GenVersion
	text := fmt.Sprintf(`# a comment

x86_64-linux %d 0x1 0x2 release differs; eval = dev = native
x86_64-windows %d 0x1 0x2 native differs; eval = dev = release
x86_64-windows %d 0x1 0x3 native differs; eval = dev = release
x86_64-windows %d 0x5 0x1 native differs; eval = dev = release
x86_64-windows %d 0x6 0x1 native differs; eval = dev = release
`, g, g, g, g, g+1)
	l, err := ParseOracleKnown(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Entries) != 5 || l.Entries[1].Line != 4 || l.Entries[1].String() != fmt.Sprintf("x86_64-windows %d 0x0000000000000001 0x0000000000000002 native differs; eval = dev = release", g) {
		t.Fatalf("entries %+v", l.Entries)
	}
	nat := "native differs; eval = dev = release"
	diffs := []OracleDiff{
		{Seed: 1, K: 2, Presentation: nat},                                    // listed: tolerated
		{Seed: 1, K: 3, Presentation: "release differs; eval = dev = native"}, // listed, presenting otherwise: unlisted, and its entry stale
		{Seed: 4, K: 1, Presentation: nat},                                    // not listed
		{Seed: 6, K: 1, Presentation: nat},                                    // listed for another GenVersion: unlisted, the entry stale
	}
	tolerated, unlisted, stale := l.Judge("x86_64-windows", diffs)
	if len(tolerated) != 1 || tolerated[0].K != 2 {
		t.Errorf("tolerated %+v, want seed 1 k 2", tolerated)
	}
	if len(unlisted) != 3 || unlisted[0].K != 3 || unlisted[1].Seed != 4 || unlisted[2].Seed != 6 {
		t.Errorf("unlisted %+v, want seed 1 k 3, seed 4 and seed 6", unlisted)
	}
	// Seed 5 no longer reproduces; seed 1 k 3 presents otherwise; seed 6's
	// entry is for another generator. The Linux entry is not judged on
	// Windows.
	if len(stale) != 3 || stale[0].K != 3 || stale[1].Seed != 5 || stale[2].Seed != 6 {
		t.Errorf("stale %+v, want seed 1 k 3, seed 5 and seed 6", stale)
	}
	// A run with no difference leaves every entry of its target stale.
	if _, _, stale := l.Judge("x86_64-linux", nil); len(stale) != 1 || stale[0].Line != 3 {
		t.Errorf("Linux run with no difference: stale %+v, want the Linux entry", stale)
	}
	for _, bad := range []string{
		"x86_64-windows 16 0x1 0x2",
		"x86_64-windows x 0x1 0x2 native differs; eval = dev = release",
		"x86_64-windows 16 1 0x2 native differs; eval = dev = release",
		"x86_64-windows 16 0x1 0xg native differs; eval = dev = release",
		"x86_64-windows 16 0x1 0x2  native differs",
		"x86_64-windows 16 0x2 0x1 a differs; b = c\nx86_64-windows 16 0x1 0x1 a differs; b = c",
		"x86_64-windows 16 0x1 0x1 a differs; b = c\nx86_64-windows 16 0x1 0x1 a differs; b = c",
	} {
		if _, err := ParseOracleKnown(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}
