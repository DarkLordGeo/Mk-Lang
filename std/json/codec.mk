// Why: writing JSON encoders and decoders by hand for every struct is
// tedious and error-prone; `gen json.Codec(T)` writes them at compile time.
//
// What: Codec, the generator: for a struct or an enum T it emits
// `impl json.Json for T`, whose FormatJson writes T as compact JSON, and
// T.FromJson(a, v), which reads T back from a parsed Value.
//
// How: Codec walks T through the Gen API and emits quoted code. The emitted
// code calls only std.json's public names: Value's variants and accessors,
// Value's Format for strings, the Format of integers and floats, Mismatch
// and Error, so a codec adds no public helper to std.json. It writes them as
// json.X, literal names in its quotes, which resolve to this module's
// exported items (a module names itself by the last segment of its path);
// they come out pinned, so the user's module needs no import named json.
//
// Shapes:
// - a struct is an object of its exported fields, in declaration order, by
//   field name; FromJson ignores unknown members, takes the last of
//   duplicates, and fails with Mismatch on a missing field that is not ?T;
// - ?T is the value or null; FromJson takes a missing member or null as none;
// - str, bool, the integers (the signed ones and u8 to u32 through i64,
//   u64 and uint through u64, so every value written reads back), f32 and
//   f64 (a NaN or an infinity is written as null, which FromJson then
//   refuses), []T and List[T] as arrays, and any other struct or enum
//   through its own FormatJson and FromJson (its own gen line);
// - every field must be exported, since FromJson builds T from the JSON
//   alone; any other field, and a field of a type with no JSON form
//   (char, [N]T, references, json.Value itself), is E0903 at the field. A
//   struct or enum field whose type has no gen line of its own cannot be
//   told from the Gen API (Type.Methods answers only for interfaces), so
//   it is E0905 in the emitted code;
// - an enum is externally tagged, as serde's default: a variant with no
//   payload is the string "V", one with a payload {"V":{fields}}.
// Mismatch from FromJson carries offset -1: a Value keeps no offsets.

import std.codegen

/// Codec writes, for the struct or enum t, `impl json.Json for T`, whose
/// FormatJson writes T as compact JSON, and `T.FromJson(a, v)`, which reads
/// T back from a parsed Value. Use it as `gen json.Codec(T)`.
///
/// A struct is an object of its exported fields, in declaration order,
/// keyed by field name. FromJson ignores unknown members, takes the last of
/// duplicates, and fails with Mismatch on a missing field that is not ?T. A
/// ?T is the value or null, and a missing member reads as none. str, bool,
/// the integers, f32, f64, []T and List[T] have their JSON forms; a NaN or
/// an infinity is written as null, which FromJson then refuses. A field of
/// another struct or enum type uses that type's own FormatJson and
/// FromJson, so it needs its own gen line (E0905 in the emitted code
/// without one). An enum is tagged by variant name: a variant with no
/// payload is the string "V", one with a payload {"V":{fields}}.
///
/// E0903 at a field that is not exported or whose type has no JSON form
/// (char, [N]T, references, json.Value). Runs at compile time; the emitted
/// FromJson allocates in its arena, FormatJson nothing. FromJson copies
/// every string it reads into a, so its result borrows a alone (`from a`)
/// and the parsed Value may end before it.
export Codec(g: mut Gen, t: Type) {
    if t.Kind() == TypeKind.Struct {
        CodecStruct(g, t)
        return
    }
    if t.Kind() == TypeKind.Enum {
        CodecEnum(g, t)
        return
    }
    g.FailOn(t, "json.Codec: only a struct or an enum can have a codec")
}

