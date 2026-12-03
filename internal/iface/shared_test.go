// Why: Signature.SharedBeforeFail decides E0411 at a generic's instances in
// other modules, so it must survive the interface, move the signature hash,
// and be refused when its indexes do not name the signature's generics.
// What: TestSignatureSharedBeforeFail and
// TestPrivateUnitRecordSharedBeforeFail.
// How: round-trips in store form into the same session and a fresh one, as
// TestSignatureCPU does, and through EncodePrivateUnitRecord.

package iface

import (
	"bytes"
	"reflect"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestSignatureSharedBeforeFail(t *testing.T) {
	a := withDecls(newGeo(false))
	plain := divSig(a)
	sig := divSig(a)
	sig.SharedBeforeFail = []uint32{0, 1}
	write := func(s *types.Signature) func(w *walker) { return func(w *walker) { w.writeSig(s, false) } }
	var got types.Signature
	read := func(r *reader, d *Decoder) { got = r.readSig(d) }
	if _, err := storeTrip(a, a.env, write(&sig), read); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, sig) {
		t.Errorf("same-session signature:\n got %+v\nwant %+v", got, sig)
	}
	b := withDecls(newGeo(true))
	enc, err := storeTrip(a, b.env, write(&sig), read)
	if err != nil {
		t.Fatal(err)
	}
	if a.h.Signature(&sig) != b.h.Signature(&got) {
		t.Error("signature hash differs across sessions")
	}
	if re, err := storeTrip(b, b.env, write(&got), read); err != nil || !bytes.Equal(re, enc) {
		t.Errorf("re-encoding the signature changed the bytes (err %v)", err)
	}
	if a.h.Signature(&plain) == a.h.Signature(&sig) {
		t.Error("SharedBeforeFail left the signature hash equal")
	}
	one := divSig(a)
	one.SharedBeforeFail = []uint32{0}
	if a.h.Signature(&one) == a.h.Signature(&sig) {
		t.Error("two sets hash equal")
	}
	// A fn literal's content name hashes the literal form, which leaves the
	// set out: the set is computed from the body the name already hashes.
	if a.h.sig(&plain, true) != a.h.sig(&sig, true) {
		t.Error("SharedBeforeFail moved the literal form's hash")
	}
	// No set decodes as nil, as borrow leaves it.
	if _, err := storeTrip(a, a.env, write(&plain), read); err != nil || got.SharedBeforeFail != nil {
		t.Errorf("no set: err %v, SharedBeforeFail %#v", err, got.SharedBeforeFail)
	}
	// An index past the generics, a repeat or a descent is refused.
	for _, bad := range [][]uint32{{2}, {0, 0}, {1, 0}} {
		s := divSig(a)
		s.SharedBeforeFail = bad
		if _, err := storeTrip(a, a.env, write(&s), read); err == nil {
			t.Errorf("SharedBeforeFail %v of a signature with 2 generics decoded", bad)
		}
	}
}

func TestPrivateUnitRecordSharedBeforeFail(t *testing.T) {
	for _, shared := range [][]uint32{nil, {0}, {1, 3}} {
		rec := &PrivateUnitRecord{
			Boundary:         &types.BoundarySummary{NumParams: 1},
			SCCSize:          1,
			SCCDigest:        source.HashString("test", "scc"),
			SharedBeforeFail: shared,
		}
		dec, ok := DecodePrivateUnitRecord(EncodePrivateUnitRecord(rec))
		if !ok || dec == nil {
			t.Fatalf("%v: DecodePrivateUnitRecord failed", shared)
		}
		if !reflect.DeepEqual(dec.SharedBeforeFail, shared) {
			t.Errorf("SharedBeforeFail: got %#v, want %#v", dec.SharedBeforeFail, shared)
		}
	}
	unsorted := &PrivateUnitRecord{Boundary: &types.BoundarySummary{NumParams: 1}, SCCSize: 1, SharedBeforeFail: []uint32{3, 1}}
	if _, ok := DecodePrivateUnitRecord(EncodePrivateUnitRecord(unsorted)); ok {
		t.Error("a descending SharedBeforeFail decoded")
	}
}
