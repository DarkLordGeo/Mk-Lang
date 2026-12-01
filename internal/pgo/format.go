// Why: profile-guided builds read counter profiles written by instrumented
// runs; the file format must be exact, canonical and safe to read from any
// input, because a profile's bytes are part of every release pack key.
//
// What: the .mkprof format (Magic, MaxKeyLen, MaxCount, HashDomain), Record
// and Profile, Read, Check, Bytes, Write, Hash, Lookup, HasKey and Equal.
//
// How: little-endian: the magic, a record count, then per record a key
// length and key, a 16-byte CFG checksum, a counter count and the counters.
// Records are sorted by (Key, Checksum) and unique, so equal profiles have
// equal bytes; Read rejects any other input with an error, never a panic.

// Package pgo reads, writes and merges .mkprof profiles, matches their records
// to functions by stable key and CFG checksum, and computes the hot and cold
// thresholds and branch weights codegen gives LLVM.
// It does not instrument code (codegen) and does not write profiles at run
// time (std/rt).
package pgo

import (
	"bufio"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"unicode/utf8"

	"mk/internal/source"
)

// Format constants of the .mkprof format, version 1.
const (
	// Magic opens every version-1 profile.
	Magic = "MKPROF\x00\x01"
	// vpMagic opens the optional trailing indirect-call value-profile section.
	vpMagic = "MKVP\x00\x00\x00\x01"
	// MaxKeyLen is the longest key Read accepts and Write emits (64 KiB).
	MaxKeyLen = 64 << 10
	// MaxCount bounds count-like fields of the format (2^24 each).
	MaxCount = 1 << 24
	// HashDomain is the source.Hasher domain of Profile.Hash.
	HashDomain = "mk.pgo.v1"
)

// GUID returns LLVM's 64-bit function GUID for symbol sym (little-endian
// low 64 bits of MD5(sym), matching GlobalValue::getGUID for non-internal linkage).
func GUID(sym string) uint64 {
	sum := md5.Sum([]byte(sym))
	return binary.LittleEndian.Uint64(sum[:8])
}

// VPTarget is one observed indirect-call target GUID and its execution count.
type VPTarget struct {
	GUID  uint64
	Count uint64
}

// VPSite is the value-profile histogram for one indirect call site inside a
// function. In canonical records, sites are strictly sorted ascending by Site
// and targets are strictly sorted ascending by GUID.
type VPSite struct {
	Site    uint32
	Total   uint64
	Targets []VPTarget
}

// Record is one function's counters: Key is the function's symbol (stable
// across builds), Checksum the first 16 bytes of the instance body's mir
// CFGChecksum, Counts its counters in codegen's counter order: Counts[0] is
// the entry count. VP holds optional indirect-call value-profile histograms.
type Record struct {
	Key      string
	Checksum source.Hash128
	Counts   []uint64
	VP       []VPSite
}

// Profile is a set of records sorted by (Key, Checksum), bytewise, and unique
// on that pair. Read and Merge produce only such profiles; Write refuses any
// other. A Profile is not modified by any method and may be shared. A nil
// *Profile is the empty profile for every method.
type Profile struct {
	Records []Record
}

// records is p's records, none for a nil p.
func (p *Profile) records() []Record {
	if p == nil {
		return nil
	}
	return p.Records
}

// less orders records by (key bytes, checksum bytes), the file's order.
func less(a, b *Record) bool {
	if a.Key != b.Key {
		return a.Key < b.Key
	}
	return a.Checksum.Compare(b.Checksum) < 0
}

// cmpKey compares a record with (key, sum) in the order of less.
func cmpKey(r *Record, key string, sum source.Hash128) int {
	switch {
	case r.Key < key:
		return -1
	case r.Key > key:
		return 1
	}
	return r.Checksum.Compare(sum)
}

