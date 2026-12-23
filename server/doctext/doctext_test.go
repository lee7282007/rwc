package doctext

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lee7282007/rwc/server/model"
	"golang.org/x/text/encoding/simplifiedchinese"
)

func writeZip(t *testing.T, name string, parts map[string]string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, body := range parts {
		w, _ := zw.Create(n)
		w.Write([]byte(body))
	}
	zw.Close()
	f.Close()
	return p
}

func TestDocx(t *testing.T) {
	p := writeZip(t, "a.docx", map[string]string{
		"word/document.xml": `<w:document xmlns:w="w"><w:body>
			<w:p><w:r><w:t>古籍</w:t></w:r><w:r><w:t xml:space="preserve"> OCR 方案</w:t></w:r></w:p>
			<w:p><w:r><w:t>第二段</w:t><w:tab/><w:t>表格</w:t></w:r></w:p></w:body></w:document>`,
		"word/styles.xml": `<w:styles xmlns:w="w"><w:t>不该出现</w:t></w:styles>`,
	})
	text, status, err := Extract(context.Background(), p, "docx")
	if err != nil || status != model.DocTextOK {
		t.Fatalf("status %s %v", status, err)
	}
	if text != "古籍 OCR 方案\n第二段\t表格" {
		t.Fatalf("text = %q", text)
	}
}

func TestPptxSlidesInOrder(t *testing.T) {
	p := writeZip(t, "a.pptx", map[string]string{
		"ppt/slides/slide10.xml": `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>十</a:t></a:r></a:p></p:sld>`,
		"ppt/slides/slide2.xml":  `<p:sld xmlns:a="a" xmlns:p="p"><a:p><a:r><a:t>二</a:t></a:r></a:p></p:sld>`,
	})
	text, _, err := Extract(context.Background(), p, "pptx")
	if err != nil || text != "二\n\n十" {
		t.Fatalf("text = %q %v", text, err)
	}
}

func TestXlsx(t *testing.T) {
	p := writeZip(t, "a.xlsx", map[string]string{
		"xl/sharedStrings.xml": `<sst><si><t>姓名</t></si><si><r><t>张</t></r><r><t>三</t></r><rPh><t>zhang</t></rPh></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData>
			<row><c t="s"><v>0</v></c><c><v>42</v></c></row>
			<row><c t="s"><v>1</v></c><c t="inlineStr"><is><t>备注</t></is></c></row>
			<row><c><v></v></c></row></sheetData></worksheet>`,
	})
	text, _, err := Extract(context.Background(), p, "xlsx")
	if err != nil || text != "姓名\t42\n张三\t备注" {
		t.Fatalf("text = %q %v", text, err)
	}
}

func TestPlainTextGBK(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().String("中文说明，GBK 编码的文本。")
	p := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(p, []byte(gbk), 0o644)
	text, _, err := Extract(context.Background(), p, "txt")
	if err != nil || text != "中文说明，GBK 编码的文本。" {
		t.Fatalf("text = %q %v", text, err)
	}
	os.WriteFile(p, []byte("\xef\xbb\xbfutf8 正文\n\n\n\n下一段"), 0o644)
	if text, _, _ := Extract(context.Background(), p, "txt"); text != "utf8 正文\n\n下一段" {
		t.Fatalf("utf8 = %q", text)
	}
}

func TestStates(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "a.zip")
	os.WriteFile(p, []byte("x"), 0o644)
	if _, status, _ := Extract(ctx, p, "zip"); status != model.DocTextUnsupported {
		t.Fatalf("zip = %s", status)
	}
	empty := filepath.Join(t.TempDir(), "e.txt")
	os.WriteFile(empty, []byte(" \n "), 0o644)
	if _, status, _ := Extract(ctx, empty, "txt"); status != model.DocTextNone {
		t.Fatalf("empty = %s", status)
	}
	bad := filepath.Join(t.TempDir(), "b.docx")
	os.WriteFile(bad, []byte("not a zip"), 0o644)
	if _, status, err := Extract(ctx, bad, "docx"); status != model.DocTextFailed || err == nil {
		t.Fatalf("broken docx = %s %v", status, err)
	}
	if _, status, _ := Extract(ctx, bad, "pdf"); status != model.DocTextFailed {
		t.Fatalf("broken pdf = %s", status)
	}
	big := strings.Repeat("字", MaxTextBytes) // 3 bytes each: well over
	if text, cut := tidy(big); !cut || len(text) > MaxTextBytes || !strings.HasSuffix(text, "字") {
		t.Fatalf("tidy cut = %v len %d", cut, len(text))
	}
}
