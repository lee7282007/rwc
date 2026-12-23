package agents

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestFilesGoWithTheMessage(t *testing.T) {
	m, l, _ := newTestManager(t)
	pic := pngOf(t, 4, 3)
	th, err := m.Create(CreateRequest{CommandID: "c", Cwd: t.TempDir(), Text: "看看这个", Files: []File{
		{Name: "截图.png", Data: pic},
		{Name: "../../notes.txt", Data: []byte("菜单")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	p := l.proc()
	p.expectInit()
	line := p.next()
	content := line["message"].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("content %v", content)
	}
	src := content[0].(map[string]any)["source"].(map[string]any)
	if content[0].(map[string]any)["type"] != "image" || src["media_type"] != "image/png" || src["data"] != base64.StdEncoding.EncodeToString(pic) {
		t.Fatalf("the picture is not shown to the model: %v", content[0])
	}
	text := content[1].(map[string]any)["text"].(string)
	dir := filepath.Join(m.filesRoot(), th.ID)
	if !strings.HasPrefix(text, "看看这个\n\n") || !strings.Contains(text, filepath.Join(dir, "截图.png")) || !strings.Contains(text, filepath.Join(dir, "..notes.txt")) && !strings.Contains(text, filepath.Join(dir, "_.._notes.txt")) {
		t.Fatalf("text %q does not say where the files are", text)
	}
	if !strings.Contains(strings.Join(l.launches()[0].Args, " "), "--add-dir "+m.filesRoot()) {
		t.Fatal("Claude Code would ask before reading the files")
	}

	v := until(t, m, th.ID, func(v *View) bool { return has(v.Events, "user") })
	var user map[string]any
	for _, e := range v.Events {
		if e.Kind == "user" {
			user = dataOf(t, e)
		}
	}
	if user["text"] != "看看这个" {
		t.Fatalf("the timeline shows %q, not what was written", user["text"])
	}
	files := user["files"].([]any)
	if len(files) != 2 || files[0].(map[string]any)["image"] != true || files[1].(map[string]any)["image"] != nil {
		t.Fatalf("files %v", files)
	}
	for _, f := range files {
		name := f.(map[string]any)["name"].(string)
		path, err := m.ThreadFile(th.ID, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if filepath.Dir(path) != dir {
			t.Fatalf("%s kept at %s", name, path)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, files[1].(map[string]any)["name"].(string))); string(got) != "菜单" {
		t.Fatalf("kept %q", got)
	}
	for _, name := range []string{"../" + th.ID + "/截图.png", "..", "nope.txt", ""} {
		if _, err := m.ThreadFile(th.ID, name); !errors.Is(err, ErrFileNotFound) {
			t.Fatalf("%q: %v", name, err)
		}
	}
	if _, err := m.ThreadFile("t_nope", "截图.png"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another conversation: %v", err)
	}
}

func TestFilesAloneMakeAMessageAndKeepTheirNames(t *testing.T) {
	m, l, _ := newTestManager(t)
	th, err := m.Create(CreateRequest{CommandID: "c", Cwd: t.TempDir(), Files: []File{{Name: "报价.pdf", Data: []byte("%PDF-1.4")}}})
	if err != nil {
		t.Fatal(err)
	}
	if th.Title != "报价.pdf" {
		t.Fatalf("title %q", th.Title)
	}
	p := l.proc()
	p.expectInit()
	if got := p.expectUser(); !strings.HasPrefix(got, "（随这条消息发来的文件") {
		t.Fatalf("told %q", got)
	}
	if _, err := m.Send(th.ID, "c2", "再看这个", File{Name: "报价.pdf", Data: []byte("%PDF-1.5")}); err != nil {
		t.Fatal(err)
	}
	if got := p.expectUser(); !strings.Contains(got, "报价 (2).pdf") {
		t.Fatalf("the second file took the first one's place: %q", got)
	}
}

func TestFilesThatCannotGo(t *testing.T) {
	m, _, _ := newTestManager(t)
	th := create(t, m, "hi")
	many := make([]File, maxFiles+1)
	for i := range many {
		many[i] = File{Name: "a.txt", Data: []byte("a")}
	}
	for name, files := range map[string][]File{
		"nothing":   nil,
		"empty":     {{Name: "a.txt"}},
		"too many":  many,
		"too large": {{Name: "a.bin", Data: make([]byte, maxFilesSize+1)}},
	} {
		var br *BadRequest
		if _, err := m.Send(th.ID, "c-"+name, "", files...); !errors.As(err, &br) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAPictureTooBigGoesSmaller(t *testing.T) {
	wide := pngOf(t, maxPictureSide+1, 10)
	typ, data, ok := picture(fileType("wide.png", wide), wide)
	if !ok || typ != "image/jpeg" {
		t.Fatalf("a picture too wide for the API: %q %v", typ, ok)
	}
	if c, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || c.Width != shrunkSide {
		t.Fatalf("shrunk to %+v: %v", c, err)
	}
	small := pngOf(t, 2, 2)
	if typ, data, ok := picture(fileType("x.bin", small), small); !ok || typ != "image/png" || !bytes.Equal(data, small) {
		t.Fatal("a picture is known by its content, not its name, and goes as it is")
	}
	if _, _, ok := picture(fileType("a.txt", []byte("hi")), []byte("hi")); ok || fileType("a.txt", []byte("hi")) != "text/plain" {
		t.Fatal("text taken for a picture")
	}
	for in, want := range map[string]string{"a/b:c?.txt": "a_b_c_.txt", "  ..": "文件", strings.Repeat("长", 120) + ".md": strings.Repeat("长", 97) + ".md"} {
		if got := fileName(in); got != want {
			t.Errorf("fileName(%q) = %q, want %q", in, got, want)
		}
	}
}