// CodecStruct: FormatJson writes {"f":v,...}; FromJson reads the members
// into one ?F local per field in one pass, then builds T.
CodecStruct(g: mut Gen, t: Type) {
    fs := t.Fields()
    for f in fs {
        if !ValidateJsonField(g, f) {
            return
        }
    }
    var enc := g.Block()
    var any_omit := false
    for f in fs {
        flags := JsonFieldFlags(g.Arena(), f)
        if !flags.skip && flags.omit_none {
            any_omit = true
        }
    }
    if !any_omit {
        var n := 0
        for f in fs {
            flags := JsonFieldFlags(g.Arena(), f)
            if flags.skip {
                continue
            }
            head := if n > 0 { "," } else { "{" }
            place := quote { (&self.$(f.Name())) }
            e := Enc(g, f.Type(), place)
            enc.Add(quote {
                try w.Str($(g.Str(KeyText(&*g, head, FieldJsonKey(g.Arena(), f)))))
                $e
            })
            n += 1
        }
        close := if n == 0 { "{}" } else { "}" }
        enc.Add(quote {
            try w.Str($(g.Str(close)))
        })
    } else {
        comma := g.Fresh("comma")
        enc.Add(quote {
            try w.Str("{")
            var $comma := false
        })
        for f in fs {
            flags := JsonFieldFlags(g.Arena(), f)
            if flags.skip {
                continue
            }
            if flags.omit_none {
                x := g.Fresh("x")
                inner := Enc(g, f.Type().Elem(), x)
                enc.Add(quote {
                    match (&self.$(f.Name())) {
                        some($x) {
                            if $comma {
                                try w.Str(",")
                            }
                            $comma = true
                            try w.Str($(g.Str(KeyText(&*g, "", FieldJsonKey(g.Arena(), f)))))
                            $inner
                        }
                        none {}
                    }
                })
            } else {
                place := quote { (&self.$(f.Name())) }
                e := Enc(g, f.Type(), place)
                enc.Add(quote {
                    if $comma {
                        try w.Str(",")
                    }
                    $comma = true
                    try w.Str($(g.Str(KeyText(&*g, "", FieldJsonKey(g.Arena(), f)))))
                    $e
                })
            }
        }
        enc.Add(quote {
            try w.Str("}")
        })
    }
    src := quote { v }
    pf := F32Helper(g, fs)
    dec := DecFields(g, fs, src, t.Name(), pf)
    pub := if t.Exported() { quote { export } } else { quote {} } // export as T is
    g.Emit(quote {
        impl json.Json for $(t.Name()) {
            FormatJson(&self, w: mut Writer): WriteError!void {
                $enc
            }
        }

        $pub $(t.Name()).FromJson(a: &Arena, v: &json.Value): json.Error!$(t.Name()) from a {
            $dec
        }
    })
}

