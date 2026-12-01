// Why: corrupt or adversarial .mkprof MKVP sections must be rejected cleanly
// without panics, OOM allocations, or non-canonical Merge/Lookup results.
//
// What: FuzzPGOVPRecords covering Read, Check, Bytes, Merge, LookupVP, and
// GUID determinism over malformed/truncated/multi-site VP streams.
//
// How: seeds valid single/multi-site VP profiles, truncated headers, bad
// indices, unsorted GUIDs, and saturated counts, checking canonical invariants.

package pgo

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func buildVPSample(sites ...VPSite) []byte {
	p := &Profile{
		Records: []Record{
			{Key: "mk.alpha.Fn", Checksum: [16]byte{1, 2, 3}, Counts: []uint64{10, 4, 6}, VP: sites},
			{Key: "mk.beta.Fn", Checksum: [16]byte{4, 5, 6}, Counts: []uint64{2}},
		},
	}
	b, err := p.Bytes()
	if err != nil {
		panic(err)
	}
	return b
}

func FuzzPGOVPRecords(f *testing.F) {
	ga, gb := GUID("mk.a"), GUID("mk.b")
	if ga > gb {
		ga, gb = gb, ga
	}
	vp1 := buildVPSample(VPSite{Site: 0, Total: 10, Targets: []VPTarget{{GUID: ga, Count: 9}, {GUID: gb, Count: 1}}})
	vp2 := buildVPSample(
		VPSite{Site: 0, Total: 5, Targets: []VPTarget{{GUID: 100, Count: 5}}},
		VPSite{Site: 2, Total: 99, Targets: []VPTarget{{GUID: 200, Count: math.MaxUint64 - 1}, {GUID: 300, Count: 1}}},
	)
	f.Add(vp1, vp2)
	// Truncated inside MKVP header and body.
	for _, cut := range []int{len(vp1) - 1, len(vp1) - 8, len(vp1) - 16, len(vp1) - 25} {
		if cut > 0 {
			f.Add(vp1[:cut], vp2)
		}
	}
	// Trailing garbage byte after VP section.
	f.Add(append(append([]byte(nil), vp1...), 0xFF), vp2)
	// Forged huge VP record count after vpMagic.
	forged := append([]byte(nil), vp1...)
	if idx := bytes.Index(forged, []byte(vpMagic)); idx >= 0 && idx+len(vpMagic)+4 <= len(forged) {
		binary.LittleEndian.PutUint32(forged[idx+len(vpMagic):], 999999)
		f.Add(forged, vp1)
	}

	f.Fuzz(func(t *testing.T, rawA, rawB []byte) {
		pa, errA := Read(bytes.NewReader(rawA))
		pb, errB := Read(bytes.NewReader(rawB))
		if errA == nil {
			if err := pa.Check(); err != nil {
				t.Fatalf("accepted profile failed Check: %v", err)
			}
			round, err := pa.Bytes()
			if err != nil || !bytes.Equal(round, rawA) {
				t.Fatalf("accepted VP profile not canonical roundtrip: %v", err)
			}
			for _, r := range pa.Records {
				sites, ok := pa.LookupVP(r.Key, r.Checksum)
				if (len(r.VP) > 0) != ok || len(sites) != len(r.VP) {
					t.Fatalf("LookupVP mismatch for %q: ok=%v len=%d/%d", r.Key, ok, len(sites), len(r.VP))
				}
			}
		}
		if errA == nil && errB == nil {
			m1, e1 := Merge(pa, pb)
			m2, e2 := Merge(pb, pa)
			if (e1 == nil) != (e2 == nil) {
				t.Fatalf("Merge order affected error: %v vs %v", e1, e2)
			}
			if e1 == nil {
				if !m1.Equal(m2) {
					t.Fatalf("Merge(pa, pb) != Merge(pb, pa)")
				}
				if err := m1.Check(); err != nil {
					t.Fatalf("merged profile invalid: %v", err)
				}
				b, err := m1.Bytes()
				if err != nil {
					t.Fatalf("merged Bytes failed: %v", err)
				}
				rt, err := Read(bytes.NewReader(b))
				if err != nil || !rt.Equal(m1) {
					t.Fatalf("merged VP Read roundtrip failed: %v", err)
				}
			}
		}
	})
}
