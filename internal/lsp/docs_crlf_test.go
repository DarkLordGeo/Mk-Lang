// Why: the editor's positions must select the same text before and after
// converting between raw buffers and normalized source.
// What: regression tests for CRLF edits and open-document BOM positions.
// How: compare raw edits with byte-splice results and check navigation ranges
// in both negotiated encodings.

package lsp

import (
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestLSPDidChange_CRLFClamp(t *testing.T) {
	for _, enc := range []string{"utf-8", "utf-16"} {
		t.Run(enc, func(t *testing.T) {
			for _, tc := range []struct{ name, raw, want string }{
				{"crlf", "a\r\n", "aX\r\n"},
				{"empty-crlf", "\r\n", "X\r\n"},
				{"lf", "a\n", "aX\n"},
				{"lone-cr-in-line", "a\rb\n", "a\rbX\n"},
				{"lone-cr-at-eof", "a\r", "a\rX"},
				{"lone-cr-before-crlf", "a\r\r\n", "a\rX\r\n"},
				{"bom-crlf", "\ufeffa\r\n", "\ufeffaX\r\n"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					eol := Position{0, 99}
					checkRawDocumentChange(t, enc == "utf-8", tc.raw, tc.want, contentChange{
						Range: &Range{eol, eol}, Text: "X",
					})
				})
			}
		})
	}
}

func TestLSPDidChange_CRLFSequentialEdits(t *testing.T) {
	for _, enc := range []struct {
		name                  string
		afterBMP, afterAstral int
	}{{"utf-8", 2, 6}, {"utf-16", 1, 3}} {
		t.Run(enc.name, func(t *testing.T) {
			const raw = "é😀\r\nmiddle\r\ntail\r\n"
			const want = "é~\r\n😀?\r\nmiddle|ail\r\n"
			// After inserting a new line, the astral rune moves to line 1
			// and the middle/tail boundary to lines 2 and 3.
			checkRawDocumentChange(t, enc.name == "utf-8", raw, want,
				contentChange{Range: &Range{Position{0, enc.afterBMP}, Position{0, enc.afterAstral}}, Text: "!\r\n😀"},
				contentChange{Range: &Range{Position{1, 99}, Position{1, 99}}, Text: "?"},
				contentChange{Range: &Range{Position{2, 99}, Position{3, 1}}, Text: "|"},
				contentChange{Range: &Range{Position{0, enc.afterBMP}, Position{0, 99}}, Text: "~"},
			)
		})
	}
}

func checkRawDocumentChange(t *testing.T, utf8 bool, raw, want string, changes ...contentChange) {
	t.Helper()
	s := newServer(io.Discard, Options{CacheDir: testCache})
	s.utf8.Store(utf8)
	path := filepath.Join(t.TempDir(), "main.mk")
	uri := pathURI(path)
	s.docs.open(uri, path, 1, raw)
	p := didChangeParams{ContentChanges: changes}
	p.TextDocument.URI, p.TextDocument.Version = uri, 2
	b, err := json.Marshal(p)
	must(t, err)
	s.document(&message{Method: "textDocument/didChange", Params: b})
	if d := s.docs.get(path); d.raw != want || d.version != 2 {
		t.Errorf("didChange = %q (version %d), want %q (version 2)", d.raw, d.version, want)
	}
}

func TestLSPOpenBOM_PositionOffsets(t *testing.T) {
	for _, enc := range []struct {
		name        string
		bom, endCol int
	}{{"utf-8", 3, 7}, {"utf-16", 1, 4}} {
		t.Run(enc.name, func(t *testing.T) {
			u8 := enc.name == "utf-8"
			path := filepath.Join(t.TempDir(), "main.mk")
			l := newStore().open(pathURI(path), path, 1, "\ufeffaé😀\r\nz").text
			for col := 0; col <= enc.bom; col++ {
				if got := l.off(Position{0, col}, u8); got != 0 {
					t.Errorf("offset at BOM column %d = %d, want 0", col, got)
				}
			}
			for _, tc := range []struct {
				pos Position
				off int
			}{
				{Position{0, enc.bom}, 0},
				{Position{0, enc.bom + 1}, 1},
				{Position{0, enc.bom + enc.endCol}, len("aé😀")},
				{Position{1, 1}, len("aé😀\nz")},
			} {
				if got := l.pos(tc.off, u8); got != tc.pos {
					t.Errorf("position at offset %d = %v, want %v", tc.off, got, tc.pos)
				}
				if got := l.off(tc.pos, u8); got != tc.off {
					t.Errorf("offset at position %v = %d, want %d", tc.pos, got, tc.off)
				}
			}
		})
	}
}

func TestLSPNavigation_OpenBOM(t *testing.T) {
	const text = "Echo(x: int): int { return x }\r\nexport Main(sys: &System) { _ = Echo(1) }\r\n"
	for _, enc := range []struct {
		name string
		bom  int
	}{{"utf-8", 3}, {"utf-16", 1}} {
		t.Run(enc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "main.mk")
			uri := pathURI(path)
			must(t, writeFile(path, "\ufeff"+text))
			c := start(t)
			c.init(enc.name == "utf-8")
			_, decl := lineOf(t, text, "x:")
			_, use := lineOf(t, text, "x }")
			_, call := lineOf(t, text, "Echo(1)")
			check := func(stage string, width int) {
				var locs []Location
				c.result(c.call("textDocument/definition", at(uri, 0, use+width)), &locs)
				want := Range{Position{0, decl + width}, Position{0, decl + width + 1}}
				if len(locs) != 1 || !sameURI(locs[0].URI, uri) || locs[0].Range != want {
					t.Errorf("%s: definition = %+v, want %v in %s", stage, locs, want, uri)
				}
				var h hover
				m := c.call("textDocument/hover", at(uri, 0, use+width))
				c.result(m, &h)
				want = Range{Position{0, use + width}, Position{0, use + width + 1}}
				if h.Range == nil || *h.Range != want || !strings.Contains(h.Contents.Value, "(param) x: int") {
					t.Errorf("%s: hover = %s, want parameter x at %v", stage, m.Result, want)
				}
				c.result(c.call("textDocument/definition", at(uri, 1, call+3)), &locs)
				want = Range{Position{0, width}, Position{0, width + len("Echo")}}
				if len(locs) != 1 || !sameURI(locs[0].URI, uri) || locs[0].Range != want {
					t.Errorf("%s: definition from line 1 = %+v, want %v in %s", stage, locs, want, uri)
				}
			}
			c.open(uri, "\ufeff"+text)
			check("open with BOM", enc.bom)
			c.change(uri, 2, text)
			check("replacement removes BOM", 0)
			c.change(uri, 3, "\ufeff"+text)
			check("replacement adds BOM", enc.bom)
			c.notify("textDocument/didClose", doc(uri))
			check("closed", 0)
			c.shutdown()
		})
	}
}
