package vision

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The real helper reads the Chinese fixture; skipped where it is not built.
func TestToolReadsChineseText(t *testing.T) {
	bin, _ := filepath.Abs("../../app/server_binaries/rwc-vision")
	if _, err := os.Stat(bin); err != nil {
		t.Skip("rwc-vision not built (server/cmd/rwc-vision/build.sh)")
	}
	img, _ := filepath.Abs("../cmd/rwc-vision/testdata/ocr_zh.png")
	got, err := Tool{Bin: bin}.Analyze(context.Background(), []string{img})
	if err != nil {
		t.Fatal(err)
	}
	if f := got[img]; !f.OK || !strings.Contains(strings.Join(f.Text, ""), "报价单") {
		t.Fatalf("findings = %+v, want the fixture's 报价单", f)
	}
}

// Output lines the helper did not write as JSON are ignored, not fatal.
func TestToolIgnoresNonJSONLines(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "rwc-vision")
	script := "#!/bin/sh\necho 'warming up'\nfor p in \"$@\"; do echo \"{\\\"path\\\":\\\"$p\\\",\\\"ok\\\":true,\\\"text\\\":[\\\"hi\\\"],\\\"labels\\\":[]}\"; done\n"
	if err := os.WriteFile(bin, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := Tool{Bin: bin}.Analyze(context.Background(), []string{"/a.jpg", "/b.jpg"})
	if err != nil || len(got) != 2 || got["/b.jpg"].Text[0] != "hi" {
		t.Fatalf("Analyze = %+v, %v", got, err)
	}
}
