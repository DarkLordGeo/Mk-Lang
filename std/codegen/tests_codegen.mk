// Why: std.codegen's case conversions, keyword table, identifier sanitizer,
// and doc directive parser are used by standard and user generators at
// compile time.
//
// What: unit tests for Snake, Pascal, IsKeyword, SafeIdent, and Directive.
//
// How: exercises edge cases (acronyms, hyphens, keywords, digits, multiline
// docs) with the system arena.

test "Snake converts CamelCase, acronyms, and kebab-case" (sys: &System) {
    Assert(try Snake(sys.arena, "") == "")
    Assert(try Snake(sys.arena, "Area") == "area")
    Assert(try Snake(sys.arena, "HTTPServer") == "http_server")
    Assert(try Snake(sys.arena, "UserID") == "user_id")
    Assert(try Snake(sys.arena, "Vec2") == "vec2")
    Assert(try Snake(sys.arena, "Foo_Bar") == "foo_bar")
    Assert(try Snake(sys.arena, "content-type") == "content_type")
    Assert(try Snake(sys.arena, "_Foo") == "_foo")
    Assert(try Snake(sys.arena, "already_snake") == "already_snake")
}

test "Pascal converts snake_case and kebab-case" (sys: &System) {
    Assert(try Pascal(sys.arena, "") == "")
    Assert(try Pascal(sys.arena, "x") == "X")
    Assert(try Pascal(sys.arena, "foo_bar") == "FooBar")
    Assert(try Pascal(sys.arena, "http_server") == "HttpServer")
    Assert(try Pascal(sys.arena, "content-type") == "ContentType")
    Assert(try Pascal(sys.arena, "_a__b_") == "AB")
    Assert(try Pascal(sys.arena, "alreadyCamel") == "AlreadyCamel")
    Assert(try Pascal(sys.arena, "FooBar") == "FooBar")
}

test "IsKeyword and SafeIdent escape reserved and non-ident names" (sys: &System) {
    Assert(IsKeyword("type"))
    Assert(IsKeyword("self"))
    Assert(IsKeyword("from"))
    Assert(IsKeyword("become"))
    Assert(!IsKeyword("Error"))
    Assert(!IsKeyword("field"))

    Assert(try SafeIdent(sys.arena, "type") == "type_")
    Assert(try SafeIdent(sys.arena, "self") == "self_")
    Assert(try SafeIdent(sys.arena, "content-type") == "content_type")
    Assert(try SafeIdent(sys.arena, "9lives") == "_9lives")
    Assert(try SafeIdent(sys.arena, "") == "__")
    Assert(try SafeIdent(sys.arena, "_") == "__")
    Assert(try SafeIdent(sys.arena, "Error") == "Error")
}

test "Directive parses matching key lines from doc comments" {
    doc := "The HTTP content type header.\n  json: \"content-type\", optional  \nderive: skip"
    Assert(Directive(doc, "json").Must() == "\"content-type\", optional")
    Assert(Directive(doc, "derive").Must() == "skip")
    Assert(Directive(doc, "other").IsNone())
    Assert(Directive("Mention json: inline", "json").IsNone())
    Assert(Directive("json_extra: val", "json").IsNone())
    Assert(Directive("json:", "json").Must() == "")
    Assert(Directive(doc, "").IsNone())
}
