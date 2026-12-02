// Why: the insertion-ordered maps keep their entries in a raw array; the
// one unsafe step their algorithm needs, a field's address, lives here so
// indexmap.mk holds no unsafe block.
//
// What: IxKeyAt and IxValAt, the addresses of an entry's key and value.
//
// How: each takes the field's address with raw.Of and dereferences nothing;
// the callers read and write the field through mem_slots.mk's helpers, at
// positions they keep initialized.

import std.raw

// IxKeyAt is the address of the key of entry i of slots.
IxKeyAt[K, V](slots: *IxSlot[K, V], i: int): *K {
    unsafe "field addresses; nothing is dereferenced" {
        return raw.Of(&(*raw.Offset(slots, i)).key)
    }
}

// IxValAt is the address of the value of entry i of slots.
IxValAt[K, V](slots: *IxSlot[K, V], i: int): *V {
    unsafe "field addresses; nothing is dereferenced" {
        return raw.Of(&(*raw.Offset(slots, i)).value)
    }
}
