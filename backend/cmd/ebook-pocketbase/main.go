package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/go-fitz"
	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/enums"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

type pdfService struct{ pool pdfium.Pool }

const fontCacheControl = "public, max-age=31536000, immutable"

// MuPDF/go-fitz is backed by native code and is not safe for concurrent EPUB/MOBI
// parse/render operations in this app. Serialize all fitz entry points so a
// reader image request cannot race the background parser and crash the process.
var fitzMu sync.Mutex

type tocItem struct {
	Title    string    `json:"title"`
	Page     int       `json:"page"`
	Level    int       `json:"level"`
	Children []tocItem `json:"children,omitempty"`
}

func flattenBookmarks(bookmarks []responses.GetBookmarksBookmark, level int) []tocItem {
	items := make([]tocItem, 0, len(bookmarks))
	for _, bookmark := range bookmarks {
		page := 1
		if bookmark.DestInfo != nil && bookmark.DestInfo.PageIndex >= 0 {
			page = bookmark.DestInfo.PageIndex + 1
		} else if bookmark.ActionInfo != nil && bookmark.ActionInfo.DestInfo != nil && bookmark.ActionInfo.DestInfo.PageIndex >= 0 {
			page = bookmark.ActionInfo.DestInfo.PageIndex + 1
		}
		items = append(items, tocItem{
			Title:    bookmark.Title,
			Page:     page,
			Level:    level,
			Children: flattenBookmarks(bookmark.Children, level+1),
		})
	}
	return items
}

func renderDPI() int {
	value := os.Getenv("PDF_RENDER_DPI")
	if value == "" {
		return 220
	}
	dpi, err := strconv.Atoi(value)
	if err != nil || dpi < 72 {
		return 220
	}
	if dpi > 360 {
		return 360
	}
	return dpi
}

func newPDFService() (*pdfService, error) {
	pool, err := webassembly.Init(webassembly.Config{MinIdle: 1, MaxIdle: 1, MaxTotal: 2, ReuseWorkers: true})
	if err != nil {
		return nil, err
	}
	return &pdfService{pool: pool}, nil
}

func (s *pdfService) close() {
	if s != nil && s.pool != nil {
		_ = s.pool.Close()
	}
}

func (s *pdfService) withDocument(pdfBytes []byte, fn func(pdfium.Pdfium, *requests.OpenDocument, int) error) error {
	instance, err := s.pool.GetInstance(30 * time.Second)
	if err != nil {
		return err
	}
	defer instance.Close()
	doc, err := instance.OpenDocument(&requests.OpenDocument{File: &pdfBytes})
	if err != nil {
		return err
	}
	defer instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})

	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return err
	}
	return fn(instance, &requests.OpenDocument{File: &pdfBytes}, count.PageCount)
}

func recordPDFBytes(app core.App, record *core.Record) ([]byte, error) {
	filename := record.GetString("file")
	if filename == "" {
		return nil, fmt.Errorf("missing pdf file")
	}
	fsys, err := app.NewFilesystem()
	if err != nil {
		return nil, err
	}
	defer fsys.Close()
	reader, err := fsys.GetReader(path.Join(record.BaseFilesPath(), filename))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

// fitzBookCache caches render-ready book bytes (CJK font already injected for
// EPUBs) so sequential page turns skip the read + re-zip + re-open pipeline.
// Keyed by record ID and invalidated by file size+mtime, so a replaced book
// file never yields stale renders.
// ponytail: fixed 4-entry LRU — page turns are sequential per book; bump
// fitzBookCacheSize if multi-book interleaving ever matters.
const fitzBookCacheSize = 4

type fitzBookCacheEntry struct {
	key     string
	size    int64
	modTime time.Time
	data    []byte
}

var fitzBookCache struct {
	sync.Mutex
	entries []fitzBookCacheEntry // most-recent first
}

func fitzBookCacheLookup(key string, size int64, modTime time.Time) []byte {
	fitzBookCache.Lock()
	defer fitzBookCache.Unlock()
	for i, e := range fitzBookCache.entries {
		if e.key == key && e.size == size && e.modTime.Equal(modTime) {
			fitzBookCache.entries = append([]fitzBookCacheEntry{e}, append(fitzBookCache.entries[:i:i], fitzBookCache.entries[i+1:]...)...)
			return e.data
		}
	}
	return nil
}

func fitzBookCacheStore(key string, size int64, modTime time.Time, data []byte) {
	fitzBookCache.Lock()
	defer fitzBookCache.Unlock()
	entries := make([]fitzBookCacheEntry, 0, fitzBookCacheSize)
	entries = append(entries, fitzBookCacheEntry{key: key, size: size, modTime: modTime, data: data})
	for _, e := range fitzBookCache.entries {
		if e.key != key && len(entries) < fitzBookCacheSize {
			entries = append(entries, e)
		}
	}
	fitzBookCache.entries = entries
}

// preparedFitzBookBytes returns the render-ready bytes for an EPUB/MOBI book:
// raw file bytes for MOBI, font-injected bytes for EPUB. Results are cached
// per record and invalidated when the underlying file's size or mtime changes.
func preparedFitzBookBytes(app core.App, record *core.Record, ext string) ([]byte, error) {
	filename := record.GetString("file")
	if filename == "" {
		return nil, fmt.Errorf("missing book file")
	}
	filePath := path.Join(record.BaseFilesPath(), filename)

	fsys, err := app.NewFilesystem()
	if err != nil {
		return nil, err
	}
	defer fsys.Close()

	attrs, err := fsys.Attributes(filePath)
	if err != nil {
		return nil, err
	}
	key := record.Id + ":" + filename
	if data := fitzBookCacheLookup(key, attrs.Size, attrs.ModTime); data != nil {
		return data, nil
	}

	reader, err := fsys.GetReader(filePath)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if ext == ".epub" {
		data = injectEPUBRenderFont(data)
	}
	fitzBookCacheStore(key, attrs.Size, attrs.ModTime, data)
	return data, nil
}

func zipFileBytes(reader *zip.Reader, name string) ([]byte, bool) {
	name = path.Clean(strings.TrimPrefix(name, "/"))
	for _, file := range reader.File {
		if path.Clean(file.Name) != name {
			continue
		}
		rc, err := file.Open()
		if err != nil {
			return nil, false
		}
		defer rc.Close()
		data, err := io.ReadAll(rc)
		return data, err == nil
	}
	return nil, false
}

func attrValue(start xml.StartElement, localName string) string {
	for _, attr := range start.Attr {
		if attr.Name.Local == localName {
			return attr.Value
		}
	}
	return ""
}

func resolveEPUBPath(baseFile, href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if idx := strings.Index(href, "#"); idx >= 0 {
		href = href[:idx]
	}
	return path.Clean(path.Join(path.Dir(baseFile), href))
}

func epubRootfilePath(reader *zip.Reader) string {
	data, ok := zipFileBytes(reader, "META-INF/container.xml")
	if !ok {
		return ""
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return ""
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "rootfile" {
			continue
		}
		return path.Clean(attrValue(start, "full-path"))
	}
}

func parseEPUBManifestAndSpine(opfPath string, data []byte) (map[string]string, []string, string, string) {
	manifest := map[string]string{}
	var spineIDs []string
	navPath := ""
	ncxPath := ""
	spineTOCID := ""
	decoder := xml.NewDecoder(bytes.NewReader(data))
	// See parseEPUBNavTOC: keep the same entity tolerance so one stray &nbsp; in the
	// package document cannot wipe out the manifest, spine and TOC at once.
	decoder.Entity = xml.HTMLEntity
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "item":
			id := attrValue(start, "id")
			href := attrValue(start, "href")
			if id == "" || href == "" {
				continue
			}
			fullPath := path.Clean(path.Join(path.Dir(opfPath), href))
			manifest[id] = fullPath
			properties := strings.ToLower(attrValue(start, "properties"))
			mediaType := strings.ToLower(attrValue(start, "media-type"))
			lowerHref := strings.ToLower(href)
			if strings.Contains(properties, "nav") {
				navPath = fullPath
			}
			if strings.Contains(mediaType, "application/x-dtbncx+xml") || strings.HasSuffix(lowerHref, ".ncx") {
				ncxPath = fullPath
			}
		case "spine":
			spineTOCID = attrValue(start, "toc")
		case "itemref":
			idref := attrValue(start, "idref")
			if idref != "" {
				spineIDs = append(spineIDs, idref)
			}
		}
	}
	if spineTOCID != "" {
		if href := manifest[spineTOCID]; href != "" {
			ncxPath = href
		}
	}
	return manifest, spineIDs, navPath, ncxPath
}

