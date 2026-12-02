// Why: a non-unicode RegExp may match one surrogate of a pair, and the text
// kits/ecmaregex hands back for such a match over WTF-8 input must be the
// same UTF-16 units V8 returns for the same match.
//
// What: TestEcmaregexSliceWtf8_DiffAgainstNode compares, per case, the match
// span, the full match content from Match.SliceWtf8 and every capture's
// content from Match.CaptureWtf8 against node's RegExp.prototype.exec.
//
// How: inputs travel as hexadecimal UTF-16 units so lone surrogates survive
// argv; one release Mk binary runs every case and prints the matched units in
// hex, node prints the same from m[i] and m.indices, and the lines must agree.

package std

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

const ecmaregexSliceWtf8Main = `import ecmaregex
import std.text.wtf8

HexUnits(a: &Arena, s: str): OutOfMemory![]u16 from a {
    var out := List[u16].New(a)
    var cur: u32 = 0
    var have := false
    for ch in s.AsBytes() {
        if ch == b' ' {
            if have {
                try out.Push(Trunc[u16](cur))
            }
            cur = 0
            have = false
        } else {
            d := if ch >= b'0' && ch <= b'9' {
                u32(ch - b'0')
            } else if ch >= b'A' && ch <= b'F' {
                u32(ch - b'A') + 10
            } else {
                u32(ch - b'a') + 10
            }
            cur = cur * 16 + d
            have = true
        }
    }
    if have {
        try out.Push(Trunc[u16](cur))
    }
    return out.Done()[..]
}

PrintHex(out: mut Writer, a: &Arena, w: wtf8.Wtf8): WriteError|OutOfMemory!void {
    us := try wtf8.ToUtf16(a, w)
    for u in us {
        try Print(out, "{u:04X}", (u))
    }
}

export Main(sys: &System): WriteError|ReadError|OutOfMemory!void {
    a := sys.arena
    var out := sys.Stdout()
    var i := 1
    for i + 2 < sys.args.Len() {
        pat := sys.args[i]
        flags := sys.args[i + 1]
        units := try HexUnits(a, sys.args[i + 2])
        i += 3
        w := try wtf8.FromUtf16(a, units)
        re := ecmaregex.Compile(a, pat, flags) else {
            try Print(mut out, "compile-err\n")
            continue
        }
        res := re.ExecWtf8(a, w, 0) else {
            try Print(mut out, "exec-err\n")
            continue
        }
        if m := res {
            try Print(mut out, "match:{s}:{e}:", (s: m.start, e: m.end))
            try PrintHex(mut out, a, try m.SliceWtf8(a, w))
            for g in 1..re.CaptureCount() + 1 {
                if c := try m.CaptureWtf8(a, units, g) {
                    try Print(mut out, "|")
                    try PrintHex(mut out, a, c)
                } else {
                    try Print(mut out, "|null")
                }
            }
            try Print(mut out, "\n")
        } else {
            try Print(mut out, "null\n")
        }
    }
}
`

const ecmaregexSliceWtf8Node = `
const cases = JSON.parse(process.argv[1]);
const hex = (s) => { let o = ""; for (let i = 0; i < s.length; i++) o += s.charCodeAt(i).toString(16).toUpperCase().padStart(4, "0"); return o; };
for (const [pat, flags, input] of cases) {
  const units = input.trim() === "" ? [] : input.trim().split(/ +/).map((h) => parseInt(h, 16));
  const s = String.fromCharCode(...units);
  let re;
  try { re = new RegExp(pat, flags + "d"); } catch (e) { console.log("compile-err"); continue; }
  const m = re.exec(s);
  if (!m) { console.log("null"); continue; }
  const parts = ["match:" + m.indices[0][0] + ":" + m.indices[0][1] + ":" + hex(m[0])];
  for (let i = 1; i < m.length; i++) parts.push(m[i] === undefined ? "null" : hex(m[i]));
  console.log(parts.join("|"));
}
`

func TestEcmaregexSliceWtf8_DiffAgainstNode(t *testing.T) {
	nodeExe, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	cases := [][3]string{
		{`.`, "", "D83D DE00"},
		{`\uDE00`, "", "D83D DE00"},
		{`\uDE00\uD83D`, "", "D83D DE00 D83D DE00"},
		{`\uDE00x\uD83D`, "", "D83D DE00 0078 D83D DE00"},
		{`é\uD83D`, "", "20AC 00E9 D83D DE00"},
		{`\uDE00€é`, "", "0061 D83D DE00 20AC 00E9 0062"},
		{`(?<=\uD83D)`, "", "D83D DE00"},
		{`\uDC00\uD83D`, "", "DC00 D83D DE00 D800"},
		{`\uDE00\uD800`, "", "DC00 D83D DE00 D800"},
		{`\uD800\uDBFF`, "", "0061 D800 DBFF DFFF 0062"},
		{`\uDFFF[\s\S]`, "", "0061 D800 DBFF DFFF 0062"},
		{`.`, "u", "D83D DE00"},
		{`\p{Surrogate}.`, "u", "0061 DC00 D83D DE00"},
		{`(.)(\uDE00)`, "", "0061 D83D DE00"},
		{`(\uDE00)(.)(.)`, "", "D83D DE00 D83C DF00"},
		{`(?<lo>[\uDC00-\uDFFF])(?<hi>[\uD800-\uDBFF])?`, "", "D83D DE00 D83C DF00"},
		{`([\s\S])([\s\S])\2`, "", "D83D DE00 DE00"},
		{`(x)|(\uDE00)`, "", "D83D DE00 0078"},
		{`\uDE00[\s\S]*\uD83C`, "", "D83D DE00 20AC D83C DF00 0062"},
		{`(\uD83D)(?=\uDE00)`, "", "0062 D83D DE00"},
		{`(?<=\uDE00)(.)`, "", "D83D DE00 D83D DE00"},
		{`[\s\S]{3}`, "", "00E9 D83D DE00 D800 DC00"},
		{`b+`, "", "00E9 0062 0062 20AC"},
		{`(\p{L}+)\s(.)`, "u", "0068 0069 0020 D83D DE00"},
		{`[\p{Emoji}--\p{ASCII}]`, "v", "0061 D83D DE00"},
	}
	var args []string
	for _, c := range cases {
		args = append(args, c[0], c[1], c[2])
	}
	exe := buildEcmaregexAuditExe(t, "ecmaregex", ecmaregexSliceWtf8Main)
	mkOut, err := exec.Command(exe, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("mk ecmaregex run failed: %v\n%s", err, mkOut)
	}
	js, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	var nodeBuf bytes.Buffer
	nc := exec.Command(nodeExe, "-e", ecmaregexSliceWtf8Node, string(js))
	nc.Stdout = &nodeBuf
	nc.Stderr = &nodeBuf
	if err := nc.Run(); err != nil {
		t.Fatalf("node failed: %v\n%s", err, nodeBuf.String())
	}
	got := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(mkOut), "\r\n", "\n")), "\n")
	want := strings.Split(strings.TrimSpace(strings.ReplaceAll(nodeBuf.String(), "\r\n", "\n")), "\n")
	if len(got) != len(cases) || len(want) != len(cases) {
		t.Fatalf("line counts: mk %d, node %d, cases %d\nmk:\n%s\nnode:\n%s", len(got), len(want), len(cases), mkOut, nodeBuf.String())
	}
	for i, c := range cases {
		if got[i] != want[i] {
			t.Errorf("pat=%q flags=%q input=%q: mk %q, node %q", c[0], c[1], c[2], got[i], want[i])
		}
	}
}
