// Why: the register cache may skip a frame load only when the register it
// reuses provably holds the exact bits that load would give; each rule that
// keeps it so (stale after any other emission or a bound label, width and
// extension, a local stored from another register, scratch stores that keep
// facts, an address load that overwrites a register) needs its own check.
//
// What: TestRegCacheRules, a table of load/store sequences on a hand-built
// fnEmit and the exact bytes each must emit.
//
// How: each case runs steps against a fresh fnEmit and its expected
// instructions against a plain x64Asm, then compares the two buffers.

package native

import (
	"bytes"
	"testing"

	"mk/internal/mir"
	"mk/internal/types"
)

// rcFixture is a fnEmit over one body with locals i64 x, i64 y, u8 b, u8 c,
// i16 h, f64 f and f32 g, each in its own 16-byte slot.
type rcFixture struct {
	fe                  *fnEmit
	x, y, b, c, h, f, g mir.LocalID
}

func newRCFixture(t *testing.T) *rcFixture {
	t.Helper()
	e := newTestEnv()
	id := e.fn("RcRules", nil, types.Void, 0)
	fb := e.body(id)
	r := &rcFixture{}
	r.x, r.y = fb.local(types.I64), fb.local(types.I64)
	r.b, r.c = fb.local(types.U8), fb.local(types.U8)
	r.h = fb.local(types.I16)
	r.f, r.g = fb.local(types.F64), fb.local(types.F32)
	fb.ret(fb.at(1, 1))
	u := unitOf(e, []*mir.Body{fb.b})
	pe := newPackEmit(u, 0, e, Config{Target: types.X86_64Windows, Profile: types.Dev})
	fe := &fnEmit{pe: pe, f: &u.Funcs[0], b: fb.b, a: newX64Asm(), locals: make([]localSlot, len(fb.b.Locals))}
	cur := int32(16)
	for i := range fb.b.Locals {
		tt := fb.b.Locals[i].Type
		sz, al := pe.sizeAlign(tt)
		if sz == 0 {
			fe.locals[i] = localSlot{size: 0, align: max(al, 1), t: tt}
			continue
		}
		cur += 16
		fe.locals[i] = localSlot{off: cur, size: sz, align: al, t: tt}
	}
	fe.localsEnd = cur + 16
	r.fe = fe
	return r
}

func (r *rcFixture) off(l mir.LocalID) int32 { return -r.fe.locals[l].off }