func parseEPUBNavTOC(navPath string, data []byte, pageByHref map[string]int) []tocItem {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	// Books converted from HTML/Word routinely carry HTML named entities such as
	// &nbsp; or &mdash; without declaring them, which is not well-formed XML. Without
	// this the decoder aborts on the first one and the whole TOC is lost.
	decoder.Entity = xml.HTMLEntity
	var items []tocItem
	inTOC := false
	navDepth := 0
	olDepth := 0
	captureHref := ""
	captureLevel := 1
	var capture strings.Builder

	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "nav" {
				navDepth++
				if strings.Contains(attrValue(t, "type"), "toc") {
					inTOC = true
				}
				continue
			}
			if !inTOC {
				continue
			}
			if t.Name.Local == "ol" {
				olDepth++
			} else if t.Name.Local == "a" {
				captureHref = resolveEPUBPath(navPath, attrValue(t, "href"))
				captureLevel = olDepth
				if captureLevel < 1 {
					captureLevel = 1
				}
				capture.Reset()
			}
		case xml.CharData:
			if inTOC && captureHref != "" {
				capture.Write([]byte(t))
			}
		case xml.EndElement:
			if inTOC && t.Name.Local == "a" && captureHref != "" {
				title := strings.Join(strings.Fields(capture.String()), " ")
				page := pageByHref[path.Clean(captureHref)]
				if page < 1 {
					page = 1
				}
				if title != "" {
					items = append(items, tocItem{Title: title, Page: page, Level: captureLevel})
				}
				captureHref = ""
			} else if inTOC && t.Name.Local == "ol" {
				olDepth--
				if olDepth < 0 {
					olDepth = 0
				}
			} else if t.Name.Local == "nav" {
				if inTOC {
					return items
				}
				navDepth--
				if navDepth < 0 {
					navDepth = 0
				}
			}
		}
	}
	return items
}

func parseEPUBNCXTOC(ncxPath string, data []byte, pageByHref map[string]int) []tocItem {
	type ncxPoint struct {
		title    strings.Builder
		href     string
		level    int
		inText   bool
		appended bool
	}

	decoder := xml.NewDecoder(bytes.NewReader(data))
	// See parseEPUBNavTOC: tolerate undefined HTML entities instead of aborting.
	decoder.Entity = xml.HTMLEntity
	var items []tocItem
	var stack []*ncxPoint

	appendTop := func() {
		if len(stack) == 0 {
			return
		}
		point := stack[len(stack)-1]
		if point.appended {
			return
		}
		point.appended = true
		title := strings.Join(strings.Fields(point.title.String()), " ")
		if title == "" {
			return
		}
		href := resolveEPUBPath(ncxPath, point.href)
		page := pageByHref[path.Clean(href)]
		if page < 1 {
			page = 1
		}
		level := point.level
		if level < 1 {
			level = 1
		}
		items = append(items, tocItem{Title: title, Page: page, Level: level})
	}

	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "navPoint":
				appendTop()
				stack = append(stack, &ncxPoint{level: len(stack) + 1})
			case "content":
				if len(stack) > 0 {
					stack[len(stack)-1].href = attrValue(t, "src")
				}
			case "text":
				if len(stack) > 0 {
					stack[len(stack)-1].inText = true
				}
			}
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1].inText {
				stack[len(stack)-1].title.Write([]byte(t))
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "text":
				if len(stack) > 0 {
					stack[len(stack)-1].inText = false
				}
			case "navPoint":
				appendTop()
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
	return items
}

func parseEPUBTOC(bookBytes []byte) []tocItem {
	reader, err := zip.NewReader(bytes.NewReader(bookBytes), int64(len(bookBytes)))
	if err != nil {
		return nil
	}
	opfPath := epubRootfilePath(reader)
	if opfPath == "" {
		return nil
	}
	opfData, ok := zipFileBytes(reader, opfPath)
	if !ok {
		return nil
	}
	manifest, spineIDs, navPath, ncxPath := parseEPUBManifestAndSpine(opfPath, opfData)
	pageByHref := map[string]int{}
	for index, idref := range spineIDs {
		if href := manifest[idref]; href != "" {
			pageByHref[path.Clean(href)] = index + 1
		}
	}
	if navPath != "" {
		if navData, ok := zipFileBytes(reader, navPath); ok {
			if toc := parseEPUBNavTOC(navPath, navData, pageByHref); len(toc) > 0 {
				return toc
			} else {
				log.Printf("epub toc: nav %q yielded no entries", navPath)
			}
		}
	}
	if ncxPath == "" {
		for _, file := range reader.File {
			if strings.HasSuffix(strings.ToLower(file.Name), ".ncx") {
				ncxPath = path.Clean(file.Name)
				break
			}
		}
	}
	if ncxPath != "" {
		if ncxData, ok := zipFileBytes(reader, ncxPath); ok {
			if toc := parseEPUBNCXTOC(ncxPath, ncxData, pageByHref); len(toc) > 0 {
				return toc
			} else {
				log.Printf("epub toc: ncx %q yielded no entries", ncxPath)
			}
		}
	}
	if ncxPath == "" && navPath == "" {
		log.Printf("epub toc: no nav document or ncx found")
	}
	return nil
}

func tocTitleCandidates(title string) []string {
	parts := []string{title}
	for _, sep := range []string{"│", "|", "：", ":", "──", "—", "-"} {
		if idx := strings.Index(title, sep); idx >= 0 && idx+len(sep) < len(title) {
			parts = append(parts, title[idx+len(sep):])
		}
	}
	seen := map[string]bool{}
	candidates := make([]string, 0, len(parts))
	for _, part := range parts {
		cleaned := cleanString(strings.TrimSpace(part))
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		candidates = append(candidates, cleaned)
	}
	return candidates
}

func findTOCMatchIndex(cleanText string, candidates []string) int {
	best := -1
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		idx := strings.Index(cleanText, candidate)
		if idx >= 0 && (best == -1 || idx < best) {
			best = idx
		}
	}
	return best
}

