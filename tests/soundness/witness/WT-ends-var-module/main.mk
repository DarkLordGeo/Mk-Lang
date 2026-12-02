// verdict: reject E1102
// note: WT-ends-var-rebind across modules: the exported Wrap of module wrap, not listed in unsafe_modules, declares ends o on a var parameter; main relies on that ends to let y end while a holds it. E1102 at Wrap's signature in wrap
import holds
import wrap

Get(c: bool): int {
    var a := holds.Empty()
    var b := holds.Empty()
    if c {
        y: i32 = 7
        a.Hold(&y)
        wrap.Wrap(mut a, mut b)
    }
    return a.Read()
}
