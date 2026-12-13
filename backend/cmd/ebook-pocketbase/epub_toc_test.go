package main

import (
	"archive/zip"
	"bytes"
	"testing"
)

func testEPUBZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, contents := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := entry.Write([]byte(contents)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buffer.Bytes()
}

func TestParseEPUBTOCFallsBackToNCX(t *testing.T) {
	book := testEPUBZip(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?>
<package version="2.0" xmlns="http://www.idpf.org/2007/opf">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="c1" href="Text/chapter1.xhtml" media-type="application/xhtml+xml"/>
    <item id="c2" href="Text/chapter2.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="c1"/>
    <itemref idref="c2"/>
  </spine>
</package>`,
		"OEBPS/toc.ncx": `<?xml version="1.0"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/">
  <navMap>
    <navPoint id="chapter-1" playOrder="1">
      <navLabel><text>Chapter One</text></navLabel>
      <content src="Text/chapter1.xhtml"/>
      <navPoint id="section-1-1" playOrder="2">
        <navLabel><text>Section 1.1</text></navLabel>
        <content src="Text/chapter1.xhtml#section-1-1"/>
      </navPoint>
    </navPoint>
    <navPoint id="chapter-2" playOrder="3">
      <navLabel><text>Chapter Two</text></navLabel>
      <content src="Text/chapter2.xhtml"/>
    </navPoint>
  </navMap>
</ncx>`,
		"OEBPS/Text/chapter1.xhtml": "<html><body>one</body></html>",
		"OEBPS/Text/chapter2.xhtml": "<html><body>two</body></html>",
	})

	toc := parseEPUBTOC(book)
	if len(toc) != 3 {
		t.Fatalf("toc len = %d, want 3: %#v", len(toc), toc)
	}
	assertTOCItem(t, toc[0], "Chapter One", 1, 1)
	assertTOCItem(t, toc[1], "Section 1.1", 1, 2)
	assertTOCItem(t, toc[2], "Chapter Two", 2, 1)
}

func assertTOCItem(t *testing.T, item tocItem, title string, page, level int) {
	t.Helper()
	if item.Title != title || item.Page != page || item.Level != level {
		t.Fatalf("toc item = %#v, want title=%q page=%d level=%d", item, title, page, level)
	}
}

// EPUBs converted from HTML/Word routinely embed HTML named entities (&nbsp;, &mdash;)
// in the NCX without declaring them. That is not well-formed XML, and a strict decoder
// used to abort on the first one, silently dropping the entire table of contents.
func TestParseEPUBTOCToleratesHTMLEntitiesInNCX(t *testing.T) {
	book := testEPUBZip(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?>
<package version="2.0" xmlns="http://www.idpf.org/2007/opf">
  <manifest>
    <item id="ncx" href="toc.ncx" media-type="application/x-dtbncx+xml"/>
    <item id="c1" href="Text/chapter1.xhtml" media-type="application/xhtml+xml"/>
    <item id="c2" href="Text/chapter2.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine toc="ncx">
    <itemref idref="c1"/>
    <itemref idref="c2"/>
  </spine>
</package>`,
		"OEBPS/toc.ncx": `<?xml version="1.0" encoding="UTF-8"?>
<ncx xmlns="http://www.daisy.org/z3986/2005/ncx/" version="2005-1">
  <navMap>
    <navPoint id="id1" playOrder="1">
      <navLabel><text>中文版序&nbsp;&nbsp;&nbsp;&nbsp;为什么权力只为某些人所拥有</text></navLabel>
      <content src="Text/chapter1.xhtml#toc-anchor"/>
    </navPoint>
    <navPoint id="id2" playOrder="2">
      <navLabel><text>A&mdash;B &ldquo;quoted&rdquo;</text></navLabel>
      <content src="Text/chapter2.xhtml"/>
    </navPoint>
  </navMap>
</ncx>`,
		"OEBPS/Text/chapter1.xhtml": "<html><body>one</body></html>",
		"OEBPS/Text/chapter2.xhtml": "<html><body>two</body></html>",
	})

	toc := parseEPUBTOC(book)
	if len(toc) != 2 {
		t.Fatalf("toc len = %d, want 2 (entities must not abort parsing): %#v", len(toc), toc)
	}
	assertTOCItem(t, toc[0], "中文版序 为什么权力只为某些人所拥有", 1, 1)
	assertTOCItem(t, toc[1], "A—B “quoted”", 2, 1)
}

// The EPUB 3 navigation document goes through a separate decoder and needs the same
// tolerance, otherwise a single &nbsp; drops the whole nav TOC.
func TestParseEPUBTOCToleratesHTMLEntitiesInNav(t *testing.T) {
	book := testEPUBZip(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?>
<package version="3.0" xmlns="http://www.idpf.org/2007/opf">
  <manifest>
    <item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
    <item id="c1" href="Text/chapter1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine>
    <itemref idref="c1"/>
  </spine>
</package>`,
		"OEBPS/nav.xhtml": `<?xml version="1.0" encoding="UTF-8"?>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">
  <body>
    <nav epub:type="toc">
      <ol>
        <li><a href="Text/chapter1.xhtml">第01章&nbsp;&nbsp;业绩决定你的权力地位吗</a></li>
      </ol>
    </nav>
  </body>
</html>`,
		"OEBPS/Text/chapter1.xhtml": "<html><body>one</body></html>",
	})

	toc := parseEPUBTOC(book)
	if len(toc) != 1 {
		t.Fatalf("toc len = %d, want 1 (entities must not abort parsing): %#v", len(toc), toc)
	}
	assertTOCItem(t, toc[0], "第01章 业绩决定你的权力地位吗", 1, 1)
}
