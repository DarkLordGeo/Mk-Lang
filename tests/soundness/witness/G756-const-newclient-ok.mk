// verdict: ok
// note: a precision witness for the const value rule: http.DefaultClientLimits holds `proxy: ?&url.Url`. Its evaluated value is none there and every other reference field is empty or none, so it reaches no memory that takes stores, and returning a Client made from it under the automatic `from h` is accepted. url.Url is a read-only `view struct`, so a reference to one takes no store by its type either, and the const's type alone gives the same verdict: mutant M-D756-constvalue-precision, which judges the const by its type, accepts it too. G756-const-mutexref-ok and G756-const-mutexref-order-ok, whose const holds `?&Mutex[?&i32]`, are the row's witnesses
import std.http

NewClient(h: &Heap): http.Client {
    return http.Client.New(h, http.DefaultClientLimits)
}
