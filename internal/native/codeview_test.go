// Why: a wrapped symbol record length makes the rest of the subsection unreadable.
// What: TestCodeView_ProcedureNameRecordLength.
// How: encode procedure names near and over the limit and inspect the
// record's length, spelling, and following end marker.

package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCodeView_ProcedureNameRecordLength(t *testing.T) {
	t.Parallel()
	const recordSize = 65536
	const nameOffset = 4 + 35 // record header and fixed procedure fields
	const maxName = recordSize - nameOffset - 1
	const keep = maxName - (1 + 2*sha256.Size)
	prefix := strings.Repeat("a", 69999)
	runeName := strings.Repeat("a", keep-1) + "界" + strings.Repeat("a", 5000)
	for _, tc := range []struct {
		label, name string
		keep        int // negative means the full name fits
	}{
		{"70000 bytes", prefix + "a", keep},
		{"different last byte", prefix + "b", keep},
		{"rune crosses the cut", runeName, keep - 1},
		{"one byte under the limit", strings.Repeat("a", maxName-1), -1},
	} {
		t.Run(tc.label, func(t *testing.T) {
			data, _ := cvFuncSection(cvFunc{fn: &FuncSym{Lines: &FuncLines{Name: tc.name}}}, 0)
			n := int(binary.LittleEndian.Uint32(data[8:12]))
			syms := data[12 : 12+n]
			proc, end := syms[:n-4], syms[n-4:]
			if got := int(binary.LittleEndian.Uint16(proc[:2])) + 2; got != len(proc) || got != recordSize {
				t.Errorf("record length field covers %d bytes, wrote %d, want %d", got, len(proc), recordSize)
			}
			if want := []byte{2, 0, cvSEnd, 0}; !bytes.Equal(end, want) {
				t.Errorf("end record = %x, want %x", end, want)
			}
			name, pad, ok := bytes.Cut(proc[nameOffset:], []byte{0})
			if !ok || !utf8.Valid(name) || len(pad) > 3 || len(bytes.Trim(pad, "\x00")) != 0 {
				t.Fatalf("invalid name or padding before the end record")
			}
			want := tc.name
			if tc.keep >= 0 {
				want = tc.name[:tc.keep] + fmt.Sprintf("#%x", sha256.Sum256([]byte(tc.name)))
			}
			if string(name) != want {
				t.Errorf("name has %d bytes and ends in %q, want %d bytes ending in %q",
					len(name), name[max(0, len(name)-65):], len(want), want[max(0, len(want)-65):])
			}
		})
	}
}