func TestRegCacheRules(t *testing.T) {
	cases := []struct {
		name string
		run  func(r *rcFixture)
		want func(r *rcFixture, a *x64Asm)
	}{
		{"store then load same register emits only the store",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) { a.movStore(8, RBP, r.off(r.x), RAX) }},
		{"store then load another register copies",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.loadLocalGP(r.x, RCX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movRR(RCX, RAX)
			}},
		{"narrow store of unknown upper bits zero-extends once on reuse",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.b, 1, RAX, false)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(1, RBP, r.off(r.b), RAX)
				a.extZ(8, RAX, RAX)
			}},
		{"narrow store of a zero-extended value reuses as is",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.b, 1, RAX, true)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
			},
			func(r *rcFixture, a *x64Asm) { a.movStore(1, RBP, r.off(r.b), RAX) }},
		{"a loaded narrow value stays zero-extended through a copy",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.b, RAX, 1, false)
				r.fe.storeLocalGP(r.c, 1, RAX, false)
				r.fe.loadLocalGP(r.c, RAX, 1, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movLoad(1, RAX, RBP, r.off(r.b))
				a.movStore(1, RBP, r.off(r.c), RAX)
			}},
		{"an 8-byte value does not make a narrow copy zero-extended",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.storeLocalGP(r.b, 1, RAX, false)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movLoad(8, RAX, RBP, r.off(r.x))
				a.movStore(1, RBP, r.off(r.b), RAX)
				a.extZ(8, RAX, RAX)
			}},
		{"zero-extending a register forgets the wider local it held",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.storeLocalGP(r.b, 1, RAX, false)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movLoad(8, RAX, RBP, r.off(r.x))
				a.movStore(1, RBP, r.off(r.b), RAX)
				a.extZ(8, RAX, RAX)
				a.movLoad(8, RAX, RBP, r.off(r.x))
			}},
		{"sign-extending reuse of a narrow value",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.h, 2, RAX, true)
				r.fe.loadLocalGP(r.h, RDX, 2, true)
				r.fe.loadLocalGP(r.h, RCX, 2, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(2, RBP, r.off(r.h), RAX)
				a.extS(16, RDX, RAX)
				a.movRR(RCX, RAX)
			}},
		{"sign-extending reuse of an 8-byte value copies",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.loadLocalGP(r.x, R10, 8, true)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movRR(R10, RAX)
			}},
		{"a sign-extended register is not a zero-extended one",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.h, RAX, 2, true)
				r.fe.loadLocalGP(r.h, RAX, 2, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movsxLoad(2, RAX, RBP, r.off(r.h))
				a.extZ(16, RAX, RAX)
			}},
		{"any other emitted instruction makes the cache stale",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.a.nop()
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.nop()
				a.movLoad(8, RAX, RBP, r.off(r.x))
			}},
		{"a bound label makes the cache stale",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.a.bind(r.fe.a.newLabel())
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movLoad(8, RAX, RBP, r.off(r.x))
			}},
		{"a call makes the cache stale",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.a.callSym("f")
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movLoad(8, RAX, RBP, r.off(r.x))
				a.callSym("f")
				a.movLoad(8, RAX, RBP, r.off(r.x))
			}},
		{"a store from another register moves the local's fact",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.storeLocalGP(r.y, 8, RAX, false)
				r.fe.storeLocalGP(r.x, 8, RCX, false)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.loadLocalGP(r.y, RDX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movStore(8, RBP, r.off(r.y), RAX)
				a.movStore(8, RBP, r.off(r.x), RCX)
				a.movRR(RAX, RCX)
				a.movLoad(8, RDX, RBP, r.off(r.y))
			}},
		{"loading another local into a register forgets the old one",
			func(r *rcFixture) {
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.loadLocalGP(r.y, RAX, 8, false)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.loadLocalGP(r.y, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movLoad(8, RAX, RBP, r.off(r.x))
				a.movLoad(8, RAX, RBP, r.off(r.y))
				a.movLoad(8, RAX, RBP, r.off(r.x))
				a.movLoad(8, RAX, RBP, r.off(r.y))
			}},
		{"a scratch store keeps the facts",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				d := -r.fe.localsEnd - 8
				if !r.fe.tempDisp(d, 8) || r.fe.tempDisp(r.off(r.x), 8) || r.fe.tempDisp(-r.fe.localsEnd-4, 8) {
					panic("tempDisp")
				}
				r.fe.storeTempGP(8, d, RAX)
				r.fe.storeTempXMM(true, d, XMM1)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movStore(8, RBP, -r.fe.localsEnd-8, RAX)
				a.movXMMStore(true, RBP, -r.fe.localsEnd-8, XMM1)
			}},
		{"an address load overwrites the register's facts",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.leaLocal(RAX, r.y)
				r.fe.loadLocalGP(r.x, RCX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.lea(RAX, RBP, r.off(r.y))
				a.movLoad(8, RCX, RBP, r.off(r.x))
			}},
		{"a store wider than the local records nothing",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.b, 8, RAX, false)
				r.fe.loadLocalGP(r.b, RAX, 1, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.b), RAX)
				a.movLoad(1, RAX, RBP, r.off(r.b))
			}},
		{"a load narrower than the local records nothing",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.loadLocalGP(r.x, RCX, 4, false)
				r.fe.loadLocalGP(r.x, RCX, 8, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movLoad(4, RCX, RBP, r.off(r.x))
				a.movRR(RCX, RAX)
			}},
		{"float store then load of the same register emits only the store",
			func(r *rcFixture) {
				r.fe.storeLocalXMM(r.f, true, XMM0)
				r.fe.loadLocalXMM(r.f, XMM0, true)
				r.fe.storeLocalXMM(r.g, false, XMM0)
				r.fe.loadLocalXMM(r.g, XMM0, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movXMMStore(true, RBP, r.off(r.f), XMM0)
				a.movXMMStore(false, RBP, r.off(r.g), XMM0)
			}},
		{"a float in another register is reloaded",
			func(r *rcFixture) {
				r.fe.storeLocalXMM(r.f, true, XMM0)
				r.fe.loadLocalXMM(r.f, XMM1, true)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movXMMStore(true, RBP, r.off(r.f), XMM0)
				a.movXMMLoad(true, XMM1, RBP, r.off(r.f))
			}},
		{"a float load of the wrong width records nothing",
			func(r *rcFixture) {
				r.fe.storeLocalXMM(r.g, true, XMM0)
				r.fe.loadLocalXMM(r.g, XMM0, false)
				r.fe.loadLocalXMM(r.f, XMM0, false)
				r.fe.loadLocalXMM(r.f, XMM0, false)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movXMMStore(true, RBP, r.off(r.g), XMM0)
				a.movXMMLoad(false, XMM0, RBP, r.off(r.g))
				a.movXMMLoad(false, XMM0, RBP, r.off(r.f))
				a.movXMMLoad(false, XMM0, RBP, r.off(r.f))
			}},
		{"a GP fact and a float fact of different locals stay apart",
			func(r *rcFixture) {
				r.fe.storeLocalGP(r.x, 8, RAX, false)
				r.fe.storeLocalXMM(r.f, true, XMM0)
				r.fe.loadLocalGP(r.x, RAX, 8, false)
				r.fe.loadLocalXMM(r.f, XMM0, true)
				r.fe.loadLocalGP(r.y, RAX, 8, false)
				r.fe.loadLocalXMM(r.f, XMM0, true)
			},
			func(r *rcFixture, a *x64Asm) {
				a.movStore(8, RBP, r.off(r.x), RAX)
				a.movXMMStore(true, RBP, r.off(r.f), XMM0)
				a.movLoad(8, RAX, RBP, r.off(r.y))
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRCFixture(t)
			tc.run(r)
			want := newX64Asm()
			tc.want(r, want)
			got, _ := r.fe.a.bytes()
			exp, _ := want.bytes()
			if !bytes.Equal(got, exp) {
				t.Errorf("emitted % x\nwant    % x", got, exp)
			}
		})
	}
}