// Read decodes a version-1 profile. Any malformed input is an error,
// never a panic: a bad magic, a truncated header or record, a record count or
// counter count over MaxCount, a key over MaxKeyLen or not UTF-8, records out
// of order or duplicated, and bytes after the last record. Header values never
// size an allocation before the bytes they announce have been read.
func Read(r io.Reader) (*Profile, error) {
	br := bufio.NewReader(r)
	var magic [len(Magic)]byte
	if _, err := io.ReadFull(br, magic[:]); err != nil {
		return nil, readErr("magic", err)
	}
	if string(magic[:]) != Magic {
		return nil, errors.New("pgo: not a version-1 .mkprof file (bad magic)")
	}
	var w8 [8]byte
	if _, err := io.ReadFull(br, w8[:]); err != nil {
		return nil, readErr("record count", err)
	}
	count := binary.LittleEndian.Uint64(w8[:])
	if count > MaxCount {
		return nil, fmt.Errorf("pgo: record count %d is over the limit %d", count, MaxCount)
	}
	p := &Profile{}
	var buf [4096]byte
	for i := uint64(0); i < count; i++ {
		var w4 [4]byte
		if _, err := io.ReadFull(br, w4[:]); err != nil {
			return nil, recErr(i, "key length", err)
		}
		keyLen := binary.LittleEndian.Uint32(w4[:])
		if keyLen > MaxKeyLen {
			return nil, fmt.Errorf("pgo: record %d: key length %d is over the limit %d", i, keyLen, MaxKeyLen)
		}
		key := make([]byte, keyLen) // bounded by MaxKeyLen
		if _, err := io.ReadFull(br, key); err != nil {
			return nil, recErr(i, "key", err)
		}
		if !utf8.Valid(key) {
			return nil, fmt.Errorf("pgo: record %d: key is not UTF-8", i)
		}
		rec := Record{Key: string(key)}
		if _, err := io.ReadFull(br, rec.Checksum[:]); err != nil {
			return nil, recErr(i, "checksum", err)
		}
		if _, err := io.ReadFull(br, w4[:]); err != nil {
			return nil, recErr(i, "counter count", err)
		}
		n := binary.LittleEndian.Uint32(w4[:])
		if n > MaxCount {
			return nil, fmt.Errorf("pgo: record %d (%q): counter count %d is over the limit %d", i, rec.Key, n, MaxCount)
		}
		// Read the counters in bounded chunks, so a large n on a short input
		// fails before it allocates.
		rec.Counts = make([]uint64, 0, min(int(n), len(buf)/8))
		for left := int(n); left > 0; {
			k := min(left, len(buf)/8)
			if _, err := io.ReadFull(br, buf[:k*8]); err != nil {
				return nil, recErr(i, "counters", err)
			}
			for j := 0; j < k; j++ {
				rec.Counts = append(rec.Counts, binary.LittleEndian.Uint64(buf[j*8:]))
			}
			left -= k
		}
		if len(p.Records) > 0 {
			prev := &p.Records[len(p.Records)-1]
			if !less(prev, &rec) {
				if prev.Key == rec.Key && prev.Checksum == rec.Checksum {
					return nil, fmt.Errorf("pgo: record %d: duplicate record %q checksum %s", i, rec.Key, rec.Checksum)
				}
				return nil, fmt.Errorf("pgo: record %d: %q checksum %s is out of order after %q checksum %s",
					i, rec.Key, rec.Checksum, prev.Key, prev.Checksum)
			}
		}
		p.Records = append(p.Records, rec)
	}
	if err := readVP(br, p, count, &buf); err != nil {
		return nil, err
	}
	return p, nil
}

