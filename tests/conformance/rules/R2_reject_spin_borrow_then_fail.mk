// verdict: reject E0411
// rule: R2
// note: a by-value atomic.Spin's shared borrow can take its value out, as a Mutex's can; Drain closes the Res it took and then fails, and the caller, which still owns the Spin with the Res in it, would close it again
import std.atomic

error Full

Drain(s: atomic.Spin[?Res], room: bool): Full!void {
    var g := s.Lock() // <- E0411
    old := Replace(g.Mut(), none)
    g.Unlock()
    if r := old {
        r.Close()
    }
    if !room {
        fail Full
    }
    if r := s.Into() {
        r.Close()
    }
}
