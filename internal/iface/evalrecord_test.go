// Why: a cached E0910, E0902 or E0701 evaluation must hit and replay as it
// was reported, so the record of a failed data file read has to keep its
// reason and path, that of an exhausted evaluation the fuel that ran out (a
// large const's value raises it above the stated one), and that of a refused
// instance the instance and its argument.
// What: TestEvalRecordDataFile, TestEvalRecordFuel, TestEvalRecordSetParam,
// TestEvalRecordSharedBeforeFail.
// How: encodes and decodes an EvalRecord for a missing data file, an
// exhausted fuel and a refused instance, and compares the error and the
// hash of its reads.

package iface

import (
	"reflect"
	"strings"
	"testing"

	"mk/internal/source"
	"mk/internal/types"
)

func TestEvalRecordDataFile(t *testing.T) {
	a, f := ifaceSession(false)
	site := strings.Index(bodyText, "a[i]")
	x := &types.EvalError{Kind: types.EvalDataFile, File: types.DataFileMissing, Path: "data/in.txt", Steps: 2,
		At:    source.NewSpan(f.ID, uint32(site), uint32(site+4)),
		Trace: []source.Span{source.NewSpan(f.ID, uint32(site), uint32(site+4))},
		Items: []types.ItemID{a.id("geo.Main")}}
	rec := &EvalRecord{Err: x, Steps: 2, Site: "geo.Main"}
	rec.Reads.Add(types.Read{Kind: types.ReadData, Key: types.ModuleKey("geo"), Name: "data/in.txt"})
	got, err := DecodeEvalRecord(a.env, EncodeEvalRecord(a.env, a.h, rec))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Err, x) || got.Reads.Hash() != rec.Reads.Hash() {
		t.Errorf("eval record differs: %+v", got.Err)
	}
}

func TestEvalRecordFuel(t *testing.T) {
	a, f := ifaceSession(false)
	site := strings.Index(bodyText, "a[i]")
	x := &types.EvalError{Kind: types.EvalFuel, Steps: 8_388_600, Fuel: 8_388_608,
		At:    source.NewSpan(f.ID, uint32(site), uint32(site+4)),
		Trace: []source.Span{source.NewSpan(f.ID, uint32(site), uint32(site+4))},
		Items: []types.ItemID{a.id("geo.Main")}}
	rec := &EvalRecord{Err: x, Steps: 8_388_600, Site: "geo.Main"}
	got, err := DecodeEvalRecord(a.env, EncodeEvalRecord(a.env, a.h, rec))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Err, x) {
		t.Errorf("eval record differs: %+v", got.Err)
	}
}

func TestEvalRecordSetParam(t *testing.T) {
	a, f := ifaceSession(false)
	site := strings.Index(bodyText, "a[i]")
	x := &types.EvalError{Kind: types.EvalSetParam, Instance: "geo.V[int]", Arg: "int", Steps: 5,
		At:    source.NewSpan(f.ID, uint32(site), uint32(site+4)),
		Trace: []source.Span{source.NewSpan(f.ID, uint32(site), uint32(site+4))},
		Items: []types.ItemID{a.id("geo.Main")}}
	rec := &EvalRecord{Err: x, Steps: 5, Site: "geo.Main"}
	got, err := DecodeEvalRecord(a.env, EncodeEvalRecord(a.env, a.h, rec))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Err, x) {
		t.Errorf("eval record differs: %+v", got.Err)
	}
}

func TestEvalRecordSharedBeforeFail(t *testing.T) {
	a, f := ifaceSession(false)
	site := strings.Index(bodyText, "a[i]")
	x := &types.EvalError{Kind: types.EvalSharedBeforeFail, Instance: "geo.Put[W]", Callee: "Put", Param: "T", Arg: "W", Steps: 7,
		At:    source.NewSpan(f.ID, uint32(site), uint32(site+4)),
		Trace: []source.Span{source.NewSpan(f.ID, uint32(site), uint32(site+4))},
		Items: []types.ItemID{a.id("geo.Main")}}
	rec := &EvalRecord{Err: x, Steps: 7, Site: "geo.Main"}
	got, err := DecodeEvalRecord(a.env, EncodeEvalRecord(a.env, a.h, rec))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Err, x) {
		t.Errorf("eval record differs: %+v", got.Err)
	}
}