func readVP(br *bufio.Reader, p *Profile, count uint64, buf *[4096]byte) error {
	first, err := br.ReadByte()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return fmt.Errorf("pgo: reading past the last record: %w", err)
	}
	if first != vpMagic[0] {
		return fmt.Errorf("pgo: bytes after the last of %d records", count)
	}
	var vpm [len(vpMagic) - 1]byte
	if _, err := io.ReadFull(br, vpm[:]); err != nil {
		return readErr("value-profile magic", err)
	}
	if string(vpm[:]) != vpMagic[1:] {
		return errors.New("pgo: bad value-profile magic")
	}
	var w4 [4]byte
	var w8 [8]byte
	if _, err := io.ReadFull(br, w4[:]); err != nil {
		return readErr("value-profile record count", err)
	}
	vpRecCount := binary.LittleEndian.Uint32(w4[:])
	if vpRecCount == 0 || uint64(vpRecCount) > count {
		return fmt.Errorf("pgo: value-profile record count %d out of 1..%d", vpRecCount, count)
	}
	var prevRec uint32
	for vi := uint32(0); vi < vpRecCount; vi++ {
		if _, err := io.ReadFull(br, w4[:]); err != nil {
			return readErr("value-profile record index", err)
		}
		recIdx := binary.LittleEndian.Uint32(w4[:])
		if uint64(recIdx) >= count || (vi > 0 && recIdx <= prevRec) {
			return fmt.Errorf("pgo: value-profile record index %d out of range or order", recIdx)
		}
		prevRec = recIdx
		if _, err := io.ReadFull(br, w4[:]); err != nil {
			return recErr(uint64(recIdx), "value-profile site count", err)
		}
		numSites := binary.LittleEndian.Uint32(w4[:])
		if numSites == 0 || numSites > MaxCount {
			return fmt.Errorf("pgo: record %d: value-profile site count %d out of 1..%d", recIdx, numSites, MaxCount)
		}
		sites := make([]VPSite, 0, min(int(numSites), 64))
		for si := uint32(0); si < numSites; si++ {
			if _, err := io.ReadFull(br, w4[:]); err != nil {
				return recErr(uint64(recIdx), "value-profile site", err)
			}
			siteID := binary.LittleEndian.Uint32(w4[:])
			if si > 0 && siteID <= sites[len(sites)-1].Site {
				return fmt.Errorf("pgo: record %d: value-profile site %d out of order or duplicated", recIdx, siteID)
			}
			if _, err := io.ReadFull(br, w8[:]); err != nil {
				return recErr(uint64(recIdx), "value-profile total", err)
			}
			total := binary.LittleEndian.Uint64(w8[:])
			if _, err := io.ReadFull(br, w4[:]); err != nil {
				return recErr(uint64(recIdx), "value-profile target count", err)
			}
			numTgts := binary.LittleEndian.Uint32(w4[:])
			if numTgts > MaxCount {
				return fmt.Errorf("pgo: record %d: value-profile target count %d exceeds %d", recIdx, numTgts, MaxCount)
			}
			// Read targets in bounded chunks so forged counts fail before allocation.
			tgts := make([]VPTarget, 0, min(int(numTgts), len(buf)/16))
			for left := int(numTgts); left > 0; {
				k := min(left, len(buf)/16)
				if _, err := io.ReadFull(br, buf[:k*16]); err != nil {
					return recErr(uint64(recIdx), "value-profile targets", err)
				}
				for j := 0; j < k; j++ {
					guid := binary.LittleEndian.Uint64(buf[j*16:])
					cnt := binary.LittleEndian.Uint64(buf[j*16+8:])
					if len(tgts) > 0 && guid <= tgts[len(tgts)-1].GUID {
						return fmt.Errorf("pgo: record %d: value-profile target GUID %d out of order or duplicated", recIdx, guid)
					}
					tgts = append(tgts, VPTarget{GUID: guid, Count: cnt})
				}
				left -= k
			}
			sites = append(sites, VPSite{Site: siteID, Total: total, Targets: tgts})
		}
		p.Records[recIdx].VP = sites
	}
	if _, err := br.ReadByte(); err == nil {
		return errors.New("pgo: trailing bytes after value-profile section")
	} else if err != io.EOF {
		return fmt.Errorf("pgo: reading past value-profile section: %w", err)
	}
	return nil
}

func readErr(what string, err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return fmt.Errorf("pgo: truncated profile: missing %s", what)
	}
	return fmt.Errorf("pgo: reading %s: %w", what, err)
}

func recErr(i uint64, what string, err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return fmt.Errorf("pgo: truncated profile: record %d: missing %s", i, what)
	}
	return fmt.Errorf("pgo: record %d: reading %s: %w", i, what, err)
}

