// Why: a divergence the oracle's quick set finds on the current tip, owned
// by an area other than the oracle, must not fail every run until it is
// fixed, and must not stay tolerated once it is.
//
// What: OracleKnown, the embedded list internal/corpus/oracle4_known.txt
// (LoadOracleKnown, ParseOracleKnown), and OracleKnownList.Judge, which
// splits a run's differences into tolerated and unlisted ones and names the
// entries that no longer reproduce.
//
// How: one entry per line, "<target> <gen version> <program seed> <k>
// <presentation>", sorted by target, program seed and k; '#' starts a
// comment line. An entry is tolerated while a difference of that program and
// seed on that target presents exactly so; for a target the run judged, an
// entry with no such difference (fixed, presenting otherwise, or written for
// another GenVersion) is stale and fails the run, so a fixed bug's entry is
// removed.

package corpus

import (
	"cmp"
	_ "embed"
	"fmt"
	"strconv"
	"strings"
)

//go:embed oracle4_known.txt
var oracleKnownTxt string

// OracleKnown is one entry of the known-divergence list.
type OracleKnown struct {
	Target       string
	Gen          int    // the GenVersion the programs were generated with
	Seed, K      uint64 // the program's seed and the call's k
	Presentation string // DiffOwner's presentation, "native differs; eval = dev = release"
	Line         int    // in the list
}

func (k OracleKnown) String() string {
	return fmt.Sprintf("%s %d %#016x %#016x %s", k.Target, k.Gen, k.Seed, k.K, k.Presentation)
}

func (k OracleKnown) key() string {
	return fmt.Sprintf("%s %016x %016x", k.Target, k.Seed, k.K)
}

// OracleKnownList is the parsed list.
type OracleKnownList struct {
	Entries []OracleKnown
}

// LoadOracleKnown parses the embedded internal/corpus/oracle4_known.txt.
func LoadOracleKnown() (OracleKnownList, error) { return ParseOracleKnown(oracleKnownTxt) }

// ParseOracleKnown reads list text: blank lines and lines starting with '#'
// are skipped; every other line is a target, a decimal GenVersion, a
// program seed and a k (0x hexadecimal), and a non-empty presentation,
// separated by single spaces, with entries in strictly increasing order of
// target, seed and k.
func ParseOracleKnown(text string) (OracleKnownList, error) {
	var l OracleKnownList
	for i, line := range splitLines(text) {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.SplitN(line, " ", 5)
		bad := func(why string) (OracleKnownList, error) {
			return OracleKnownList{}, fmt.Errorf("oracle4_known.txt:%d: %s: want \"<target> <gen version> <0xseed> <0xk> <presentation>\", got %q", i+1, why, line)
		}
		if len(f) != 5 || f[0] == "" || strings.TrimSpace(f[4]) != f[4] || f[4] == "" {
			return bad("five fields")
		}
		k := OracleKnown{Target: f[0], Presentation: f[4], Line: i + 1}
		var err error
		if k.Gen, err = strconv.Atoi(f[1]); err != nil || k.Gen <= 0 {
			return bad("gen version")
		}
		for _, p := range []struct {
			s   string
			out *uint64
		}{{f[2], &k.Seed}, {f[3], &k.K}} {
			h, ok := strings.CutPrefix(p.s, "0x")
			if !ok {
				return bad("seed and k are 0x hexadecimal")
			}
			if *p.out, err = strconv.ParseUint(h, 16, 64); err != nil {
				return bad("seed and k are 0x hexadecimal")
			}
		}
		if n := len(l.Entries); n > 0 && cmp.Compare(l.Entries[n-1].key(), k.key()) >= 0 {
			return OracleKnownList{}, fmt.Errorf("oracle4_known.txt:%d: %s is not after %s", i+1, k, l.Entries[n-1])
		}
		l.Entries = append(l.Entries, k)
	}
	return l, nil
}

// Judge splits diffs, a run's differences on target, into the tolerated
// ones (an entry of target, GenVersion, the program's seed and k presents
// so) and the unlisted ones, and returns the entries of target that no
// difference reproduced: stale ones, each a failure.
func (l OracleKnownList) Judge(target string, diffs []OracleDiff) (tolerated, unlisted []OracleDiff, stale []OracleKnown) {
	hit := make([]bool, len(l.Entries))
	for _, d := range diffs {
		found := false
		for e, k := range l.Entries {
			if k.Target == target && k.Gen == GenVersion && k.Seed == d.Seed && k.K == d.K && k.Presentation == d.Presentation {
				hit[e], found = true, true
				break
			}
		}
		if found {
			tolerated = append(tolerated, d)
		} else {
			unlisted = append(unlisted, d)
		}
	}
	for e, k := range l.Entries {
		if k.Target == target && !hit[e] {
			stale = append(stale, k)
		}
	}
	return tolerated, unlisted, stale
}
