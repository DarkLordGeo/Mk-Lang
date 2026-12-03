// Why: link symbols must stay bounded without shortening instance identities.
// What: tests of impl symbol limits, digests, UTF-8, and short spellings.
// How: construct impl owners with exact key lengths and compare their
// methods' linkage and identity spellings.

package mono

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"mk/internal/types"
)

func addImplKeyMethod(w *world, key types.Key) *types.Item {
	owner := w.items.AddItem(&types.Item{Module: w.mod, Kind: types.KindImpl, Key: key})
	method := &types.Item{Module: w.mod, Kind: types.KindFunc, Key: types.ImplMemberKey(key, "Score"), Owner: owner}
	w.items.AddItem(method)
	return method
}

func TestItemSymbolKey_ImplOwnerLimit(t *testing.T) {
	t.Parallel()
	const head, tail = "m.Visit[", "] for m.Box)"
	empty := types.ImplKey("m", head+"]", "m.Box").String()
	for _, size := range []int{200, 201} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			impl := types.ImplKey("m", head+strings.Repeat("0", size-len(empty))+"]", "m.Box")
			if len(impl.String()) != size {
				t.Fatalf("impl key is %d bytes, want %d", len(impl.String()), size)
			}
			w := newWorld()
			method := addImplKeyMethod(w, impl)
			want := method.Key.String()
			if size == 201 {
				want = "m#impl(" + head + fmt.Sprintf("@%x", sha256.Sum256([]byte(impl.String()))) + tail + ":Score"
			}
			if got := itemSymbolKey(w.items, method); got != want {
				t.Errorf("itemSymbolKey = %q, want %q", got, want)
			}
			args := []types.GenericArg{types.TypeArg(types.Int)}
			key := keyOf(w, method.ID, args)
			argHash := w.h.GenericArgs(args)
			if key.Text != method.Key.String()+"@"+hex.EncodeToString(argHash[:16]) {
				t.Error("generic instance identity does not retain the full method key")
			}
			if got := nameOf(w, method.ID, args); got != method.Key.String()+"[int]" {
				t.Errorf("nameOf = %q, want full method key and its arguments", got)
			}
		})
	}
}

func TestShortImplSymbolKey_Layouts(t *testing.T) {
	t.Parallel()
	const head, tail = "m#impl(m.Visit[", "] for m.Box)"
	const cut = 200 - 65 // one '@' and 64 hex digits
	longArg := strings.Repeat("0", 200)
	longTail := "] for m." + strings.Repeat("B", 200) + ")"
	runePrefix := head + strings.Repeat("0", cut-len(head)-1)
	for _, tc := range []struct {
		name, key, before, after string
	}{
		{"head and tail fit", head + longArg + tail, head, tail},
		{"long receiver", head + longArg + longTail, (head + longArg)[:cut], ""},
		{"rune straddles cut", runePrefix + "界" + longTail, runePrefix, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.before + fmt.Sprintf("@%x", sha256.Sum256([]byte(tc.key))) + tc.after
			got := shortImplSymbolKey(tc.key)
			if got != want || len(got) > 200 || !utf8.ValidString(got) {
				t.Errorf("shortImplSymbolKey = %q (%d bytes), want %q", got, len(got), want)
			}
		})
	}
}

func TestShortImplSymbolKey_DigestsLastByte(t *testing.T) {
	t.Parallel()
	// A well-formed key ends in ')'. Vary its final byte here to check
	// that the digest covers the entire input, including that byte.
	prefix := "m#impl(m.Visit[" + strings.Repeat("0", 200) + "] for m.Box"
	a, b := prefix+")", prefix+"!"
	if gotA, gotB := shortImplSymbolKey(a), shortImplSymbolKey(b); gotA == gotB {
		t.Fatalf("keys differing at the last byte both linked as %q", gotA)
	}
	// Use a long head so the last byte cannot be distinguished by the
	// readable suffix either.
	prefix = "m#impl(m." + strings.Repeat("V", 200) + "[0] for m.Box"
	a, b = prefix+")", prefix+"!"
	if gotA, gotB := shortImplSymbolKey(a), shortImplSymbolKey(b); gotA == gotB {
		t.Fatalf("keys differing beyond the prefix both linked as %q", gotA)
	}
}

func TestSymbolOf_ShortImplBaseSpelling(t *testing.T) {
	t.Parallel()
	w := newWorld()
	method := addImplKeyMethod(w, types.ImplKey("m", "m.Visit[m.Tag[$0, 0x10]]", "m.Box"))
	for _, args := range [][]types.GenericArg{nil, {types.TypeArg(types.Int)}} {
		key := keyOf(w, method.ID, args)
		want := "mk." + method.Key.String()
		if len(args) != 0 {
			want += "." + hex.EncodeToString(key.Hash[:8])
		}
		if got := symbolOf(w, method.ID, key, args); got != want {
			t.Errorf("symbolOf = %q, want %q", got, want)
		}
	}
}