// TestRegCacheTrackedPlaces pins which places the cache tracks: whole
// scalar locals with a slot, never a projection, an aggregate or a
// zero-sized local.
func TestRegCacheTrackedPlaces(t *testing.T) {
	e := newTestEnv()
	pt := e.structT("RcPair", types.I64, types.I64)
	id := e.fn("RcPlaces", nil, types.Void, 0)
	fb := e.body(id)
	x := fb.local(types.I64)
	s := fb.local(pt)
	v := fb.local(types.Void)
	fb.ret(fb.at(1, 1))
	u := unitOf(e, []*mir.Body{fb.b})
	pe := newPackEmit(u, 0, e, Config{Target: types.X86_64Linux, Profile: types.Dev})
	fe := &fnEmit{pe: pe, b: fb.b, a: newX64Asm(), locals: make([]localSlot, len(fb.b.Locals))}
	fe.locals[x] = localSlot{off: 16, size: 8, align: 8, t: types.I64}
	fe.locals[s] = localSlot{off: 32, size: 16, align: 8, t: pt}
	fe.locals[v] = localSlot{off: 0, size: 0, align: 1, t: types.Void}
	for _, tc := range []struct {
		name string
		p    mir.Place
		want bool
	}{
		{"scalar local", place(x), true},
		{"aggregate local", place(s), false},
		{"field of an aggregate", fb.b.Place(s, mir.Projection{Kind: mir.ProjField, A: 0, Type: types.I64}), false},
		{"zero-sized local", place(v), false},
	} {
		if _, got := fe.cacheLocal(tc.p); got != tc.want {
			t.Errorf("%s: tracked %v, want %v", tc.name, got, tc.want)
		}
	}
}