// CodecEnum: one match arm per variant each way.
CodecEnum(g: mut Gen, t: Type) {
    vs := t.Variants()
    if vs.Len() == 0 {
        g.FailOn(t, "json.Codec: an enum with no variants has no values to encode")
        return
    }
    var arms := g.Block()
    var units := g.Block()
    var tagged := g.Block()
    // Every variant's directives and fields are checked before anything is
    // emitted; the f32 helper is emitted once when some active field reads an f32.
    var any_f32 := false
    for v in vs {
        if !ValidateJsonVariant(g, v) {
            return
        }
        fs := v.Fields()
        for f in fs {
            if !ValidateJsonField(g, f) {
                return
            }
            flags := JsonFieldFlags(g.Arena(), f)
            if !flags.skip && HasF32(f.Type()) {
                any_f32 = true
            }
        }
    }
    pf := if any_f32 { EmitF32(g) } else { quote {} }
    for v in vs {
        fs := v.Fields()
        if fs.Len() == 0 {
            arms.Add(quote {
                .$(v.Name()) {
                    try w.Str($(g.Str(Quoted(&*g, VariantJsonKey(g.Arena(), v)))))
                }
            })
            units.Add(quote {
                $(g.Str(VariantJsonKey(g.Arena(), v))) {
                    return $(t.Name()).$(v.Name())
                }
            })
            continue
        }
        var any_omit := false
        var active := 0
        for f in fs {
            flags := JsonFieldFlags(g.Arena(), f)
            if !flags.skip {
                active += 1
                if flags.omit_none {
                    any_omit = true
                }
            }
        }
        var body := g.Block()
        var binds := quote {}
        if !any_omit {
            if active == 0 {
                for i in 0..fs.Len() {
                    if i > 0 {
                        binds = binds.Then(quote { , })
                    }
                    binds = binds.Then(quote { $(fs[i].Name()): _ })
                }
                body.Add(quote {
                    try w.Str($(g.Str(OpenTagKey(&*g, VariantJsonKey(g.Arena(), v)))))
                })
            } else {
                var n := 0
                for i in 0..fs.Len() {
                    f := fs[i]
                    if i > 0 {
                        binds = binds.Then(quote { , })
                    }
                    flags := JsonFieldFlags(g.Arena(), f)
                    if flags.skip {
                        binds = binds.Then(quote { $(f.Name()): _ })
                        continue
                    }
                    b := g.Fresh(f.Name())
                    binds = binds.Then(quote { $(f.Name()): $b })
                    e := Enc(g, f.Type(), b)
                    if n == 0 {
                        body.Add(quote {
                            try w.Str($(g.Str(TagKey(&*g, VariantJsonKey(g.Arena(), v), FieldJsonKey(g.Arena(), f)))))
                            $e
                        })
                    } else {
                        body.Add(quote {
                            try w.Str($(g.Str(KeyText(&*g, ",", FieldJsonKey(g.Arena(), f)))))
                            $e
                        })
                    }
                    n += 1
                }
            }
        } else {
            comma := g.Fresh("comma")
            body.Add(quote {
                try w.Str($(g.Str(OpenTagKey(&*g, VariantJsonKey(g.Arena(), v)))))
                var $comma := false
            })
            for i in 0..fs.Len() {
                f := fs[i]
                if i > 0 {
                    binds = binds.Then(quote { , })
                }
                flags := JsonFieldFlags(g.Arena(), f)
                if flags.skip {
                    binds = binds.Then(quote { $(f.Name()): _ })
                    continue
                }
                b := g.Fresh(f.Name())
                binds = binds.Then(quote { $(f.Name()): $b })
                if flags.omit_none {
                    x := g.Fresh("x")
                    inner := Enc(g, f.Type().Elem(), x)
                    body.Add(quote {
                        match $b {
                            some($x) {
                                if $comma {
                                    try w.Str(",")
                                }
                                $comma = true
                                try w.Str($(g.Str(KeyText(&*g, "", FieldJsonKey(g.Arena(), f)))))
                                $inner
                            }
                            none {}
                        }
                    })
                } else {
                    e := Enc(g, f.Type(), b)
                    body.Add(quote {
                        if $comma {
                            try w.Str(",")
                        }
                        $comma = true
                        try w.Str($(g.Str(KeyText(&*g, "", FieldJsonKey(g.Arena(), f)))))
                        $e
                    })
                }
            }
        }
        body.Add(quote {
            try w.Str("}}")
        })
        arms.Add(quote {
            .$(v.Name())($binds) {
                $body
            }
        })
        src := quote { (&p.value) }
        make := quote { $(t.Name()).$(v.Name()) }
        dec := DecFields(g, fs, src, make, pf)
        tagged.Add(quote {
            $(g.Str(VariantJsonKey(g.Arena(), v))) {
                $dec
            }
        })
    }
    pub := if t.Exported() { quote { export } } else { quote {} } // export as T is
    g.Emit(quote {
        impl json.Json for $(t.Name()) {
            FormatJson(&self, w: mut Writer): WriteError!void {
                match self {
                    $arms
                }
            }
        }

        $pub $(t.Name()).FromJson(a: &Arena, v: &json.Value): json.Error!$(t.Name()) from a {
            match v {
                .Text(s) {
                    match *s {
                        $units
                        _ {}
                    }
                }
                .Object(members) {
                    ms := members.Items()
                    if ms.Len() == 1 {
                        p := &ms[0]
                        match p.key {
                            $tagged
                            _ {}
                        }
                    }
                }
                _ {}
            }
            fail json.Mismatch(offset: -1)
        }
    })
}

