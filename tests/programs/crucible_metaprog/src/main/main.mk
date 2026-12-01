// Entry point comparing compile-time (eval) checksum with runtime execution checksum.

import src.parity

const ConstChecksum: u64 = parity.RunSuite(EvalArena()) fuel 30_000_000

export Main(sys: &System) {
    rt_cs := parity.RunSuite(sys.arena)
    if ConstChecksum != rt_cs {
        sys.Print("PARITY MISMATCH const={c:016x} runtime={r:016x}\n", (c: ConstChecksum, r: rt_cs)) else {}
        Panic("crucible_metaprog: ConstChecksum != RuntimeChecksum")
    }
    sys.Print("CHECKSUM={cs:016x}\n", (cs: rt_cs)).Must()
}