func resolveEPUBTOCPages(doc *fitz.Document, items []tocItem) []tocItem {
	if len(items) == 0 {
		return items
	}
	titleCandidates := make([][]string, len(items))
	for i, item := range items {
		titleCandidates[i] = tocTitleCandidates(item.Title)
	}

	pageCount := doc.NumPage()
	pageTexts := make([]string, pageCount)
	tocLikePage := make([]bool, pageCount)
	for pageIndex := 0; pageIndex < pageCount; pageIndex++ {
		text, err := doc.Text(pageIndex)
		if err != nil {
			continue
		}
		cleanText := cleanString(text)
		pageTexts[pageIndex] = cleanText
		matches := 0
		for _, candidates := range titleCandidates {
			if findTOCMatchIndex(cleanText, candidates) >= 0 {
				matches++
			}
			if matches >= 3 {
				tocLikePage[pageIndex] = true
				break
			}
		}
	}

	lastPageIndex := 0
	for itemIndex := range items {
		candidates := titleCandidates[itemIndex]
		bestPage := -1
		bestIndex := 1 << 30
		for pageIndex := lastPageIndex; pageIndex < pageCount; pageIndex++ {
			if tocLikePage[pageIndex] {
				continue
			}
			idx := findTOCMatchIndex(pageTexts[pageIndex], candidates)
			if idx < 0 {
				continue
			}
			if idx < 12 {
				bestPage = pageIndex
				break
			}
			if idx < bestIndex {
				bestPage = pageIndex
				bestIndex = idx
			}
		}
		if bestPage == -1 {
			for pageIndex := 0; pageIndex < pageCount; pageIndex++ {
				if tocLikePage[pageIndex] {
					continue
				}
				idx := findTOCMatchIndex(pageTexts[pageIndex], candidates)
				if idx < 0 {
					continue
				}
				if idx < 12 {
					bestPage = pageIndex
					break
				}
				if idx < bestIndex {
					bestPage = pageIndex
					bestIndex = idx
				}
			}
		}
		if bestPage >= 0 {
			items[itemIndex].Page = bestPage + 1
			lastPageIndex = bestPage
		} else if items[itemIndex].Page < 1 {
			items[itemIndex].Page = 1
		}
	}
	return items
}

func parseFitzOutline(outlines []fitz.Outline) []tocItem {
	if len(outlines) == 0 {
		return nil
	}
	type node struct {
		item     tocItem
		children []*node
	}
	var stack []*node
	var roots []*node

	for _, o := range outlines {
		page := o.Page + 1
		if page < 1 {
			page = 1
		}
		n := &node{
			item: tocItem{
				Title: o.Title,
				Page:  page,
				Level: o.Level,
			},
		}

		for len(stack) > 0 && stack[len(stack)-1].item.Level >= o.Level {
			stack = stack[:len(stack)-1]
		}

		if len(stack) == 0 {
			roots = append(roots, n)
		} else {
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, n)
		}
		stack = append(stack, n)
	}

	var buildItems func([]*node) []tocItem
	buildItems = func(nodes []*node) []tocItem {
		if len(nodes) == 0 {
			return nil
		}
		items := make([]tocItem, len(nodes))
		for i, n := range nodes {
			items[i] = n.item
			items[i].Children = buildItems(n.children)
		}
		return items
	}
	return buildItems(roots)
}