// DecFields reads the object src (a &json.Value expression) into one local
// per field, then returns make(field: local, ...): for a struct, T itself;
// for an enum variant, T.V. Every field is exported (CodecStruct refuses
// any other, and a variant's fields all are). With no field the object's
// members are not read, so none is bound (an unused binding is E0208 in
// the emitted code).
DecFields(g: mut Gen, fs: []Field, src: Code, make: Code, pf: Code): Code {
    mems := g.Fresh("members")
    ms_val := g.Fresh("ms")
    k := g.Fresh("k")
    mv := quote { (&$ms_val[$k].value) }
    var decls := g.Block()
    var arms := g.Block()
    var checks := g.Block()
    var args := quote {}
    var active := 0
    for i in 0..fs.Len() {
        f := fs[i]
        flags := JsonFieldFlags(g.Arena(), f)
        ft := f.Type()
        if i > 0 {
            args = args.Then(quote { , })
        }
        if flags.skip {
            def := JsonDefault(ft).code
            args = args.Then(quote { $(f.Name()): $def })
            continue
        }
        x := g.Fresh(f.Name())
        if ft.Kind() == TypeKind.Optional {
            // ?U: none when missing or null.
            decls.Add(quote {
                var $x: $(ft.Name()) = none
            })
            d := Dec(g, ft, mv, pf)
            arms.Add(quote {
                $(g.Str(FieldJsonKey(g.Arena(), f))) {
                    $(d.code)
                    $x = $(d.x)
                }
            })
            args = args.Then(quote { $(f.Name()): $x })
        } else {
            decls.Add(quote {
                var $x: ?$(ft.Name()) = none
            })
            d := Dec(g, ft, mv, pf)
            arms.Add(quote {
                $(g.Str(FieldJsonKey(g.Arena(), f))) {
                    $(d.code)
                    $x = some($(d.x))
                }
            })
            v := g.Fresh(f.Name())
            checks.Add(quote {
                $v := $x else { fail json.Mismatch(offset: -1) }
            })
            args = args.Then(quote { $(f.Name()): $v })
        }
        active += 1
    }
    if active == 0 {
        return quote {
            match $src {
                .Object(members: _) {}
                _ {
                    fail json.Mismatch(offset: -1)
                }
            }
            return $make($args)
        }
    }
    return quote {
        $decls
        match $src {
            .Object(members: $mems) {
                $ms_val := $mems.Items()
                for $k in 0..$ms_val.Len() {
                    match $ms_val[$k].key {
                        $arms
                        _ {}
                    }
                }
            }
            _ {
                fail json.Mismatch(offset: -1)
            }
        }
        $checks
        return $make($args)
    }
}

// Supported reports whether ty has a JSON form the codec writes.
Supported(ty: Type): bool {
    k := ty.Kind()
    if k == TypeKind.Scalar {
        return ty.Text() != "char" && ty.Text() != "void"
    }
    if k == TypeKind.Optional || k == TypeKind.Slice {
        return Supported(ty.Elem())
    }
    if IsList(ty) {
        return Supported(ElemOf(ty))
    }
    if IsValue(ty) {
        // json.Value has no FromJson: it is not plain (its Lists cannot be
        // copied out of the parsed tree), and std.json has no deep copy.
        return false
    }
    return k == TypeKind.Struct || k == TypeKind.Enum
}

// NoForm is the E0903 message for a field whose type has no JSON form.
NoForm(ty: Type): str {
    if HasValue(ty) {
        return "json.Codec: a json.Value field has no codec: a Value is not plain, so FromJson cannot copy it out of the parsed tree; keep the Value itself, or give the field a codec type"
    }
    return "json.Codec: this field's type has no JSON form (str, bool, integers, f32, f64, ?T, []T, List[T], or a struct or enum with its own codec)"
}

// HasValue reports whether ty is json.Value or holds one through ?, [] or
// List.
HasValue(ty: Type): bool {
    k := ty.Kind()
    if k == TypeKind.Optional || k == TypeKind.Slice {
        return HasValue(ty.Elem())
    }
    if IsList(ty) {
        return HasValue(ElemOf(ty))
    }
    return IsValue(ty)
}

// IsValue reports whether ty is json.Value, by its name and its variants:
// a Type names no module, and only an interface answers Methods, so a user
// enum named Value is told apart by its shape.
IsValue(ty: Type): bool {
    if ty.Kind() != TypeKind.Enum || ty.Text() != "Value" {
        return false
    }
    vs := ty.Variants()
    if vs.Len() != 6 {
        return false
    }
    return vs[0].Name() == "Null" && vs[1].Name() == "Bool" && vs[2].Name() == "Number" && vs[3].Name() == "Text" && vs[4].Name() == "Array" && vs[5].Name() == "Object"
}

// IsList reports whether ty is the prelude List[U].
IsList(ty: Type): bool {
    return ty.Kind() == TypeKind.Struct && ty.Args().Len() == 1 && ty.Text() == "List"
}

// ElemOf is U of []U or List[U].
ElemOf(ty: Type): Type {
    if ty.Kind() == TypeKind.Slice {
        return ty.Elem()
    }
    return ty.Args()[0]
}

