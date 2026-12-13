package main

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestStripFontFamilies(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []string // must be absent afterwards
		keep []string // must survive
	}{
		{
			name: "inline style with windows font",
			in:   `<p style="color:#383737;font-family: 微软雅黑; font-size:15px;">正文</p>`,
			want: []string{"font-family"},
			keep: []string{"color:#383737", "font-size:15px", "正文"},
		},
		{
			name: "stylesheet rule",
			in:   `p.title{font-family:'Times New Roman',serif;margin:0}`,
			want: []string{"font-family", "Times New Roman"},
			keep: []string{"margin:0", "p.title"},
		},
		{
			name: "uppercase and no space",
			in:   `td{FONT-FAMILY:Arial}`,
			want: []string{"FONT-FAMILY", "Arial"},
			keep: []string{"td{"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := string(stripFontFamilies([]byte(tc.in)))
			for _, needle := range tc.want {
				if strings.Contains(strings.ToLower(got), strings.ToLower(needle)) {
					t.Fatalf("output still contains %q: %s", needle, got)
				}
			}
			for _, needle := range tc.keep {
				if !strings.Contains(got, needle) {
					t.Fatalf("output lost %q: %s", needle, got)
				}
			}
		})
	}
}

// The renderer resolves a font per run and never falls back per glyph, so an inline
// font-family naming a font absent from the host blanks every CJK glyph. Stripping the
// declarations is what lets the injected CJK font apply at all.
func TestInjectEPUBRenderFontStripsFontFamilies(t *testing.T) {
	if cjkRenderFontPath() == "" {
		t.Skip("no CJK render font installed on this host")
	}

	book := testEPUBZip(t, map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?><container/>`,
		"OEBPS/style.css":        `p{font-family: "Microsoft YaHei", serif;}`,
		"OEBPS/chapter1.xhtml": `<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head>
<body><p style="font-family: 微软雅黑; font-size: 15px;">中文正文</p></body></html>`,
	})

	out := injectEPUBRenderFont(book)
	if bytes.Equal(out, book) {
		t.Fatal("injectEPUBRenderFont returned the input unchanged")
	}

	reader, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatalf("read result: %v", err)
	}

	var html, css string
	for _, f := range reader.File {
		if !strings.HasSuffix(f.Name, ".xhtml") && !strings.HasSuffix(f.Name, ".css") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		data, _ := io.ReadAll(rc)
		rc.Close()
		if strings.HasSuffix(f.Name, ".xhtml") {
			html = string(data)
		} else {
			css = string(data)
		}
	}

	if strings.Contains(strings.ToLower(html), "微软雅黑") {
		t.Fatalf("inline font-family survived injection: %s", html)
	}
	if strings.Contains(strings.ToLower(css), "microsoft yahei") {
		t.Fatalf("stylesheet font-family survived injection: %s", css)
	}
	if !strings.Contains(html, "ebook-reader-cjk-font") {
		t.Fatalf("injected style missing: %s", html)
	}
	if !strings.Contains(html, "中文正文") || !strings.Contains(html, "font-size: 15px") {
		t.Fatalf("body content or unrelated declarations were damaged: %s", html)
	}
}