// Check reports whether p is canonical: records sorted by (Key, Checksum) and
// unique, at most MaxCount of them, each key UTF-8 and at most MaxKeyLen
// bytes, each counter count at most MaxCount. Exactly the canonical profiles
// are the ones Write accepts and Read returns.
func (p *Profile) Check() error {
	recs := p.records()
	if uint64(len(recs)) > MaxCount {
		return fmt.Errorf("pgo: %d records is over the limit %d", len(recs), MaxCount)
	}
	for i := range recs {
		r := &recs[i]
		if len(r.Key) > MaxKeyLen {
			return fmt.Errorf("pgo: record %d: key length %d is over the limit %d", i, len(r.Key), MaxKeyLen)
		}
		if !utf8.ValidString(r.Key) {
			return fmt.Errorf("pgo: record %d: key is not UTF-8", i)
		}
		if len(r.Counts) > MaxCount {
			return fmt.Errorf("pgo: record %d (%q): counter count %d is over the limit %d", i, r.Key, len(r.Counts), MaxCount)
		}
		if i > 0 && !less(&recs[i-1], r) {
			return fmt.Errorf("pgo: record %d: %q checksum %s is out of order or duplicated", i, r.Key, r.Checksum)
		}
		if len(r.VP) > MaxCount {
			return fmt.Errorf("pgo: record %d (%q): value-profile site count %d is over the limit %d", i, r.Key, len(r.VP), MaxCount)
		}
		for si := range r.VP {
			s := &r.VP[si]
			if si > 0 && s.Site <= r.VP[si-1].Site {
				return fmt.Errorf("pgo: record %d (%q): value-profile site %d is out of order or duplicated", i, r.Key, s.Site)
			}
			if len(s.Targets) > MaxCount {
				return fmt.Errorf("pgo: record %d (%q): value-profile target count %d is over the limit %d", i, r.Key, len(s.Targets), MaxCount)
			}
			for ti := range s.Targets {
				if ti > 0 && s.Targets[ti].GUID <= s.Targets[ti-1].GUID {
					return fmt.Errorf("pgo: record %d (%q): value-profile target GUID %d is out of order or duplicated", i, r.Key, s.Targets[ti].GUID)
				}
			}
		}
	}
	return nil
}

// encode appends p's records in their order in the file layout. On a canonical
// profile the result is the canonical bytes. When no record carries VP data,
// the output stays byte-for-byte identical to the v1 base layout.
func (p *Profile) encode(b []byte) []byte {
	b = append(b, Magic...)
	recs := p.records()
	b = binary.LittleEndian.AppendUint64(b, uint64(len(recs)))
	vpRecCount := uint32(0)
	for i := range recs {
		r := &recs[i]
		b = binary.LittleEndian.AppendUint32(b, uint32(len(r.Key)))
		b = append(b, r.Key...)
		b = append(b, r.Checksum[:]...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(r.Counts)))
		for _, c := range r.Counts {
			b = binary.LittleEndian.AppendUint64(b, c)
		}
		if len(r.VP) > 0 {
			vpRecCount++
		}
	}
	if vpRecCount == 0 {
		return b
	}
	b = append(b, vpMagic...)
	b = binary.LittleEndian.AppendUint32(b, vpRecCount)
	for i := range recs {
		r := &recs[i]
		if len(r.VP) == 0 {
			continue
		}
		b = binary.LittleEndian.AppendUint32(b, uint32(i))
		b = binary.LittleEndian.AppendUint32(b, uint32(len(r.VP)))
		for si := range r.VP {
			s := &r.VP[si]
			b = binary.LittleEndian.AppendUint32(b, s.Site)
			b = binary.LittleEndian.AppendUint64(b, s.Total)
			b = binary.LittleEndian.AppendUint32(b, uint32(len(s.Targets)))
			for _, t := range s.Targets {
				b = binary.LittleEndian.AppendUint64(b, t.GUID)
				b = binary.LittleEndian.AppendUint64(b, t.Count)
			}
		}
	}
	return b
}