func cleanString(s string) string {
	var builder strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || (r >= 0x4e00 && r <= 0x9fff) {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func resolveOutlinePages(doc *fitz.Document, outlines []fitz.Outline) []fitz.Outline {
	if len(outlines) == 0 {
		return outlines
	}

	// If there are positive pages, it's likely a PDF and doesn't need resolution
	hasValidPages := false
	for _, o := range outlines {
		if o.Page >= 0 {
			hasValidPages = true
			break
		}
	}
	if hasValidPages {
		return outlines
	}

	lastPage := 1
	numPages := doc.NumPage()

	for idx := range outlines {
		title := strings.TrimSpace(outlines[idx].Title)
		if title == "" {
			outlines[idx].Page = lastPage - 1
			continue
		}

		cleanTitle := cleanString(title)
		if cleanTitle == "" {
			outlines[idx].Page = lastPage - 1
			continue
		}

		if idx == 0 || title == "书名页" || title == "版权页" {
			lastPage = 1
			outlines[idx].Page = 0
			continue
		}

		bestPage := -1
		bestIndex := 999999

		startSearchIdx := lastPage - 1
		if startSearchIdx < 0 {
			startSearchIdx = 0
		}

		for p := startSearchIdx; p < numPages; p++ {
			text, err := doc.Text(p)
			if err != nil {
				continue
			}

			cleanText := cleanString(text)
			index := strings.Index(cleanText, cleanTitle)
			if index != -1 {
				if index < 5 {
					bestPage = p + 1
					bestIndex = index
					break
				}
				if index < bestIndex {
					bestPage = p + 1
					bestIndex = index
				}
			}
		}

		if bestPage == -1 {
			bestIndex = 999999
			for p := 0; p < numPages; p++ {
				text, err := doc.Text(p)
				if err != nil {
					continue
				}

				cleanText := cleanString(text)
				index := strings.Index(cleanText, cleanTitle)
				if index != -1 {
					if index < 5 {
						bestPage = p + 1
						bestIndex = index
						break
					}
					if index < bestIndex {
						bestPage = p + 1
						bestIndex = index
					}
				}
			}
		}

		if bestPage == -1 {
			outlines[idx].Page = lastPage - 1
		} else {
			lastPage = bestPage
			outlines[idx].Page = bestPage - 1
		}
	}

	return outlines
}

func parseFitzBook(app core.App, bookBytes []byte, record *core.Record, ext string) error {
	if ext == ".epub" {
		bookBytes = injectEPUBRenderFont(bookBytes)
	}

	fitzMu.Lock()
	defer fitzMu.Unlock()

	tmpFile, err := os.CreateTemp("", "fitz-book-*"+ext)
	if err != nil {
		return err
	}
	defer os.Remove(tmpFile.Name())

	if _, err := tmpFile.Write(bookBytes); err != nil {
		tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	doc, err := fitz.New(tmpFile.Name())
	if err != nil {
		return err
	}
	defer doc.Close()

	if ext == ".epub" {
		if toc := parseEPUBTOC(bookBytes); len(toc) > 0 {
			record.Set("toc", resolveEPUBTOCPages(doc, toc))
		}
	}
	if record.Get("toc") == nil {
		outlines, err := doc.ToC()
		if err == nil && len(outlines) > 0 {
			resolvedOutlines := resolveOutlinePages(doc, outlines)
			record.Set("toc", parseFitzOutline(resolvedOutlines))
		}
	}

	pagesCollection, err := app.FindCollectionByNameOrId("book_pages")
	if err != nil {
		return err
	}

	pageCount := doc.NumPage()
	for i := 0; i < pageCount; i++ {
		text, _ := doc.Text(i)
		pageRecord := core.NewRecord(pagesCollection)
		pageRecord.Set("book", record.Id)
		pageRecord.Set("page_number", i+1)
		pageRecord.Set("text", text)
		// Since EPUB/MOBI are reflowable, they don't have intrinsic widths and heights like PDFs.
		// We omit setting width/height, which is perfectly safe for non-PDFs.
		if err := app.Save(pageRecord); err != nil {
			return err
		}
	}

	record.Set("page_count", pageCount)
	record.Set("parse_status", "completed")
	return app.Save(record)
}

func cjkRenderFontPath() string {
	candidates := []string{
		os.Getenv("EPUB_RENDER_FONT"),
		"fonts/DroidSansFallback.ttf",
		"../fonts/DroidSansFallback.ttf",
		"/usr/share/fonts/truetype/droid/DroidSansFallbackFull.ttf",
		"/usr/share/fonts/truetype/droid/DroidSansFallback.ttf",
		"/usr/share/fonts/droid/DroidSansFallback.ttf",
		"/usr/share/fonts/droid/DroidSansFallbackFull.ttf",
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func applyFontCacheHeaders(headers http.Header) {
	headers.Set("Cache-Control", fontCacheControl)
}

func serveCachedFont(re *core.RequestEvent, fontPath string) error {
	info, err := os.Stat(fontPath)
	if err != nil {
		return re.NotFoundError("failed to stat font file", err)
	}

	etag := fmt.Sprintf(`W/"%d-%d"`, info.Size(), info.ModTime().Unix())
	headers := re.Response.Header()
	applyFontCacheHeaders(headers)
	headers.Set("ETag", etag)
	headers.Set("Last-Modified", info.ModTime().UTC().Format(http.TimeFormat))
	headers.Set("Access-Control-Allow-Origin", "*")

	if inm := re.Request.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, etag) {
		re.Response.WriteHeader(http.StatusNotModified)
		return nil
	}
	if ims := re.Request.Header.Get("If-Modified-Since"); ims != "" {
		if t, err := http.ParseTime(ims); err == nil && !info.ModTime().After(t) {
			re.Response.WriteHeader(http.StatusNotModified)
			return nil
		}
	}

	fontBytes, err := os.ReadFile(fontPath)
	if err != nil {
		return re.NotFoundError("failed to read font file", err)
	}
	return re.Blob(http.StatusOK, "font/ttf", fontBytes)
}

// fontFamilyDeclRegexp matches a single CSS font-family declaration, including its
// terminating semicolon, in inline styles or stylesheets.
var fontFamilyDeclRegexp = regexp.MustCompile(`(?i)font-family\s*:\s*[^;}]+;?`)

// stripFontFamilies removes every font-family declaration from markup or CSS.
//
// MuPDF's HTML engine does not fall back per glyph: a run whose font lacks CJK
// coverage renders as blank boxes. Books scraped from the web routinely carry
// inline styles such as font-family: "微软雅黑" — a Windows-only font — so those
// runs resolve to a Latin-only serif and every Chinese glyph disappears while
// digits keep rendering. Inline styles also win over the !important rule injected
// below, so the declarations have to go before the CJK font can take effect.
func stripFontFamilies(data []byte) []byte {
	if !bytes.Contains(bytes.ToLower(data), []byte("font-family")) {
		return data
	}
	return fontFamilyDeclRegexp.ReplaceAll(data, nil)
}

func injectEPUBRenderFont(bookBytes []byte) []byte {
	fontPath := cjkRenderFontPath()
	if fontPath == "" {
		return bookBytes
	}
	fontBytes, err := os.ReadFile(fontPath)
	if err != nil || len(fontBytes) == 0 {
		return bookBytes
	}

	reader, err := zip.NewReader(bytes.NewReader(bookBytes), int64(len(bookBytes)))
	if err != nil {
		return bookBytes
	}

	const fontName = "OEBPS/Fonts/ebook-reader-cjk.ttf"
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	defer writer.Close()
	seenFont := false

	for _, file := range reader.File {
		rc, err := file.Open()
		if err != nil {
			return bookBytes
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return bookBytes
		}

		if file.Name == fontName {
			seenFont = true
		}
		lowerName := strings.ToLower(file.Name)
		if strings.HasSuffix(lowerName, ".css") {
			data = stripFontFamilies(data)
		}
		if strings.HasSuffix(lowerName, ".xhtml") || strings.HasSuffix(lowerName, ".html") || strings.HasSuffix(lowerName, ".htm") {
			data = stripFontFamilies(data)
			fontURL, err := filepath.Rel(filepath.Dir(file.Name), fontName)
			if err != nil {
				fontURL = fontName
			}
			fontURL = filepath.ToSlash(fontURL)
			style := `<style id="ebook-reader-cjk-font">@font-face{font-family:'EbookReaderCJK';src:url('` + fontURL + `');}html,body,body *{font-family:'EbookReaderCJK',sans-serif !important;}</style>`
			html := string(data)
			if !strings.Contains(html, "ebook-reader-cjk-font") {
				lowerHTML := strings.ToLower(html)
				if idx := strings.Index(lowerHTML, "</head>"); idx >= 0 {
					html = html[:idx] + style + html[idx:]
				} else {
					html = style + html
				}
				data = []byte(html)
			}
		}

		header := file.FileHeader
		entry, err := writer.CreateHeader(&header)
		if err != nil {
			return bookBytes
		}
		if _, err := entry.Write(data); err != nil {
			return bookBytes
		}
	}

	if !seenFont {
		header := &zip.FileHeader{Name: fontName, Method: zip.Deflate}
		header.SetMode(0644)
		entry, err := writer.CreateHeader(header)
		if err != nil {
			return bookBytes
		}
		if _, err := entry.Write(fontBytes); err != nil {
			return bookBytes
		}
	}
	if err := writer.Close(); err != nil {
		return bookBytes
	}
	return buffer.Bytes()
}

// renderFitzPagePNG renders one page of a prepared (font-injected) EPUB/MOBI
// book to PNG. bookBytes must come from preparedFitzBookBytes.
func renderFitzPagePNG(bookBytes []byte, pageNumber int) ([]byte, error) {
	fitzMu.Lock()
	defer fitzMu.Unlock()

	doc, err := fitz.NewFromMemory(bookBytes)
	if err != nil {
		return nil, err
	}
	defer doc.Close()

	if pageNumber < 1 || pageNumber > doc.NumPage() {
		return nil, fmt.Errorf("page %d out of range 1-%d", pageNumber, doc.NumPage())
	}

	dpi := float64(renderDPI())
	return doc.ImagePNG(pageNumber-1, dpi)
}

// renderFitzPageHTML renders one page of a prepared (font-injected) EPUB/MOBI
// book to HTML. bookBytes must come from preparedFitzBookBytes.
func renderFitzPageHTML(bookBytes []byte, pageNumber int) (string, error) {
	fitzMu.Lock()
	defer fitzMu.Unlock()

	doc, err := fitz.NewFromMemory(bookBytes)
	if err != nil {
		return "", err
	}
	defer doc.Close()

	if pageNumber < 1 || pageNumber > doc.NumPage() {
		return "", fmt.Errorf("page %d out of range 1-%d", pageNumber, doc.NumPage())
	}

	return doc.HTML(pageNumber-1, true)
}

var embeddedImageSrc = regexp.MustCompile(`(?i)\ssrc="data:image/[^"]*"`)

// stripEmbeddedImageData drops MuPDF base64 image payloads from page HTML.
// They make every page several MB (covers especially) while the reader already
// paints a page PNG backdrop for visuals; keeping the src attribute empty would
// make browsers resolve it against the document URL, so remove it entirely.
func stripEmbeddedImageData(html string) string {
	return embeddedImageSrc.ReplaceAllString(html, "")
}

func decorateReaderPageHTML(htmlStr string) string {
	htmlStr = stripEmbeddedImageData(htmlStr)

	// MuPDF/fitz HTML places each line in absolutely-positioned <p> boxes. Native
	// browser selection maps empty gutters/margins to the wrong earlier text run.
	// We (1) make only line boxes selectable, (2) expand line hit targets to fill
	// gutters, and (3) re-anchor the selection focus to the nearest text while dragging.
	injections := `
<style>
/* Clean up html body for iframe rendering */
body {
	margin: 0;
	padding: 0;
	overflow: hidden;
	background-color: transparent !important;
	-webkit-user-select: none;
	user-select: none;
}
div[id^="page"] {
	transform-origin: top left;
	margin: 0 !important;
	box-shadow: none !important;
	-webkit-user-select: none;
	user-select: none;
}
/* Only real text runs participate in selection; empty page chrome cannot retarget it. */
div[id^="page"] p {
	-webkit-user-select: text;
	user-select: text;
	box-sizing: border-box;
}
</style>
<script>
function pageRoot() {
	return document.querySelector('div[id^="page"]');
}

function expandLineHitTargets() {
	var page = pageRoot();
	if (!page) return;
	var widthStr = page.style.width || '';
	var heightStr = page.style.height || '';
	var pageW = parseFloat(widthStr);
	var pageH = parseFloat(heightStr);
	if (!pageW) return;
	var unit = widthStr.indexOf('px') !== -1 ? 'px' : 'pt';
	// Keep original geometry once so repeated resize() calls do not compound padding.
	if (!page.getAttribute('data-hit-expanded')) {
		page.setAttribute('data-hit-expanded', '1');
		var seed = page.querySelectorAll('p');
		for (var s = 0; s < seed.length; s++) {
			var sp = seed[s];
			sp.setAttribute('data-orig-top', sp.style.top || '0');
			sp.setAttribute('data-orig-left', sp.style.left || '0');
			sp.setAttribute('data-orig-lh', sp.style.lineHeight || sp.style.getPropertyValue('line-height') || '12pt');
		}
	}
	var lines = Array.prototype.slice.call(page.querySelectorAll('p'));
	if (!lines.length) return;
	lines.sort(function (a, b) {
		var dy = (parseFloat(a.getAttribute('data-orig-top')) || 0) - (parseFloat(b.getAttribute('data-orig-top')) || 0);
		if (dy !== 0) return dy;
		return (parseFloat(a.getAttribute('data-orig-left')) || 0) - (parseFloat(b.getAttribute('data-orig-left')) || 0);
	});
	// Build distinct visual rows so same-top runs share one vertical band.
	var rows = [];
	var i, top, row;
	for (i = 0; i < lines.length; i++) {
		top = parseFloat(lines[i].getAttribute('data-orig-top')) || 0;
		if (!rows.length || top > rows[rows.length - 1].top + 0.5) {
			rows.push({ top: top, items: [lines[i]] });
		} else {
			rows[rows.length - 1].items.push(lines[i]);
		}
	}
	for (i = 0; i < rows.length; i++) {
		row = rows[i];
		var bandStart = i === 0 ? 0 : (rows[i - 1].top + row.top) / 2;
		var bandEnd;
		if (i + 1 < rows.length) {
			bandEnd = (row.top + rows[i + 1].top) / 2;
		} else if (pageH && pageH > row.top) {
			// Last row claims the entire bottom margin down to the page edge.
			bandEnd = pageH;
		} else {
			var lhFallback = parseFloat(row.items[0].getAttribute('data-orig-lh')) || 12;
			bandEnd = row.top + lhFallback * 1.5;
		}
		if (bandEnd <= bandStart) bandEnd = bandStart + 1;
		var k, p, left, origTop, padTop, padLeft;
		for (k = 0; k < row.items.length; k++) {
			p = row.items[k];
			origTop = parseFloat(p.getAttribute('data-orig-top')) || 0;
			left = parseFloat(p.getAttribute('data-orig-left')) || 0;
			padTop = Math.max(0, origTop - bandStart);
			padLeft = Math.max(0, left);
			// Cover full page width and the row's vertical band; padding keeps glyphs put.
			p.style.left = '0' + unit;
			p.style.top = bandStart + unit;
			p.style.width = pageW + unit;
			p.style.height = (bandEnd - bandStart) + unit;
			p.style.paddingLeft = padLeft + unit;
			p.style.paddingTop = padTop + unit;
			p.style.paddingRight = '0';
			p.style.paddingBottom = '0';
			p.style.margin = '0';
			p.style.boxSizing = 'border-box';
		}
	}
}

function resize() {
	var page = pageRoot();
	if (!page) return;
	var width = window.innerWidth;
	var widthStr = page.style.width;
	var scale = 1;
	if (widthStr.indexOf('pt') !== -1) {
		scale = width / (parseFloat(widthStr) * 1.33333);
	} else if (widthStr.indexOf('px') !== -1) {
		scale = width / parseFloat(widthStr);
	} else {
		scale = width / parseFloat(widthStr);
	}
	page.style.transform = 'scale(' + scale + ')';
	var heightStr = page.style.height;
	var pageHeight = parseFloat(heightStr);
	if (heightStr.indexOf('pt') !== -1) {
		pageHeight *= 1.33333;
	}
	var computedHeight = pageHeight * scale;
	document.body.style.height = computedHeight + 'px';
	window.parent.postMessage({ type: 'ebook-reader-page-height', height: computedHeight }, '*');
	expandLineHitTargets();
}
window.addEventListener('resize', resize);
window.addEventListener('DOMContentLoaded', resize);
setTimeout(resize, 0);

(function installSelectionStabilizer() {
	var selecting = false;
	var anchorNode = null;
	var anchorOffset = 0;
	var lastX = 0;
	var lastY = 0;
	var correcting = false;
	var raf = 0;

	function caretRangeAt(x, y) {
		if (document.caretRangeFromPoint) {
			try { return document.caretRangeFromPoint(x, y); } catch (e) {}
		}
		if (document.caretPositionFromPoint) {
			var pos = document.caretPositionFromPoint(x, y);
			if (!pos || !pos.offsetNode) return null;
			var r = document.createRange();
			r.setStart(pos.offsetNode, pos.offset);
			r.collapse(true);
			return r;
		}
		return null;
	}

	function pointNearRange(range, x, y, pad) {
		if (!range) return false;
		var rects = range.getClientRects();
		var i, rect, dx, dy;
		if (rects && rects.length) {
			for (i = 0; i < rects.length; i++) {
				rect = rects[i];
				if (rect.width === 0 && rect.height === 0) continue;
				dx = 0;
				dy = 0;
				if (x < rect.left) dx = rect.left - x;
				else if (x > rect.right) dx = x - rect.right;
				if (y < rect.top) dy = rect.top - y;
				else if (y > rect.bottom) dy = y - rect.bottom;
				if (dx <= pad && dy <= pad) return true;
			}
			return false;
		}
		// Collapsed carets often have empty client rects; use the text parent box only
		// as a weak signal, with a tighter pad, to avoid accepting far-away jumps.
		var node = range.startContainer;
		if (node && node.nodeType === 3) node = node.parentElement;
		if (!node || !node.getBoundingClientRect) return false;
		rect = node.getBoundingClientRect();
		if (!rect) return false;
		dx = 0;
		dy = 0;
		if (x < rect.left) dx = rect.left - x;
		else if (x > rect.right) dx = x - rect.right;
		if (y < rect.top) dy = rect.top - y;
		else if (y > rect.bottom) dy = y - rect.bottom;
		return dx <= pad && dy <= pad;
	}

	function offsetAtX(textNode, x, len) {
		var lo = 0;
		var hi = len;
		while (lo < hi) {
			var mid = (lo + hi) >> 1;
			var probe = document.createRange();
			probe.setStart(textNode, mid);
			probe.setEnd(textNode, Math.min(mid + 1, len));
			var rect = probe.getBoundingClientRect();
			if (!rect || (rect.width === 0 && rect.height === 0)) {
				if (mid < hi) lo = mid + 1;
				else break;
				continue;
			}
			if (rect.left + rect.width / 2 < x) lo = mid + 1;
			else hi = mid;
		}
		return lo;
	}

	function nearestTextRange(x, y) {
		var root = pageRoot();
		if (!root) return null;
		var walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
			acceptNode: function (n) {
				return n.nodeValue && n.nodeValue.length
					? NodeFilter.FILTER_ACCEPT
					: NodeFilter.FILTER_REJECT;
			}
		});
		var bestNode = null;
		var bestOffset = 0;
		var bestScore = Infinity;
		var node;
		while ((node = walker.nextNode())) {
			var full = document.createRange();
			full.selectNodeContents(node);
			var rects = full.getClientRects();
			if (!rects || !rects.length) continue;
			var len = node.nodeValue.length;
			var i, rect, dx, dy, score, onLine;
			for (i = 0; i < rects.length; i++) {
				rect = rects[i];
				if (rect.width === 0 && rect.height === 0) continue;
				dx = 0;
				dy = 0;
				if (x < rect.left) dx = rect.left - x;
				else if (x > rect.right) dx = x - rect.right;
				if (y < rect.top) dy = rect.top - y;
				else if (y > rect.bottom) dy = y - rect.bottom;
				onLine = y >= rect.top - 3 && y <= rect.bottom + 3;
				// Prefer the same visual line heavily so gutter drags stay on-line.
				score = onLine ? dx * dx : (dy * dy * 100 + dx * dx);
				if (score < bestScore) {
					bestScore = score;
					bestNode = node;
					if (x <= rect.left) bestOffset = 0;
					else if (x >= rect.right) bestOffset = len;
					else bestOffset = offsetAtX(node, x, len);
				}
			}
		}
		if (!bestNode) return null;
		var out = document.createRange();
		out.setStart(bestNode, Math.min(bestOffset, bestNode.nodeValue.length));
		out.collapse(true);
		return out;
	}

	function clampToPage(x, y) {
		var root = pageRoot();
		if (!root) return { x: x, y: y };
		var rect = root.getBoundingClientRect();
		if (!rect || !rect.width || !rect.height) return { x: x, y: y };
		// Keep the probe inside the scaled page box (esp. bottom/right edges).
		var cx = Math.min(rect.right - 1, Math.max(rect.left + 1, x));
		var cy = Math.min(rect.bottom - 1, Math.max(rect.top + 1, y));
		return { x: cx, y: cy };
	}

	function resolveFocus(x, y) {
		var pt = clampToPage(x, y);
		x = pt.x;
		y = pt.y;
		var native = caretRangeAt(x, y);
		// Tight pad: native caret over empty space often "snaps" to distant runs.
		if (native && pointNearRange(native, x, y, 18)) return native;
		return nearestTextRange(x, y) || native;
	}

	function applySelection(focusRange) {
		if (!anchorNode || !focusRange || !focusRange.startContainer) return;
		var sel = window.getSelection();
		if (!sel) return;
		try {
			var a = document.createRange();
			a.setStart(anchorNode, anchorOffset);
			a.collapse(true);
			var range = document.createRange();
			if (a.compareBoundaryPoints(Range.START_TO_START, focusRange) <= 0) {
				range.setStart(anchorNode, anchorOffset);
				range.setEnd(focusRange.startContainer, focusRange.startOffset);
			} else {
				range.setStart(focusRange.startContainer, focusRange.startOffset);
				range.setEnd(anchorNode, anchorOffset);
			}
			correcting = true;
			sel.removeAllRanges();
			sel.addRange(range);
		} catch (e) {
		} finally {
			correcting = false;
		}
	}

	function scheduleCorrect() {
		if (raf) return;
		raf = window.requestAnimationFrame(function () {
			raf = 0;
			if (!selecting || !anchorNode) return;
			var focus = resolveFocus(lastX, lastY);
			if (focus) applySelection(focus);
		});
	}

	function onPointerDown(e) {
		if (e.button !== 0) return;
		selecting = true;
		lastX = e.clientX;
		lastY = e.clientY;
		var focus = resolveFocus(e.clientX, e.clientY);
		if (focus) {
			anchorNode = focus.startContainer;
			anchorOffset = focus.startOffset;
		} else {
			anchorNode = null;
		}
	}

	function onPointerMove(e) {
		if (!selecting || !anchorNode) return;
		lastX = e.clientX;
		lastY = e.clientY;
		// Keep correcting after the browser's own selection update in this frame.
		scheduleCorrect();
	}

	function onPointerUp() {
		selecting = false;
		if (raf) {
			window.cancelAnimationFrame(raf);
			raf = 0;
		}
	}

	function onSelectionChange() {
		if (correcting || !selecting || !anchorNode) return;
		scheduleCorrect();
	}

	document.addEventListener('mousedown', onPointerDown, true);
	document.addEventListener('mousemove', onPointerMove, true);
	document.addEventListener('mouseup', onPointerUp, true);
	document.addEventListener('selectionchange', onSelectionChange);
	window.addEventListener('blur', onPointerUp);
})();
</script>
`

	if idx := strings.Index(strings.ToLower(htmlStr), "</head>"); idx >= 0 {
		return htmlStr[:idx] + injections + htmlStr[idx:]
	}
	return injections + htmlStr
}

func parseBook(app core.App, svc *pdfService, bookID string) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("Recovered from panic in parseBook: %v", r)
			if record, err := app.FindRecordById("books", bookID); err == nil {
				markParseFailed(app, record, fmt.Errorf("panic in parseBook: %v", r))
			}
		}
	}()

	record, err := app.FindRecordById("books", bookID)
	if err != nil {
		return
	}
	record.Set("parse_status", "processing")
	record.Set("parse_error", "")
	_ = app.Save(record)

	bookBytes, err := recordPDFBytes(app, record)
	if err != nil {
		markParseFailed(app, record, err)
		return
	}

	filename := record.GetString("file")
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".epub" || ext == ".mobi" {
		err = parseFitzBook(app, bookBytes, record, ext)
	} else {
		err = svc.withParsedDocument(bookBytes, func(instance pdfium.Pdfium, docRef any, pageCount int) error {
			bookmarks, bookmarksErr := instance.GetBookmarks(&requests.GetBookmarks{Document: docRef.(requests.PageByIndex).Document})
			if bookmarksErr == nil && bookmarks != nil {
				record.Set("toc", flattenBookmarks(bookmarks.Bookmarks, 1))
			}

			pagesCollection, err := app.FindCollectionByNameOrId("book_pages")
			if err != nil {
				return err
			}
			for i := 0; i < pageCount; i++ {
				pageReq := requests.Page{ByIndex: &requests.PageByIndex{Document: docRef.(requests.PageByIndex).Document, Index: i}}
				text, _ := instance.GetPageText(&requests.GetPageText{Page: pageReq})
				size, _ := instance.GetPageSize(&requests.GetPageSize{Page: pageReq})
				pageRecord := core.NewRecord(pagesCollection)
				pageRecord.Set("book", record.Id)
				pageRecord.Set("page_number", i+1)
				if text != nil {
					pageRecord.Set("text", text.Text)
				}
				if size != nil {
					pageRecord.Set("width", size.Width)
					pageRecord.Set("height", size.Height)
				}
				if err := app.Save(pageRecord); err != nil {
					return err
				}
			}
			record.Set("page_count", pageCount)
			record.Set("parse_status", "completed")
			return app.Save(record)
		})
	}
	if err != nil {
		markParseFailed(app, record, err)
	}
}

func (s *pdfService) withParsedDocument(pdfBytes []byte, fn func(pdfium.Pdfium, any, int) error) error {
	instance, err := s.pool.GetInstance(30 * time.Second)
	if err != nil {
		return err
	}
	defer instance.Close()
	doc, err := instance.OpenDocument(&requests.OpenDocument{File: &pdfBytes})
	if err != nil {
		return err
	}
	defer instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return err
	}
	return fn(instance, requests.PageByIndex{Document: doc.Document}, count.PageCount)
}

