// Why: cover learns which std functions a case executed from the profiles
// of --pgo-gen builds, and tools/dogfood may not import internal/pgo, so it
// carries its own reader of the profile format.
//
// What: readProfile (a version-1 .mkprof file into Records), FuncID,
// funcOfItem (the function a library line declares) and funcsOfKey (the
// std functions a symbol may instrument).
//
// How: a record's key is its function's symbol and Counts[0] its entry
// count; funcsOfKey strips "mk.", a generic instance's hash and an impl's
// wrapper to reach the module, receiver and name. Merging stays mk profile
// merge's.

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	// profMagic opens every version-1 profile.
	profMagic = "MKPROF\x00\x01"
	// vpMagic opens the optional trailing indirect-call value-profile section.
	vpMagic = "MKVP\x00\x00\x00\x01"
	// maxProfCount bounds count-like fields of the format (2^24 each).
	maxProfCount = 1 << 24
)

// Record is the part of a profile record cover needs.
type Record struct {
	Key   string
	Entry uint64 // Counts[0]
}

// readProfile reads a .mkprof file's records, validating any optional trailing
// indirect-call value-profile section (MKVP).
func readProfile(b []byte) ([]Record, error) {
	if len(b) < 16 || string(b[:8]) != profMagic {
		return nil, errors.New("not a version-1 .mkprof (bad magic)")
	}
	n := binary.LittleEndian.Uint64(b[8:])
	b = b[16:]
	if n > maxProfCount {
		return nil, fmt.Errorf("record count %d over 2^24", n)
	}
	out := make([]Record, 0, n)
	for i := uint64(0); i < n; i++ {
		if len(b) < 4 {
			return nil, fmt.Errorf("record %d truncated", i)
		}
		kl := int(binary.LittleEndian.Uint32(b))
		if kl > 64<<10 || len(b) < 4+kl+16+4 {
			return nil, fmt.Errorf("record %d truncated or its key over 64 KiB", i)
		}
		key := string(b[4 : 4+kl])
		b = b[4+kl+16:]
		c := int(binary.LittleEndian.Uint32(b))
		b = b[4:]
		if c > maxProfCount || c > len(b)/8 {
			return nil, fmt.Errorf("record %d (%s): counts truncated", i, key)
		}
		var entry uint64
		if c > 0 {
			entry = binary.LittleEndian.Uint64(b)
		}
		b = b[8*c:]
		out = append(out, Record{Key: key, Entry: entry})
	}
	if len(b) != 0 {
		if err := skipVP(b, n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// skipVP validates and consumes the optional trailing indirect-call value-profile
// section written by std/rt after the counter records.
func skipVP(b []byte, n uint64) error {
	if b[0] != vpMagic[0] {
		return fmt.Errorf("%d bytes after the last record", len(b))
	}
	if len(b) < len(vpMagic) {
		return errors.New("truncated value-profile magic")
	}
	if string(b[:len(vpMagic)]) != vpMagic {
		return errors.New("bad value-profile magic")
	}
	b = b[len(vpMagic):]
	if len(b) < 4 {
		return errors.New("truncated value-profile record count")
	}
	vpRecCount := binary.LittleEndian.Uint32(b)
	b = b[4:]
	if vpRecCount == 0 || uint64(vpRecCount) > n {
		return fmt.Errorf("value-profile record count %d out of 1..%d", vpRecCount, n)
	}
	var prevRec uint32
	for vi := uint32(0); vi < vpRecCount; vi++ {
		if len(b) < 8 {
			return fmt.Errorf("value-profile record %d truncated", vi)
		}
		recIdx := binary.LittleEndian.Uint32(b)
		numSites := binary.LittleEndian.Uint32(b[4:])
		b = b[8:]
		if uint64(recIdx) >= n || (vi > 0 && recIdx <= prevRec) {
			return fmt.Errorf("value-profile record index %d out of range or order", recIdx)
		}
		prevRec = recIdx
		if numSites == 0 || numSites > maxProfCount {
			return fmt.Errorf("record %d: value-profile site count %d out of 1..%d", recIdx, numSites, maxProfCount)
		}
		var prevSite uint32
		for si := uint32(0); si < numSites; si++ {
			if len(b) < 16 {
				return fmt.Errorf("record %d: value-profile site %d truncated", recIdx, si)
			}
			siteID := binary.LittleEndian.Uint32(b)
			numTgts := binary.LittleEndian.Uint32(b[12:])
			b = b[16:]
			if si > 0 && siteID <= prevSite {
				return fmt.Errorf("record %d: value-profile site %d out of order or duplicated", recIdx, siteID)
			}
			prevSite = siteID
			if numTgts > maxProfCount || int(numTgts) > len(b)/16 {
				return fmt.Errorf("record %d: value-profile targets truncated or over %d", recIdx, maxProfCount)
			}
			var prevGUID uint64
			for ti := uint32(0); ti < numTgts; ti++ {
				guid := binary.LittleEndian.Uint64(b)
				b = b[16:]
				if ti > 0 && guid <= prevGUID {
					return fmt.Errorf("record %d: value-profile target GUID %d out of order or duplicated", recIdx, guid)
				}
				prevGUID = guid
			}
		}
	}
	if len(b) != 0 {
		return fmt.Errorf("%d bytes after value-profile section", len(b))
	}
	return nil
}

// FuncID names a std function as the library surface does: its module, its
// receiver type ("" for a module's free function) and its name.
type FuncID struct{ Mod, Recv, Name string }

func (f FuncID) String() string {
	if f.Recv == "" {
		return f.Mod + "." + f.Name
	}
	return f.Mod + "." + f.Recv + ":" + f.Name
}

// funcOfItem is the function a library line declares: module free
// functions (fs.Rename, math.Max) have no receiver; false for a line that
// declares no function.
func funcOfItem(it *Item) (FuncID, bool) {
	if !it.Executable() {
		return FuncID{}, false
	}
	recv, name := itemHead(it.Text)
	if recv == modShort(it.Mod) || (it.InSect != "" && recv == modShort(it.InSect)) {
		recv = ""
	}
	return FuncID{Mod: it.Mod, Recv: recv, Name: name}, true
}

// funcsOfKey reads a symbol (as the build writes it) as the std functions it
// may instrument: "mk.std.hash.Crc32", "mk.std.core.str:Trim",
// "mk.std.math.Max.<16 hex>" (a generic instance), and
// "mk.std.core#impl(std.core.Slice[$0] for std.core.List):ItemsMut.<hex>" (an
// impl method: the interface's and the type's). Symbols outside std, fn
// literals and tests give none.
func funcsOfKey(key string) []FuncID {
	k, ok := strings.CutPrefix(key, "mk.")
	if !ok || !strings.HasPrefix(k, "std.") {
		return nil
	}
	k = stripInstance(k)
	if mod, rest, ok := strings.Cut(k, "#impl("); ok {
		// The receiver is spelled by its constructor alone. The final
		// delimiters cannot be inside an interface argument.
		end := strings.LastIndex(rest, "):")
		if end < 0 || strings.ContainsAny(rest[end+2:], ".#:") {
			return nil
		}
		inner, name := rest[:end], rest[end+2:]
		sep := strings.LastIndex(inner, " for ")
		if sep < 0 {
			return nil
		}
		iface, _, _ := strings.Cut(inner[:sep], "[")
		typ := inner[sep+len(" for "):]
		var out []FuncID
		for _, t := range []string{iface, typ} {
			if i := strings.LastIndexByte(t, '.'); i >= 0 {
				out = append(out, FuncID{Mod: t[:i], Recv: t[i+1:], Name: name})
			} else {
				out = append(out, FuncID{Mod: mod, Recv: t, Name: name}) // int, str
			}
		}
		return out
	}
	if strings.Contains(k, "#") {
		return nil
	}
	if i := strings.LastIndexByte(k, ':'); i >= 0 {
		left, name := k[:i], k[i+1:]
		j := strings.LastIndexByte(left, '.')
		if j < 0 {
			return nil
		}
		return []FuncID{{Mod: left[:j], Recv: left[j+1:], Name: name}}
	}
	i := strings.LastIndexByte(k, '.')
	if i < 0 {
		return nil
	}
	return []FuncID{{Mod: k[:i], Name: k[i+1:]}}
}

// stripInstance drops a generic instance's ".<16 hex digits>" suffix.
func stripInstance(k string) string {
	i := strings.LastIndexByte(k, '.')
	if i < 0 || len(k)-i-1 != 16 {
		return k
	}
	for _, c := range k[i+1:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return k
		}
	}
	return k[:i]
}