// size is the encoded length of p.
func (p *Profile) size() int {
	n := len(Magic) + 8
	hasVP := false
	for _, r := range p.records() {
		n += 4 + len(r.Key) + 16 + 4 + 8*len(r.Counts)
		if len(r.VP) > 0 {
			if !hasVP {
				n += len(vpMagic) + 4
				hasVP = true
			}
			n += 8
			for _, s := range r.VP {
				n += 16 + 16*len(s.Targets)
			}
		}
	}
	return n
}

// Bytes returns p's canonical bytes, or the error of Check.
func (p *Profile) Bytes() ([]byte, error) {
	if err := p.Check(); err != nil {
		return nil, err
	}
	return p.encode(make([]byte, 0, p.size())), nil
}

// Write writes p's canonical bytes: equal profiles give equal bytes, and
// Read of the bytes returns an equal profile. A profile that is not canonical
// (see Check) is an error and nothing is written.
func (p *Profile) Write(w io.Writer) error {
	b, err := p.Bytes()
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// Hash is SHA-256, in the source.Hasher domain HashDomain ("mk.pgo.v1"), of
// one Bytes write of p's canonical bytes. It is the profile's part of every
// release object-pack key. On a profile that is not canonical it hashes the
// records in their given order, so it is still deterministic and never
// panics.
func (p *Profile) Hash() source.Hash {
	return source.HashBytes(HashDomain, p.encode(make([]byte, 0, p.size())))
}

// Lookup returns the counts recorded for key with exactly this checksum and
// exactly n counters (n is codegen's counter count for the function).
// A record with the same key and another checksum, or with len(Counts) != n,
// is stale: Lookup returns false and the caller lists the function in
// Report.Stale. The returned slice has length and capacity n, so no caller
// indexes counts past n; it aliases the profile and must not be modified.
// p must be canonical (sorted), as Read and Merge return it.
func (p *Profile) Lookup(key string, sum source.Hash128, n int) ([]uint64, bool) {
	recs := p.records()
	i := sort.Search(len(recs), func(i int) bool { return cmpKey(&recs[i], key, sum) >= 0 })
	if i == len(recs) || cmpKey(&recs[i], key, sum) != 0 {
		return nil, false
	}
	c := recs[i].Counts
	if n < 0 || len(c) != n {
		return nil, false
	}
	return c[:n:n], true
}

// HasKey reports whether p holds a record for key under any checksum. With
// Lookup it tells a stale function (key present, Lookup false) from one the
// profile never saw (key absent), so codegen lists only the first in
// Report.Stale. p must be canonical, as for Lookup.
func (p *Profile) HasKey(key string) bool {
	recs := p.records()
	i := sort.Search(len(recs), func(i int) bool { return recs[i].Key >= key })
	return i < len(recs) && recs[i].Key == key
}

// LookupVP returns the indirect-call value-profile sites recorded for key with
// exactly this checksum, or (nil, false) when absent or empty. The returned
// slice aliases the profile and must not be modified. p must be canonical.
func (p *Profile) LookupVP(key string, sum source.Hash128) ([]VPSite, bool) {
	recs := p.records()
	i := sort.Search(len(recs), func(i int) bool { return cmpKey(&recs[i], key, sum) >= 0 })
	if i == len(recs) || cmpKey(&recs[i], key, sum) != 0 || len(recs[i].VP) == 0 {
		return nil, false
	}
	return recs[i].VP, true
}

// Equal reports whether p and q hold the same records in the same order.
func (p *Profile) Equal(q *Profile) bool {
	pr, qr := p.records(), q.records()
	if len(pr) != len(qr) {
		return false
	}
	for i := range pr {
		a, b := &pr[i], &qr[i]
		if a.Key != b.Key || a.Checksum != b.Checksum || !slices.Equal(a.Counts, b.Counts) || !vpEqual(a.VP, b.VP) {
			return false
		}
	}
	return true
}

func vpEqual(a, b []VPSite) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Site != b[i].Site || a[i].Total != b[i].Total || !slices.Equal(a[i].Targets, b[i].Targets) {
			return false
		}
	}
	return true
}