func deleteBookChildren(app core.App, bookID string) error {
	for _, collection := range []string{"book_pages", "bookmarks", "notes", "reading_records"} {
		records, err := app.FindRecordsByFilter(collection, `book = "`+bookID+`"`, "", 0, 0)
		if err != nil {
			return err
		}
		for _, record := range records {
			if err := app.Delete(record); err != nil {
				return err
			}
		}
	}
	return nil
}

func markParseFailed(app core.App, record *core.Record, err error) {
	record.Set("parse_status", "failed")
	record.Set("parse_error", err.Error())
	_ = app.Save(record)
}

func renderPagePNG(app core.App, svc *pdfService, book *core.Record, pageNumber int) ([]byte, error) {
	pdfBytes, err := recordPDFBytes(app, book)
	if err != nil {
		return nil, err
	}
	var out []byte
	err = svc.withParsedDocument(pdfBytes, func(instance pdfium.Pdfium, docRef any, pageCount int) error {
		if pageNumber < 1 || pageNumber > pageCount {
			return fmt.Errorf("page %d out of range 1-%d", pageNumber, pageCount)
		}
		resp, err := instance.RenderPageInDPI(&requests.RenderPageInDPI{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: docRef.(requests.PageByIndex).Document, Index: pageNumber - 1}}, DPI: renderDPI(), RenderFlags: enums.FPDF_RENDER_FLAG_REVERSE_BYTE_ORDER})
		if err != nil {
			return err
		}
		defer resp.Cleanup()
		buf := bytes.NewBuffer(nil)
		if err := png.Encode(buf, resp.Result.Image); err != nil {
			return err
		}
		out = buf.Bytes()
		return nil
	})
	return out, err
}