// KeyText is head followed by "name": in the run's arena. KeyText, Quoted
// and TagKey end in Must: a generator has no error path, and its arena
// failing ends the expansion, which no input of the program reaches.
KeyText(g: &Gen, head: str, name: str): str from g {
    esc := JsonEscape(g.Arena(), name)
    return g.Arena().Fmt("{head}\"{esc}\":", (head, esc)).Must()
}

// Quoted is "name" in the run's arena.
Quoted(g: &Gen, name: str): str from g {
    esc := JsonEscape(g.Arena(), name)
    return g.Arena().Fmt("\"{esc}\"", (esc)).Must()
}

// TagKey is {"variant":{"field": in the run's arena.
TagKey(g: &Gen, variant: str, field: str): str from g {
    a := g.Arena()
    ev := JsonEscape(a, variant)
    ef := JsonEscape(a, field)
    return a.Fmt("{{\"{ev}\":{{\"{ef}\":", (ev, ef)).Must()
}

// OpenTagKey is {"variant":{ in the run's arena.
OpenTagKey(g: &Gen, variant: str): str from g {
    a := g.Arena()
    ev := JsonEscape(a, variant)
    return a.Fmt("{{\"{ev}\":{{", (ev)).Must()
}

JsonEscape(a: &Arena, s: str): str from a, s {
    b := s.AsBytes()
    n := b.Len()
    var needs := false
    for i in 0..n {
        c := b[i]
        if c < 32 || c == 34 || c == 92 {
            needs = true
            break
        }
    }
    if !needs {
        return s
    }
    var t := Text.New(a)
    var run := 0
    for i in 0..n {
        c := b[i]
        if c < 32 || c == 34 || c == 92 {
            if run < i {
                t.Push(s[run..i]).Must()
            }
            if c == 34 {
                t.Push("\\\"").Must()
            } else if c == 92 {
                t.Push("\\\\").Must()
            } else if c == 10 {
                t.Push("\\n").Must()
            } else if c == 13 {
                t.Push("\\r").Must()
            } else if c == 9 {
                t.Push("\\t").Must()
            } else {
                t.Push(a.Fmt("\\u{c:04x}", (c)).Must()).Must()
            }
            run = i + 1
        }
    }
    if run < n {
        t.Push(s[run..n]).Must()
    }
    return a.Dup(t.Str()).Must()
}

JsonFieldFlags(a: &Arena, f: Field): (skip: bool, omit_none: bool) {
    match codegen.Directive(f.Doc(), "json") {
        some(dir) {
            parsed := ParseDirectiveTokens(a, dir)
            if parsed.ok {
                return (skip: parsed.skip, omit_none: parsed.omit_none)
            }
        }
        none {}
    }
    return (skip: false, omit_none: false)
}

FieldJsonKey(a: &Arena, f: Field): str from a {
    match codegen.Directive(f.Doc(), "json") {
        some(dir) {
            parsed := ParseDirectiveTokens(a, dir)
            if parsed.ok && parsed.has_key {
                return parsed.key
            }
        }
        none {}
    }
    return a.Dup(f.Name()).Must()
}

VariantJsonKey(a: &Arena, v: Variant): str from a {
    match codegen.Directive(v.Doc(), "json") {
        some(dir) {
            parsed := ParseDirectiveTokens(a, dir)
            if parsed.ok && parsed.has_key {
                return parsed.key
            }
        }
        none {}
    }
    return a.Dup(v.Name()).Must()
}

ValidateJsonField(g: mut Gen, f: Field): bool {
    var skip := false
    var omit_none := false
    match codegen.Directive(f.Doc(), "json") {
        some(dir) {
            parsed := ParseDirectiveTokens(g.Arena(), dir)
            if !parsed.ok {
                g.FailAt(f, "json.Codec: invalid `json:` directive")
                return false
            }
            skip = parsed.skip
            omit_none = parsed.omit_none
            if parsed.unknown {
                g.FailAt(f, "json.Codec: unknown `json:` directive option (expected a quoted name, `optional`, or `skip`)")
                return false
            }
        }
        none {}
    }
    if skip {
        if !JsonDefault(f.Type()).ok {
            g.FailAt(f, "json.Codec: `json: skip` requires an optional (?T) or scalar/`str` field")
            return false
        }
        return true
    }
    if !f.Exported() {
        g.FailAt(f, "json.Codec: FromJson builds T from its exported fields, so every field must be exported")
        return false
    }
    if !Supported(f.Type()) {
        g.FailAt(f, NoForm(f.Type()))
        return false
    }
    if omit_none && f.Type().Kind() != TypeKind.Optional {
        g.FailAt(f, "json.Codec: `json: optional` requires an optional (?T) field")
        return false
    }
    return true
}

