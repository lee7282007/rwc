// Package doctext reads the text out of documents for the 文档检索 plugin
// (rwc 文档区与 LLM Wiki 设计, 2026-12-08): Word, PowerPoint and Excel
// files (docx, pptx, xlsx) by their XML, in Go; PDFs with a text layer;
// plain text in UTF-8 or GB18030; and, where macOS's textutil is there, old
// Word (doc), RTF and OpenDocument text. Scans and image-only PDFs have no
// text: OCR is not part of it.
package doctext

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
	"github.com/lee7282007/rwc/server/model"
	"golang.org/x/text/encoding/simplifiedchinese"
)

var off atomic.Bool

// SetEnabled switches 文档检索 on or off. Off, no text is read and the
// search tools only match names.
func SetEnabled(on bool) { off.Store(!on) }

// Enabled reports whether 文档检索 is on.
func Enabled() bool { return !off.Load() }

// OffMessage is what a caller is told while it is off.
const OffMessage = "文档检索插件没有打开：到电脑上 rwc 的「设置 › 插件」里打开"

const (
	// MaxFileBytes: bigger files are not read.
	MaxFileBytes = 100 << 20
	// MaxTextBytes: the text kept per document; the rest is cut.
	MaxTextBytes = 2 << 20
	// pdfTimeout bounds one PDF, which a broken file could make run long.
	pdfTimeout = 90 * time.Second
	// zipPartMax bounds one XML part of an Office file once unpacked.
	zipPartMax = 64 << 20
)

// Supported reports whether files with extension ext (lower case, no dot)
// can be read on this computer.
func Supported(ext string) bool {
	switch ext {
	case "docx", "pptx", "xlsx", "pdf", "txt", "md", "markdown", "csv", "tsv", "log", "json":
		return true
	case "doc", "rtf", "odt", "html", "htm":
		return hasTextutil()
	}
	return false
}

func hasTextutil() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	_, err := exec.LookPath("textutil")
	return err == nil
}

// Extract reads the text of the file at path, whose extension is ext. It
// returns the text and its state (model.DocText*); the error says why a
// failed one failed.
func Extract(ctx context.Context, path, ext string) (string, string, error) {
	if !Supported(ext) {
		return "", model.DocTextUnsupported, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", model.DocTextFailed, err
	}
	if info.Size() > MaxFileBytes {
		return "", model.DocTextUnsupported, fmt.Errorf("file over %d MB", MaxFileBytes>>20)
	}
	var text string
	switch ext {
	case "docx":
		text, err = officeText(path, docxParts, "p")
	case "pptx":
		text, err = officeText(path, pptxParts, "p")
	case "xlsx":
		text, err = xlsxText(path)
	case "pdf":
		text, err = pdfText(ctx, path)
	case "doc", "rtf", "odt", "html", "htm":
		text, err = textutil(ctx, path)
	default:
		text, err = plainText(path)
	}
	if err != nil {
		return "", model.DocTextFailed, err
	}
	text, cut := tidy(text)
	switch {
	case text == "":
		return "", model.DocTextNone, nil
	case cut:
		return text, model.DocTextTruncated, nil
	}
	return text, model.DocTextOK, nil
}

var blankRuns = regexp.MustCompile(`\n[ \t\x{3000}]*\n(?:[ \t\x{3000}]*\n)+`)

// tidy drops runs of blank lines, trims, and cuts at MaxTextBytes on a
// character boundary.
func tidy(s string) (string, bool) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	s = blankRuns.ReplaceAllString(s, "\n\n")
	s = strings.TrimSpace(s)
	if len(s) <= MaxTextBytes {
		return s, false
	}
	cut := MaxTextBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// --- Office Open XML ---

var docxParts = regexp.MustCompile(`^word/(document|footnotes|endnotes)\.xml$`)
var pptxParts = regexp.MustCompile(`^ppt/slides/slide(\d+)\.xml$`)

// officeText reads the text runs (<w:t>, <a:t>) of the zip parts whose names
// match parts, in part order (slides by number), a new line after each
// paragraph (local name para), a tab for <w:tab>.
func officeText(path string, parts *regexp.Regexp, para string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	var files []*zip.File
	for _, f := range zr.File {
		if parts.MatchString(f.Name) {
			files = append(files, f)
		}
	}
	sort.Slice(files, func(i, j int) bool { return partOrder(files[i].Name) < partOrder(files[j].Name) })
	var b strings.Builder
	for _, f := range files {
		if err := xmlText(f, para, &b); err != nil {
			return "", err
		}
		b.WriteString("\n\n")
		if b.Len() > MaxTextBytes {
			break
		}
	}
	return b.String(), nil
}

var partNumber = regexp.MustCompile(`(\d+)\.xml$`)

