package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/lee7282007/rwc/server/mesh"
)

// 主机互联 for AI tools: which of the owner's computers and servers this one
// can reach, and how to get there (ssh xxx.pb). It goes with memo.read:
// an AI handing work to another host needs both.

func meshToolDefs() []toolDef {
	return []toolDef{{
		Name: "list_hosts",
		Description: "列出用户账号下主机互联里的电脑和服务器：名字（xxx.pb）、内网地址（10.77.x.x）、主节点还是子节点、系统、是否在线、能不能 SSH、" +
			"现在是直连还是中转。主节点是主要备份，照片、录音、数据库和解析都在它上面，查资料、做分析去主节点；子节点放二级备份，也可以用来跑任务。" +
			"在这台电脑的终端里可以直接 `ssh 名字.pb`（不用密码）在那台主机上运行命令，" +
			"前提是那台主机允许了 SSH，并且这台电脑写过 ssh 配置；否则用 `rwc-server nc 名字.pb 端口` 当 ProxyCommand。",
		InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
	}}
}

func isMeshTool(name string) bool { return name == "list_hosts" }

func callMeshTool() (string, bool, error) {
	g := mesh.Global()
	if g == nil {
		return "这台电脑的节点没有主机互联", true, nil
	}
	st := g.Status()
	if st.State == "off" {
		return "这台电脑没有打开主机互联（在 rwc 桌面端的设置里打开）", false, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "本机：%s  %s  %s  状态 %s", st.Name, st.IP4, roleName(st.Role), st.State)
	if st.Settings.SSH {
		b.WriteString("  允许 SSH 登录")
	}
	if st.Error != "" {
		fmt.Fprintf(&b, "（%s）", st.Error)
	}
	b.WriteString("\n")
	if len(st.Peers) == 0 {
		b.WriteString("没有其他主机。\n")
	}
	for _, p := range st.Peers {
		state := "离线"
		switch {
		case p.Path == "direct":
			state = fmt.Sprintf("在线，直连 %.0fms", p.LatencyMs)
		case p.Path == "relay":
			state = "在线，中转"
		case p.Online:
			state = "在线"
		}
		ssh := "不允许 SSH"
		if p.SSH {
			ssh = "可以 ssh " + p.Name
		}
		fmt.Fprintf(&b, "- %s  %s  %s  %s  %s  %s\n", p.Name, p.IP4, roleName(p.Role), osName(p.OS), state, ssh)
	}
	return b.String(), false, nil
}

func osName(os string) string {
	switch os {
	case "darwin":
		return "Mac"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return os
}

func roleName(role string) string {
	if role == "primary" {
		return "主节点（主要备份、数据库和解析）"
	}
	return "子节点（二级备份）"
}
