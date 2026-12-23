package agents

import "testing"

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"侧栏宽度可拖动\n":                           "侧栏宽度可拖动",
		"\n  「侧栏宽度可拖动」。  \n多余的话":              "侧栏宽度可拖动",
		"侧栏宽度改为可以拖动调整":                        "侧栏宽度改为可以拖动",
		"mybackup 微信增量同步间隔":                   "微信增量同步间隔",
		"优化 mybackup 微信同步":                    "优化微信同步",
		`{"title": "其他电脑安装包与官网下载"}`:           "其他电脑安装包与官网",
		"```json\n{\"title\":\"安装包下载\"}\n```": "安装包下载",
		"t3code项目调研":                          "t3code项目调研",

		"标题：项目标题改用摘要":                       "项目标题改用摘要",
		"\"Resizable sidebar\"":             "Resizable sidebar",
		"**新对话自动起标题**":                      "新对话自动起标题",
		"":                                  "",
		"a b c d e f g h i j k l m n o p q": "a b c d e f g h i j k l m n o …",
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCutTitle(t *testing.T) {
	for _, c := range []struct {
		in, want string
		cut      bool
	}{
		{"左栏宽度可拖动", "左栏宽度可拖动", false},
		{"t3code项目调研", "t3code项目调研", false}, // 3 + 4 wide
		{"一二三四五六七八九十", "一二三四五六七八", true},
		{"修 mybackup 的缩略图问题", "修 mybackup 的缩", true},
		{"修 mybackupmybackup 的缩略图", "修", true},
	} {
		got, cut := CutTitle(c.in, 8)
		if got != c.want || cut != c.cut {
			t.Errorf("CutTitle(%q) = %q, %v; want %q, %v", c.in, got, cut, c.want, c.cut)
		}
	}
}