// partOrder sorts word/document.xml before its notes and slide2 before slide10.
func partOrder(name string) int {
	if strings.HasSuffix(name, "document.xml") {
		return -1
	}
	if m := partNumber.FindStringSubmatch(name); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 1 << 30
}

func xmlText(f *zip.File, para string, b *strings.Builder) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, zipPartMax))
	inText := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case para:
				b.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				b.Write(t)
			}
		}
	}
}

var sheetParts = regexp.MustCompile(`^xl/worksheets/sheet(\d+)\.xml$`)

// xlsxText reads every sheet, a line per row, cells split by tabs; shared
// strings are looked up, numbers are kept as written.
func xlsxText(path string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	var shared []string
	var sheets []*zip.File
	for _, f := range zr.File {
		switch {
		case f.Name == "xl/sharedStrings.xml":
			if shared, err = sharedStrings(f); err != nil {
				return "", err
			}
		case sheetParts.MatchString(f.Name):
			sheets = append(sheets, f)
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return partOrder(sheets[i].Name) < partOrder(sheets[j].Name) })
	var b strings.Builder
	for _, f := range sheets {
		if err := sheetText(f, shared, &b); err != nil {
			return "", err
		}
		b.WriteString("\n\n")
		if b.Len() > MaxTextBytes {
			break
		}
	}
	return b.String(), nil
}

func sharedStrings(f *zip.File) ([]string, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, zipPartMax))
	var out []string
	var cur strings.Builder
	inT, inRPh := false, false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				cur.Reset()
			case "t":
				inT = true
			case "rPh": // phonetic hints repeat the text
				inRPh = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				out = append(out, cur.String())
			case "t":
				inT = false
			case "rPh":
				inRPh = false
			}
		case xml.CharData:
			if inT && !inRPh {
				cur.Write(t)
			}
		}
	}
}

func sheetText(f *zip.File, shared []string, b *strings.Builder) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	dec := xml.NewDecoder(io.LimitReader(rc, zipPartMax))
	var cellType string
	var val strings.Builder
	inV, inT := false, false
	cells := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				cells = 0
			case "c":
				cellType = ""
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
				val.Reset()
			case "v":
				inV = true
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				s := val.String()
				if cellType == "s" {
					if i, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && i >= 0 && i < len(shared) {
						s = shared[i]
					}
				}
				if s = strings.TrimSpace(s); s != "" {
					if cells > 0 {
						b.WriteByte('\t')
					}
					b.WriteString(s)
					cells++
				}
			case "row":
				if cells > 0 {
					b.WriteByte('\n')
				}
				if b.Len() > MaxTextBytes {
					return nil
				}
			}
		case xml.CharData:
			if inV || inT {
				val.Write(t)
			}
		}
	}
}

// --- PDF ---

func pdfText(ctx context.Context, path string) (string, error) {
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("pdf: %v", r)}
			}
		}()
		f, r, err := pdf.Open(path)
		if err != nil {
			ch <- result{err: err}
			return
		}
		defer f.Close()
		var b strings.Builder
		for i := 1; i <= r.NumPage(); i++ {
			p := r.Page(i)
			if p.V.IsNull() {
				continue
			}
			rows, err := p.GetTextByRow()
			if err != nil {
				continue
			}
			for _, row := range rows {
				for _, w := range row.Content {
					b.WriteString(w.S)
				}
				b.WriteByte('\n')
			}
			b.WriteString("\n")
			if b.Len() > MaxTextBytes {
				break
			}
		}
		ch <- result{text: b.String()}
	}()
	ctx, cancel := context.WithTimeout(ctx, pdfTimeout)
	defer cancel()
	select {
	case r := <-ch:
		return r.text, r.err
	case <-ctx.Done():
		return "", fmt.Errorf("pdf: took longer than %s", pdfTimeout)
	}
}

// --- textutil (macOS) ---

func textutil(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "textutil", "-convert", "txt", "-encoding", "UTF-8", "-stdout", path)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("textutil: %w", err)
	}
	return out.String(), nil
}

// --- plain text ---

func plainText(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+4))
	if err != nil {
		return "", err
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if isUTF8(raw) {
		return strings.ToValidUTF8(string(raw), ""), nil
	}
	// Not UTF-8: Chinese text files from Windows are GBK, which GB18030 covers.
	out, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw)
	if err != nil {
		return strings.ToValidUTF8(string(raw), ""), nil
	}
	return string(out), nil
}

// isUTF8 is utf8.Valid, allowing one character cut short at the end (the
// read stops at the size limit).
func isUTF8(raw []byte) bool {
	for cut := 0; cut <= 3 && cut <= len(raw); cut++ {
		if utf8.Valid(raw[:len(raw)-cut]) {
			return true
		}
	}
	return false
}
