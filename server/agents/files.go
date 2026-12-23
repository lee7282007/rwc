package agents

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	_ "image/gif" // pictures' sizes
	"image/jpeg"
	_ "image/png"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/disintegration/imaging"
)

// Files sent with a message, as in Claude Code's desktop app: a picture
// goes to the model as a picture, and every file is kept on this computer
// where Claude Code may read it, its path told in the message.

// File is one file sent with a message.
type File struct {
	Name string `json:"name"`
	Data []byte `json:"data"` // base64 in JSON
}

// FileInfo is what the timeline keeps of a file sent; the file itself is
// served by ThreadFile.
type FileInfo struct {
	Name  string `json:"name"`
	Size  int    `json:"size"`
	Mime  string `json:"mime"`
	Image bool   `json:"image,omitempty"` // the model saw it as a picture
}

const (
	maxFiles     = 20
	maxFilesSize = 30 << 20
	// A picture the API takes: at most 5 MB once in base64, and 8000
	// pixels a side. A bigger one, or one of another kind (a BMP pasted on
	// Windows), goes as a smaller JPEG; the file is kept as it came.
	maxPictureBytes = 3_750_000
	maxPictureSide  = 8000
	shrunkSide      = 2000 // the model sees no more than about 1600
	maxDecodePixels = 60_000_000
	maxFileNameRune = 100
)

// MaxMessageBody bounds a message with its files as the API receives it.
const MaxMessageBody = maxFilesSize*4/3 + 2*maxMessageLen + 1<<20

// pictureTypes are the pictures the model can look at.
var pictureTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// filesRoot is where the files of every conversation are kept: next to
// Claude Code's own data, owned by the account it runs as.
func (m *Manager) filesRoot() string {
	return filepath.Join(filepath.Dir(m.claudeProjects), "rwc-files")
}

func checkFiles(files []File) error {
	if len(files) > maxFiles {
		return bad("一条消息最多带 %d 个文件", maxFiles)
	}
	total := 0
	for _, f := range files {
		if len(f.Data) == 0 {
			return bad("文件 %s 是空的", fileName(f.Name))
		}
		total += len(f.Data)
	}
	if total > maxFilesSize {
		return bad("一条消息带的文件加起来最多 %d MB", maxFilesSize>>20)
	}
	return nil
}

// fileName is name made safe to keep: no folders, no characters a file
// system refuses.
func fileName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, " .")
	if utf8.RuneCountInString(name) > maxFileNameRune {
		ext := filepath.Ext(name)
		if utf8.RuneCountInString(ext) > 16 {
			ext = ""
		}
		r := []rune(strings.TrimSuffix(name, ext))
		name = string(r[:maxFileNameRune-utf8.RuneCountInString(ext)]) + ext
	}
	if name == "" {
		name = "文件"
	}
	return name
}

// freeName is name, or name (2), name (3)… when dir has it already.
func freeName(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		if _, err := os.Lstat(filepath.Join(dir, name)); errors.Is(err, os.ErrNotExist) {
			return name
		}
		name = stem + " (" + strconv.Itoa(i) + ")" + ext
	}
}

// fileType is what the file is, by its content for a picture, else by its
// name.
func fileType(name string, data []byte) string {
	sniffed, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	if pictureTypes[sniffed] {
		return sniffed
	}
	if t, _, err := mime.ParseMediaType(mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))); err == nil && t != "" {
		return t
	}
	return sniffed
}

// picture is data of type t as the model can be shown it: as is, made
// smaller, or not at all (ok false).
func picture(t string, data []byte) (mediaType string, out []byte, ok bool) {
	if t == "image/webp" && len(data) <= maxPictureBytes {
		return t, data, true // no decoder here; webp pictures that big are rare
	}
	c, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", nil, false
	}
	if pictureTypes[t] && len(data) <= maxPictureBytes && c.Width <= maxPictureSide && c.Height <= maxPictureSide {
		return t, data, true
	}
	if c.Width*c.Height > maxDecodePixels {
		return "", nil, false
	}
	img, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return "", nil, false
	}
	if b := img.Bounds(); b.Dx() > shrunkSide || b.Dy() > shrunkSide {
		img = imaging.Fit(img, shrunkSide, shrunkSide, imaging.Lanczos)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil || buf.Len() > maxPictureBytes {
		return "", nil, false
	}
	return "image/jpeg", buf.Bytes(), true
}

// makeDirs creates each missing dir in turn, owned by whoever owns ref.
func makeDirs(ref string, dirs ...string) error {
	for _, d := range dirs {
		if _, err := os.Stat(d); errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(d, 0o700); err != nil {
				return err
			}
			_ = chownLike(d, ref)
		}
	}
	return nil
}

// keepFiles stores files for thread id: what the timeline shows of them,
// the pictures as the model takes them, and where each one is.
func (m *Manager) keepFiles(id string, files []File) (infos []FileInfo, pictures []any, paths []string, err error) {
	if len(files) == 0 {
		return nil, nil, nil, nil
	}
	ref := filepath.Dir(m.claudeProjects) // ~/.claude
	root := m.filesRoot()
	dir := filepath.Join(root, id)
	if err := makeDirs(ref, ref, root, dir); err != nil {
		return nil, nil, nil, err
	}
	for _, f := range files {
		name := freeName(dir, fileName(f.Name))
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, f.Data, 0o600); err != nil {
			return nil, nil, nil, err
		}
		_ = chownLike(path, ref)
		info := FileInfo{Name: name, Size: len(f.Data), Mime: fileType(name, f.Data)}
		if t, data, ok := picture(info.Mime, f.Data); ok {
			info.Image = true
			pictures = append(pictures, map[string]any{
				"type":   "image",
				"source": map[string]any{"type": "base64", "media_type": t, "data": base64.StdEncoding.EncodeToString(data)},
			})
		}
		infos = append(infos, info)
		paths = append(paths, path)
	}
	return infos, pictures, paths, nil
}

// withPaths is text with where its files are kept, so Claude Code can
// open them or copy them into the project.
func withPaths(text string, paths []string) string {
	if len(paths) == 0 {
		return text
	}
	var b strings.Builder
	b.WriteString(text)
	if text != "" {
		b.WriteString("\n\n")
	}
	b.WriteString("（随这条消息发来的文件，存在这台电脑上：")
	for _, p := range paths {
		b.WriteString("\n- ")
		b.WriteString(p)
	}
	b.WriteString("）")
	return b.String()
}

// ThreadFile is the path of a file sent in thread id.
func (m *Manager) ThreadFile(id, name string) (string, error) {
	if _, err := m.store.GetAgentThread(id); err != nil {
		return "", err
	}
	if name == "" || name != filepath.Base(name) || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", ErrFileNotFound
	}
	path := filepath.Join(m.filesRoot(), id, name)
	if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() {
		return "", ErrFileNotFound
	}
	return path, nil
}

// ErrFileNotFound: the conversation has no such file.
var ErrFileNotFound = errors.New("这个对话里没有这个文件")
