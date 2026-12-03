// verdict: ok
// note: a precision witness for the const value rule: a body that takes `&http.DefaultClientLimits` before it returns a Client made from a copy of it. The static node of a const is made once per body, at its first sight, and the const is judged on its value either way, so the program is accepted. url.Url is a read-only `view struct`, so a reference to one takes no store by its type either, and the const's type alone gives the same verdict: mutant M-D756-constvalue-precision, which judges the const by its type, accepts it too. G756-const-mutexref-ok and G756-const-mutexref-order-ok, whose const holds `?&Mutex[?&i32]`, are the row's witnesses
import std.http

F(h: &Heap): http.Client {
    p := &http.DefaultClientLimits
    _ = p
    return http.Client.New(h, http.DefaultClientLimits)
}
