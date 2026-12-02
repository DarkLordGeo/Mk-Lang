// Why: a COFF symbol names its section by a signed 16-bit number, so a pack
// whose object would hold more than 32,767 sections cannot be written as a
// plain COFF object; the direct backend must fall back to LLVM rather than
// write wrapped section numbers.
//
// What: TestNativeCOFFSectionLimit.
//
// How: emits packs of trivial functions (each takes its .text, .mkfn$M,
// .pdata and .debug$S sections) just under and over the limit; the one
// under must be an object whose every symbol names a section that exists,
// the one over must fall back naming the section count.

package native

import (
	"bytes"
	"debug/pe"
	"strconv"
	"strings"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

func manyFuncsUnit(n int) (*testEnv, *Unit) {
	e := newTestEnv()
	bodies := make([]*mir.Body, n)
	for i := range bodies {
		f := e.body(e.fn("F"+strconv.Itoa(i), []types.TypeID{types.I64}, types.I64, 0))
		f.assign(place(0), use(mir.Copy(place(1))), f.at(uint32(i+1), 1))
		f.ret(f.at(uint32(i+1), 2))
		bodies[i] = f.b
	}
	return e, unitOf(e, bodies)
}

func TestNativeCOFFSectionLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		funcs    int
		fallback bool
	}{{7000, false}, {11000, true}} {
		t.Run(strconv.Itoa(tc.funcs), func(t *testing.T) {
			e, u := manyFuncsUnit(tc.funcs)
			res, err := EmitPack(u, 0, e, Config{Target: types.X86_64Windows, Profile: types.Dev})
			if err != nil {
				t.Fatalf("EmitPack: %v", err)
			}
			if res.FallbackReason != "" {
				if !tc.fallback || !strings.Contains(res.FallbackReason, "COFF sections") {
					t.Fatalf("FallbackReason %q", res.FallbackReason)
				}
				return
			}
			if tc.fallback {
				t.Errorf("%d functions: no fallback", tc.funcs)
			}
			f, err := pe.NewFile(bytes.NewReader(res.Object))
			if err != nil {
				t.Fatalf("pe.NewFile: %v", err)
			}
			bad := 0
			for i := 0; i < len(f.COFFSymbols); i++ {
				s := &f.COFFSymbols[i]
				if s.SectionNumber < -2 || int(s.SectionNumber) > len(f.Sections) {
					bad++
				}
				n, _ := s.FullName(f.StringTable)
				if strings.HasPrefix(n, "mk.main.F") && s.SectionNumber <= 0 {
					bad++
				}
				i += int(s.NumberOfAuxSymbols)
			}
			if bad > 0 {
				t.Errorf("%d symbols name no section of the %d", bad, len(f.Sections))
			}
		})
	}
}