type pageIllustration struct {
	Top    float64 `json:"top"`
	Left   float64 `json:"left"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Src    string  `json:"src"`
}

func bitmapPNG(instance pdfium.Pdfium, bitmap responses.FPDFImageObj_GetRenderedBitmap) ([]byte, int, int, error) {
	format, err := instance.FPDFBitmap_GetFormat(&requests.FPDFBitmap_GetFormat{Bitmap: bitmap.Bitmap})
	if err != nil {
		return nil, 0, 0, err
	}
	width, err := instance.FPDFBitmap_GetWidth(&requests.FPDFBitmap_GetWidth{Bitmap: bitmap.Bitmap})
	if err != nil {
		return nil, 0, 0, err
	}
	height, err := instance.FPDFBitmap_GetHeight(&requests.FPDFBitmap_GetHeight{Bitmap: bitmap.Bitmap})
	if err != nil {
		return nil, 0, 0, err
	}
	stride, err := instance.FPDFBitmap_GetStride(&requests.FPDFBitmap_GetStride{Bitmap: bitmap.Bitmap})
	if err != nil {
		return nil, 0, 0, err
	}
	buffer, err := instance.FPDFBitmap_GetBuffer(&requests.FPDFBitmap_GetBuffer{Bitmap: bitmap.Bitmap})
	if err != nil {
		return nil, 0, 0, err
	}

	channels := 4
	if format.Format == enums.FPDF_BITMAP_FORMAT_GRAY {
		channels = 1
	} else if format.Format == enums.FPDF_BITMAP_FORMAT_BGR {
		channels = 3
	}
	if width.Width < 1 || height.Height < 1 || stride.Stride < width.Width*channels || len(buffer.Buffer) < stride.Stride*height.Height {
		return nil, 0, 0, fmt.Errorf("invalid illustration bitmap")
	}

	img := image.NewNRGBA(image.Rect(0, 0, width.Width, height.Height))
	for y := 0; y < height.Height; y++ {
		for x := 0; x < width.Width; x++ {
			offset := y*stride.Stride + x*channels
			pixel := color.NRGBA{A: 255}
			if channels == 1 {
				pixel.R, pixel.G, pixel.B = buffer.Buffer[offset], buffer.Buffer[offset], buffer.Buffer[offset]
			} else {
				pixel.B, pixel.G, pixel.R = buffer.Buffer[offset], buffer.Buffer[offset+1], buffer.Buffer[offset+2]
				if format.Format == enums.FPDF_BITMAP_FORMAT_BGRA {
					pixel.A = buffer.Buffer[offset+3]
				}
			}
			img.SetNRGBA(x, y, pixel)
		}
	}
	out := bytes.NewBuffer(nil)
	if err := png.Encode(out, img); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), width.Width, height.Height, nil
}

func extractPageIllustrations(svc *pdfService, pdfBytes []byte, pageNumber int) ([]pageIllustration, error) {
	illustrations := []pageIllustration{}
	err := svc.withParsedDocument(pdfBytes, func(instance pdfium.Pdfium, docRef any, pageCount int) error {
		if pageNumber < 1 || pageNumber > pageCount {
			return fmt.Errorf("page %d out of range 1-%d", pageNumber, pageCount)
		}
		document := docRef.(requests.PageByIndex).Document
		page := requests.Page{ByIndex: &requests.PageByIndex{Document: document, Index: pageNumber - 1}}
		pageSize, err := instance.GetPageSize(&requests.GetPageSize{Page: page})
		if err != nil {
			return err
		}
		count, err := instance.FPDFPage_CountObjects(&requests.FPDFPage_CountObjects{Page: page})
		if err != nil {
			return err
		}
		for index := 0; index < count.Count; index++ {
			object, err := instance.FPDFPage_GetObject(&requests.FPDFPage_GetObject{Page: page, Index: index})
			if err != nil {
				continue
			}
			objectType, err := instance.FPDFPageObj_GetType(&requests.FPDFPageObj_GetType{PageObject: object.PageObject})
			if err != nil || objectType.Type != enums.FPDF_PAGEOBJ_IMAGE {
				continue
			}
			bounds, err := instance.FPDFPageObj_GetBounds(&requests.FPDFPageObj_GetBounds{PageObject: object.PageObject})
			if err != nil || bounds.Right-bounds.Left < 20 || bounds.Top-bounds.Bottom < 20 {
				continue
			}
			var imageBytes []byte
			var mimeType string
			var width, height int
			raw, rawErr := instance.FPDFImageObj_GetImageDataRaw(&requests.FPDFImageObj_GetImageDataRaw{ImageObject: object.PageObject})
			pixelSize, sizeErr := instance.FPDFImageObj_GetImagePixelSize(&requests.FPDFImageObj_GetImagePixelSize{ImageObject: object.PageObject})
			if rawErr == nil && sizeErr == nil {
				mimeType = http.DetectContentType(raw.Data)
				if strings.HasPrefix(mimeType, "image/") {
					imageBytes = raw.Data
					width, height = int(pixelSize.Width), int(pixelSize.Height)
				}
			}
			if len(imageBytes) == 0 {
				bitmap, err := instance.FPDFImageObj_GetRenderedBitmap(&requests.FPDFImageObj_GetRenderedBitmap{Document: document, Page: page, ImageObject: object.PageObject})
				if err != nil {
					continue
				}
				imageBytes, width, height, err = bitmapPNG(instance, *bitmap)
				_, _ = instance.FPDFBitmap_Destroy(&requests.FPDFBitmap_Destroy{Bitmap: bitmap.Bitmap})
				if err != nil {
					continue
				}
				mimeType = "image/png"
			}
			if width < 32 || height < 32 {
				continue
			}
			top := (pageSize.Height - float64(bounds.Top)) / pageSize.Height
			left := float64(bounds.Left) / pageSize.Width
			boxWidth := (float64(bounds.Right) - float64(bounds.Left)) / pageSize.Width
			boxHeight := (float64(bounds.Top) - float64(bounds.Bottom)) / pageSize.Height
			illustrations = append(illustrations, pageIllustration{
				Top:    max(0, min(1, top)),
				Left:   max(0, min(1, left)),
				Width:  max(0, min(1, boxWidth)),
				Height: max(0, min(1, boxHeight)),
				Src:    "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(imageBytes),
			})
		}
		return nil
	})
	return illustrations, err
}

func renderPageIllustrations(app core.App, svc *pdfService, book *core.Record, pageNumber int) ([]pageIllustration, error) {
	pdfBytes, err := recordPDFBytes(app, book)
	if err != nil {
		return nil, err
	}
	return extractPageIllustrations(svc, pdfBytes, pageNumber)
}

func authTokenFromHTTPRequest(req *http.Request) string {
	authorization := strings.TrimSpace(req.Header.Get("Authorization"))
	if len(authorization) > len("Bearer ") && strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
		return strings.TrimSpace(authorization[len("Bearer "):])
	}
	return req.URL.Query().Get("token")
}

func authTokenFromRequest(re *core.RequestEvent) string {
	return authTokenFromHTTPRequest(re.Request)
}

// authorizedBookPage resolves the shared page-route gate: auth token → book
// lookup → ownership → page number. The error returns preserve each route's
// historical response semantics.
func authorizedBookPage(app core.App, re *core.RequestEvent) (*core.Record, int, error) {
	token := authTokenFromRequest(re)
	if token == "" {
		return nil, 0, re.UnauthorizedError("missing auth token", nil)
	}
	auth, err := app.FindAuthRecordByToken(token, core.TokenTypeAuth)
	if err != nil {
		return nil, 0, re.UnauthorizedError("invalid auth token", nil)
	}
	book, err := app.FindRecordById("books", re.Request.PathValue("id"))
	if err != nil {
		return nil, 0, re.NotFoundError("book not found", nil)
	}
	if book.GetString("user") != auth.Id {
		return nil, 0, re.ForbiddenError("not your book", nil)
	}
	pageNumber, err := strconv.Atoi(re.Request.PathValue("page"))
	if err != nil {
		return nil, 0, re.BadRequestError("invalid page", nil)
	}
	return book, pageNumber, nil
}

func registerRoutes(app core.App, svc *pdfService) {
	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		// Note: /api/health is provided by PocketBase's built-in health API
		// (apis.bindHealthApi) — it returns 200 for the frontend heartbeat probe
		// (src/services/http.ts) and `task status`. No custom route needed.

		e.Router.GET("/metrics", func(re *core.RequestEvent) error {
			re.Response.Header().Set("Content-Type", "text/plain; version=0.0.4")
			return re.String(http.StatusOK, fmt.Sprintf(
				"# HELP ebook_reader_up Whether the ebook reader process is serving requests.\n"+
					"# TYPE ebook_reader_up gauge\n"+
					"ebook_reader_up{app=\"ebook_reader_uzqw\"} 1\n"+
					"# HELP ebook_reader_metrics_timestamp_seconds Unix timestamp when this scrape response was generated.\n"+
					"# TYPE ebook_reader_metrics_timestamp_seconds gauge\n"+
					"ebook_reader_metrics_timestamp_seconds{app=\"ebook_reader_uzqw\"} %d\n",
				time.Now().Unix(),
			))
		})

		registerMCP(app, e)
		registerTokenRoutes(app, e)
		registerAIRoutes(app, e)
		registerGuestRoutes(app, e)

		e.Router.GET("/api/books/{id}/pages/{page}/image", func(re *core.RequestEvent) error {
			book, pageNumber, err := authorizedBookPage(app, re)
			if err != nil {
				return err
			}
			if book.GetString("parse_status") != "completed" {
				return re.BadRequestError("book parsing is not completed", nil)
			}

			filename := book.GetString("file")
			ext := strings.ToLower(filepath.Ext(filename))
			var pngBytes []byte
			if ext == ".epub" || ext == ".mobi" {
				bookBytes, err := preparedFitzBookBytes(app, book, ext)
				if err != nil {
					return re.InternalServerError(err.Error(), nil)
				}
				pngBytes, err = renderFitzPagePNG(bookBytes, pageNumber)
				if err != nil {
					return re.InternalServerError(err.Error(), nil)
				}
			} else {
				pngBytes, err = renderPagePNG(app, svc, book, pageNumber)
				if err != nil {
					return re.InternalServerError(err.Error(), nil)
				}
			}
			return re.Blob(http.StatusOK, "image/png", pngBytes)
		})

		e.Router.GET("/api/books/{id}/pages/{page}/illustrations", func(re *core.RequestEvent) error {
			book, pageNumber, err := authorizedBookPage(app, re)
			if err != nil {
				return err
			}
			if strings.ToLower(filepath.Ext(book.GetString("file"))) != ".pdf" {
				return re.JSON(http.StatusOK, []pageIllustration{})
			}
			illustrations, err := renderPageIllustrations(app, svc, book, pageNumber)
			if err != nil {
				return re.InternalServerError(err.Error(), nil)
			}
			return re.JSON(http.StatusOK, illustrations)
		})

		e.Router.GET("/api/books/{id}/pages/{page}/html", func(re *core.RequestEvent) error {
			book, pageNumber, err := authorizedBookPage(app, re)
			if err != nil {
				return err
			}
			if book.GetString("parse_status") != "completed" {
				return re.BadRequestError("book parsing is not completed", nil)
			}
			filename := book.GetString("file")
			ext := strings.ToLower(filepath.Ext(filename))
			bookBytes, err := preparedFitzBookBytes(app, book, ext)
			if err != nil {
				return re.InternalServerError(err.Error(), nil)
			}

			htmlStr, err := renderFitzPageHTML(bookBytes, pageNumber)
			if err != nil {
				return re.InternalServerError(err.Error(), nil)
			}
			re.Response.Header().Set("Cache-Control", "no-store")
			return re.Blob(http.StatusOK, "text/html; charset=utf-8", []byte(decorateReaderPageHTML(htmlStr)))
		})

		e.Router.GET("/api/fonts/{filename}", func(re *core.RequestEvent) error {
			filename := re.Request.PathValue("filename")
			isUnhashed := filename == "DroidSansFallback.ttf"
			isHashed := strings.HasPrefix(filename, "DroidSansFallback.") && strings.HasSuffix(filename, ".ttf")
			if !isUnhashed && !isHashed {
				return re.NotFoundError("font file not found", nil)
			}
			fontPath := cjkRenderFontPath()
			if fontPath == "" {
				return re.NotFoundError("font file not found", nil)
			}
			return serveCachedFont(re, fontPath)
		})

		publicDir := os.Getenv("PUBLIC_DIR")
		if publicDir == "" {
			publicDir = filepath.Join("..", "dist")
		}
		if info, err := os.Stat(publicDir); err == nil && info.IsDir() {
			e.Router.GET("/{path...}", apis.Static(os.DirFS(publicDir), true))
		}
		return e.Next()
	})
}

// registerHooks binds the books collection lifecycle hooks. It lives outside
// main() so tests can exercise the same bindings.
func registerHooks(app core.App, svc *pdfService) {
	app.OnRecordAfterCreateSuccess("books").BindFunc(func(e *core.RecordEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		if svc == nil || e.Record.GetString("parse_status") == "completed" {
			return nil
		}
		go parseBook(app, svc, e.Record.Id)
		return nil
	})

	// Single registration: the request hook wraps the whole API delete (children
	// cleanup + book row) in one transaction, and blocks the delete on failure.
	// A second OnRecordDelete handler would re-run cleanup per child delete.
	app.OnRecordDeleteRequest("books").BindFunc(func(e *core.RecordRequestEvent) error {
		if err := deleteBookChildren(app, e.Record.Id); err != nil {
			return err
		}
		return e.Next()
	})
}

func main() {
	app := pocketbase.New()
	app.OnBootstrap().BindFunc(func(e *core.BootstrapEvent) error {
		if err := e.Next(); err != nil {
			return err
		}
		return ensureSchema(e.App)
	})

	svc, err := newPDFService()
	if err != nil {
		log.Fatal(err)
	}
	defer svc.close()

	registerHooks(app, svc)
	registerRoutes(app, svc)

	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}
