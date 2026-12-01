// Stage 4a generator turning specs.OpSpecs into a `: u8` payload Opcode enum.

import src.specs

export EmitOpcodes(g: mut Gen, ops: [16]specs.OpSpec) {
    var variants := g.Block()
    for op in &ops {
        vname := g.Ident(op.name)
        sh := op.shape
        if sh == 0 {
            tag := op.code
            variants.Add(quote {
                $vname = $tag
            })
        } else if sh == 1 {
            variants.Add(quote {
                $vname(dst: u8, imm: i32)
            })
        } else if sh == 2 {
            variants.Add(quote {
                $vname(dst: u8, src: u8)
            })
        } else if sh == 3 {
            variants.Add(quote {
                $vname(dst: u8, lhs: u8, rhs: u8)
            })
        } else if sh == 4 {
            variants.Add(quote {
                $vname(dst: u8, idx: u16)
            })
        } else if sh == 5 {
            variants.Add(quote {
                $vname(target: u16)
            })
        } else {
            variants.Add(quote {
                $vname(lhs: u8, rhs: u8, target: u16)
            })
        }
    }
    g.Emit(quote {
        export enum Opcode: u8 {
            $variants
        }
    })
}
