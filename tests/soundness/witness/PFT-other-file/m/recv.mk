// RecvInto stores what it receives on ch into *out; it is private to m and its flows are inferred.
RecvInto(ch: &Chan[&i32], io: Io, out: mut &i32) {
    v := ch.Recv(io) else {
        return
    }
    *out = v
}
