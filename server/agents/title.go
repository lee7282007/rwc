package agents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A conversation's title, the way Claude Code's own apps name theirs: a few
// words from Claude's small model summing up the first message, in place of
// its first words cut off.

// titleTimeout bounds a summary; a slow one keeps the cut-off title.
const titleTimeout = 90 * time.Second

// maxSummaryRunes is the longest summary kept; maxHanTitleRunes the
// longest one with Chinese in it, so it fits the 项目 list's first column.
const (
	maxSummaryRunes  = 30
	maxHanTitleRunes = 10
)

// MaxHanTitle is the longest title with Chinese in it, in characters.
const MaxHanTitle = maxHanTitleRunes

// titleInputRunes is how much of the message the summary reads.
const titleInputRunes = 3000

const titlePrompt = `下面是用户在一次新对话里发给编程助手的第一条消息。请给这次对话起一个简短的标题，概括用户要做的事。
要求：
- 用消息本身的语言；中文标题不超过 10 个字（最好 4 到 10 个字），英文不超过 4 个词
- 中文标题里尽量不用英文；英文名称也算字数（两个字母算一个字）
- 只输出标题本身：不要引号、书名号、句末标点，也不要任何解释
- 不照抄消息开头，要概括

消息：
<<<
%s
>>>`

// SummarizeTitle asks this host's Claude Code, with its small model, for a
// short title for a conversation that starts with text.
func (m *Manager) SummarizeTitle(ctx context.Context, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("没有可以概括的内容")
	}
	if r := []rune(text); len(r) > titleInputRunes {
		text = string(r[:titleInputRunes])
	}
	inst, err := m.install()
	if err != nil {
		return "", err
	}
	dir := inst.Home
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	// The prompt goes in on stdin: on Windows claude is a .cmd run through
	// cmd.exe, which would mangle quotes and line breaks in an argument.
	p, err := m.launcher.Launch(Spec{
		Path: inst.Path,
		Args: []string{"-p", "--output-format", "text", "--model", "haiku",
			"--max-turns", "1", "--no-session-persistence"},
		Dir: dir,
		Env: m.claudeEnv(inst.Env),
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = p.Kill()
	}()
	go func() {
		_, _ = io.WriteString(p.Stdin(), strings.Replace(titlePrompt, "%s", text, 1))
		_ = p.Stdin().Close()
	}()
	out, _ := io.ReadAll(io.LimitReader(p.Stdout(), 64*1024))
	_ = p.Wait()
	if ctx.Err() != nil {
		return "", errors.New("Claude Code 没有及时起好标题")
	}
	title := cleanTitle(string(out))
	if title == "" {
		return "", errors.New("Claude Code 没有给出标题")
	}
	return title, nil
}

// autoTitle names conversation id after its first message text once
// Claude has summed it up, unless the owner renamed it meanwhile (its
// title is no longer was, the first words it started with).
func (m *Manager) autoTitle(id, was, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), titleTimeout)
	defer cancel()
	title, err := m.titleFn(ctx, text)
	if err != nil || title == "" || title == was {
		if err != nil {
			log.Printf("agents: naming %s: %v", id, err)
		}
		return
	}
	m.writeMu.Lock()
	named := false
	if cur, err := m.store.GetAgentThread(id); err == nil && cur.Title == was {
		named = m.store.RenameAgentThread(id, title) == nil
	}
	m.writeMu.Unlock()
	if named {
		m.signal(id)
	}
}

// cleanTitle keeps the first line of the model's answer, without the
// quotes, a "标题：" lead-in or end punctuation it may add anyway.
func cleanTitle(s string) string {
	line := ""
	for _, l := range strings.Split(s, "\n") {
		// A code fence the model put around its answer is not the title.
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "```") {
			line = l
			break
		}
	}
	// The answer as JSON ({"title": "…"}): the title in it.
	if strings.HasPrefix(line, "{") {
		var j struct {
			Title string `json:"title"`
		}
		if json.Unmarshal([]byte(line), &j) == nil && strings.TrimSpace(j.Title) != "" {
			line = strings.TrimSpace(j.Title)
		}
	}
	for _, lead := range []string{"标题：", "标题:", "Title:", "title:"} {
		line = strings.TrimSpace(strings.TrimPrefix(line, lead))
	}
	line = strings.TrimFunc(line, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'“”‘’「」『』《》*#`。．.，,！!？?；;：:", r)
	})
	if hasHan(line) {
		if titleWidth(line) > maxHanTitleRunes {
			// Mostly an English name the model kept ("mybackup 微信增量同步
			// 间隔"): the Chinese alone usually still says it.
			if han := dropLatinWords(line); utf8.RuneCountInString(han) >= 4 {
				line = han
			}
			// Cut, not "…": the model was asked for 10 characters, so a
			// longer one is only a little longer and its start still reads.
			line, _ = CutTitle(line, maxHanTitleRunes)
		}
	} else if utf8.RuneCountInString(line) > maxSummaryRunes {
		line = truncate(line, maxSummaryRunes)
	}
	return line
}

// titleWidth is s's width in Chinese characters: a letter, digit or space
// is half of one, as it is in the 项目 list.
func titleWidth(s string) float64 {
	w := 0.0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) float64 {
	if r < 0x2E80 {
		return 0.5
	}
	return 1
}

// isLatin is a letter or digit of an English word.
func isLatin(r rune) bool { return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }

// CutTitle cuts s to at most max Chinese characters of width (titleWidth),
// never inside an English word, and says whether it cut.
func CutTitle(s string, max float64) (string, bool) {
	if titleWidth(s) <= max {
		return s, false
	}
	r := []rune(s)
	w, end := 0.0, 0
	for i := 0; i < len(r); {
		j := i + 1
		if isLatin(r[i]) {
			for j < len(r) && isLatin(r[j]) {
				j++
			}
		}
		tw := titleWidth(string(r[i:j]))
		if w+tw > max {
			break
		}
		w += tw
		i, end = j, j
	}
	return strings.TrimSpace(string(r[:end])), true
}

// dropLatinWords removes the English words from a Chinese title, and the
// spaces they leave. Digits stay ("改成30秒").
func dropLatinWords(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i := 0; i < len(r); {
		if isLatin(r[i]) {
			j, letters := i, false
			for j < len(r) && isLatin(r[j]) {
				letters = letters || unicode.IsLetter(r[j])
				j++
			}
			if !letters {
				b.WriteString(string(r[i:j]))
			}
			i = j
			continue
		}
		if !unicode.IsSpace(r[i]) {
			b.WriteRune(r[i])
		}
		i++
	}
	return b.String()
}

// HasHan reports whether s has Chinese characters in it.
func HasHan(s string) bool { return hasHan(s) }

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// ownerStarted: the owner wrote its first message, on the phone or the
// desktop; not one moved here from another host or read in from Claude
// Code, which keeps the name it had.
func ownerStarted(origin string) bool {
	return origin != "moved" && origin != "imported"
}
