// verdict: reject E0608
// note: a module-private function whose flows are inferred, declared in one file of module m and used as an array element in another (m/run.mk). The element type declares no flow, so a call through fs[0] holds no loan on y; Second returns b, so keep would hold y past its scope
import m

export Main(sys: &System): int {
    return int(m.Run(true))
}