ValidateJsonVariant(g: mut Gen, v: Variant): bool {
    match codegen.Directive(v.Doc(), "json") {
        some(dir) {
            parsed := ParseDirectiveTokens(g.Arena(), dir)
            if !parsed.ok || parsed.skip || parsed.omit_none || parsed.unknown || !parsed.has_key {
                g.Fail("json.Codec: variant `json:` directive only supports a quoted name")
                return false
            }
        }
        none {}
    }
    return true
}

ParseDirectiveTokens(a: &Arena, dir: str): (has_key: bool, key: str, skip: bool, omit_none: bool, unknown: bool, ok: bool) from a {
    b := dir.AsBytes()
    n := b.Len()
    var i := 0
    var has_key := false
    var key := ""
    var skip := false
    var omit_none := false
    for i < n {
        for i < n && (b[i] == 32 || b[i] == 9 || b[i] == 44) {
            i += 1
        }
        if i >= n {
            break
        }
        if b[i] == 34 {
            i += 1
            var t := Text.New(a)
            var closed := false
            var run := i
            for i < n {
                c := b[i]
                if c == 34 {
                    if run < i {
                        t.Push(dir[run..i]).Must()
                    }
                    i += 1
                    closed = true
                    break
                }
                if c == 92 {
                    if run < i {
                        t.Push(dir[run..i]).Must()
                    }
                    i += 1
                    if i >= n {
                        return (has_key: false, key: "", skip: false, omit_none: false, unknown: false, ok: false)
                    }
                    esc := b[i]
                    i += 1
                    if esc == 34 {
                        t.Push("\"").Must()
                    } else if esc == 92 {
                        t.Push("\\").Must()
                    } else if esc == 110 {
                        t.Push("\n").Must()
                    } else if esc == 114 {
                        t.Push("\r").Must()
                    } else if esc == 116 {
                        t.Push("\t").Must()
                    } else {
                        return (has_key: false, key: "", skip: false, omit_none: false, unknown: false, ok: false)
                    }
                    run = i
                } else {
                    i += 1
                }
            }
            if !closed {
                return (has_key: false, key: "", skip: false, omit_none: false, unknown: false, ok: false)
            }
            val := a.Dup(t.Str()).Must()
            if val.Len() == 0 {
                return (has_key: false, key: "", skip: false, omit_none: false, unknown: false, ok: false)
            }
            has_key = true
            key = val
            for i < n && (b[i] == 32 || b[i] == 9) {
                i += 1
            }
            if i < n && b[i] != 44 {
                return (has_key: false, key: "", skip: false, omit_none: false, unknown: false, ok: false)
            }
        } else {
            start := i
            for i < n && b[i] != 44 {
                i += 1
            }
            tok := dir[start..i].Trim()
            if tok == "skip" {
                skip = true
            } else if tok == "optional" {
                omit_none = true
            } else if tok.Len() > 0 {
                return (has_key: false, key: "", skip: false, omit_none: false, unknown: true, ok: true)
            }
        }
    }
    return (has_key: has_key, key: key, skip: skip, omit_none: omit_none, unknown: false, ok: true)
}

JsonDefault(ty: Type): (code: Code, ok: bool) {
    k := ty.Kind()
    if k == TypeKind.Optional {
        return (code: quote { none }, ok: true)
    }
    if k == TypeKind.Scalar {
        s := ty.Text()
        if s == "bool" {
            return (code: quote { false }, ok: true)
        }
        if s == "str" {
            return (code: quote { "" }, ok: true)
        }
        if s == "f32" || s == "f64" {
            return (code: quote { 0.0 }, ok: true)
        }
        if s != "char" && s != "void" {
            return (code: quote { 0 }, ok: true)
        }
    }
    return (code: quote {}, ok: false)
}
