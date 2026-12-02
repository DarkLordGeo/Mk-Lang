// Why: MK_CACHE_VERIFY recomputes a hit and must replace an entry it finds
// stale, but a content-addressed Put keeps any entry that verifies, and some
// entries are written by packages whose keys the caller cannot name (a C
// import translation's entry key is internal/cimport's).
// What: Store.Replacing, the view whose Put replaces a stale entry, and the
// check Put makes of an existing entry (stands).
// How: the view shares the root and the options and counts what it writes
// on the Store it was made from (acct); its Put reads the existing entry and
// writes over it unless it holds the payload being put. A colliding key's
// entry is kept, and a write that cannot land is dropped and logged as any
// other, so the entry stays as it was.

package cache

import (
	"bytes"
	"time"

	"mk/internal/source"
)

// Replacing returns a view of s whose Put replaces a content-addressed
// entry that verifies for its key but holds another payload; s's Put keeps
// it. Every other method behaves as s's, and the bytes the view writes and
// the writes it drops count on s (MaybeGC's estimate, Dropped). The driver
// saves a recomputed result through it when MK_CACHE_VERIFY found the
// stored one stale.
func (s *Store) Replacing() *Store {
	return &Store{root: s.root, opts: s.opts, replace: true, base: s.acct()}
}

// acct is the Store whose put and dropped counts s's writes go to: the one
// a Replacing view was made from, else s.
func (s *Store) acct() *Store {
	if s.base != nil {
		return s.base
	}
	return s
}

// stands reports whether the entry at p makes a Put of payload under key
// unneeded, with the entry's mark when it is key's own: verifies' answer,
// except that for a Replacing view an entry of key stands only when it
// holds payload.
func (s *Store) stands(p string, kind Kind, key source.Hash, payload []byte) (time.Time, bool) {
	if !s.replace {
		return s.verifies(p, kind, key)
	}
	b, m, err := readFile(p)
	if err != nil {
		return time.Time{}, false
	}
	got, r := decodeFrame(b, kind, key)
	switch r {
	case frameOK:
		if bytes.Equal(got, payload) {
			return m, true
		}
	case frameOtherKey:
		return time.Time{}, true
	}
	return time.Time{}, false
}
