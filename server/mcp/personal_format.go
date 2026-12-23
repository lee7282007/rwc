package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/lee7282007/rwc/server/personal"
)

const (
	listTimeLayout   = "2006-01-02 15:04"
	detailTimeLayout = "2006-01-02 15:04:05"
)

var weekdayCN = [7]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

// Label maps turn the phone plugins' label names into Chinese.
var (
	phoneLabels = map[string]string{
		"mobile": "手机", "iPhone": "iPhone", "home": "住宅", "work": "工作", "main": "主要",
		"homeFax": "住宅传真", "workFax": "工作传真", "otherFax": "其他传真", "pager": "传呼",
		"workMobile": "工作手机", "workPager": "工作传呼", "companyMain": "公司总机", "assistant": "助理",
		"car": "车载", "school": "学校", "other": "其他",
	}
	emailLabels = map[string]string{
		"home": "住宅", "work": "工作", "iCloud": "iCloud", "school": "学校", "mobile": "手机", "other": "其他",
	}
	addressLabels = map[string]string{
		"home": "住宅", "work": "工作", "school": "学校", "other": "其他",
	}
	dateLabels = map[string]string{
		"birthday": "生日", "anniversary": "纪念日", "other": "纪念日",
	}
	websiteLabels = map[string]string{
		"homepage": "主页", "home": "住宅", "work": "工作", "blog": "博客", "profile": "个人资料",
		"school": "学校", "ftp": "FTP", "other": "其他",
	}
	socialLabels = map[string]string{
		"qq": "QQ", "sinaWeibo": "新浪微博", "tencentWeibo": "腾讯微博", "facebook": "Facebook",
		"twitter": "Twitter", "linkedIn": "LinkedIn", "skype": "Skype", "other": "其他",
	}
	relationLabels = map[string]string{
		"spouse": "配偶", "husband": "丈夫", "wife": "妻子", "partner": "伴侣", "father": "父亲",
		"mother": "母亲", "parent": "父母", "child": "子女", "son": "儿子", "daughter": "女儿",
		"brother": "兄弟", "sister": "姐妹", "sibling": "兄弟姐妹", "friend": "朋友", "colleague": "同事",
		"manager": "上司", "assistant": "助理", "teacher": "老师", "relative": "亲戚", "other": "其他",
	}
	attendeeStatusLabels = map[string]string{
		"accepted": "已接受", "declined": "已拒绝", "tentative": "暂定", "pending": "未答复",
		"delegated": "已委托", "completed": "已完成", "inProcess": "处理中",
	}
)

// labelText names a phone label: the user's own label first, then the
// Chinese name of the plugin's label.
func labelText(label, custom string, names map[string]string) string {
	if custom != "" {
		return custom
	}
	if label == "" {
		return "其他"
	}
	if name, ok := names[label]; ok {
		return name
	}
	return label
}

// inZone is t in loc (the zone personal.Store.DisplayZone chose), or in
// time.Local when loc is nil.
func inZone(t time.Time, loc *time.Location) time.Time {
	if loc == nil {
		return t.In(time.Local)
	}
	return t.In(loc)
}

// deletedPrefix marks a row the phone no longer has, on its date in loc:
// "（已删除 9月29日）".
func deletedPrefix(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return ""
	}
	l := inZone(t, loc)
	return fmt.Sprintf("（已删除 %d月%d日）", int(l.Month()), l.Day())
}

// staleNote says which devices a list left out because they stopped syncing
// (personal.StaleAfter, 30 days); hint adds how to see them.
func staleNote(labels []string, hint bool) string {
	if len(labels) == 0 {
		return ""
	}
	if hint {
		return fmt.Sprintf("（已隐藏超过 30 天没有同步的设备：%s；include_deleted 为 true 时显示）\n", strings.Join(labels, "、"))
	}
	return fmt.Sprintf("（已隐藏超过 30 天没有同步的设备：%s）\n", strings.Join(labels, "、"))
}

func orText(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// joinValues lists the non-empty values of phones or emails with "、".
func joinValues(vs []personal.LabeledValue) string {
	kept := make([]string, 0, len(vs))
	for _, v := range vs {
		if v.Value != "" {
			kept = append(kept, v.Value)
		}
	}
	return strings.Join(kept, "、")
}

// eventWhen is an event's time in a list, timed events in loc:
// "2026-09-30 09:20–10:00", "2026-09-30 22:00–10-01 02:00",
// "2026-10-01 全天", "2026-10-01–10-07 全天". All-day events keep their
// dates.
func eventWhen(e personal.Event, loc *time.Location) string {
	if e.AllDay {
		if e.EndDate == "" || e.EndDate == e.StartDate {
			return e.StartDate + " 全天"
		}
		if len(e.StartDate) == len("2006-01-02") && len(e.EndDate) == len("2006-01-02") && e.StartDate[:4] == e.EndDate[:4] {
			return e.StartDate + "–" + e.EndDate[5:] + " 全天"
		}
		return e.StartDate + "–" + e.EndDate + " 全天"
	}
	return timedWhen(inZone(e.Start, loc), inZone(e.End, loc))
}

// timedWhen is a timed span as eventWhen gives it, s and t already in their
// zone: "2026-09-30 09:20–10:00", "2026-09-30 22:00–10-01 02:00".
func timedWhen(s, t time.Time) string {
	switch {
	case s.Format("2006-01-02") == t.Format("2006-01-02"):
		return s.Format(listTimeLayout) + "–" + t.Format("15:04")
	case s.Year() == t.Year():
		return s.Format(listTimeLayout) + "–" + t.Format("01-02 15:04")
	}
	return s.Format(listTimeLayout) + "–" + t.Format(listTimeLayout)
}

// eventZoneText follows get_event's times (shown in loc) with the event's own
// zone. When the event's clock times differ from those shown (a trip's Tokyo
// meeting under Beijing time), it names the zone as the event's and gives the
// times there, so neither reads as the other: "（日程时区 Asia/Tokyo，当地
// 2026-10-20 10:00–11:00）". A zone this node can't read is only named.
func eventZoneText(e personal.Event, loc *time.Location) string {
	if e.TimeZone == "" {
		return ""
	}
	own, ok := personal.LoadZone(e.TimeZone)
	if !ok {
		return "（日程时区 " + e.TimeZone + "）"
	}
	s, t := e.Start.In(own), e.End.In(own)
	if s.Format(listTimeLayout) == inZone(e.Start, loc).Format(listTimeLayout) &&
		t.Format(listTimeLayout) == inZone(e.End, loc).Format(listTimeLayout) {
		return "（" + e.TimeZone + "）"
	}
	return "（日程时区 " + e.TimeZone + "，当地 " + timedWhen(s, t) + "）"
}

// attendeeNames is the 参会 part of a list line: up to three names, or two
// and the total.
func attendeeNames(as []personal.Attendee) string {
	var names []string
	for _, a := range as {
		n := a.Name
		if n == "" {
			n = a.Email
		}
		if n != "" {
			names = append(names, n)
		}
	}
	if len(names) > 3 {
		return strings.Join(names[:2], "、") + fmt.Sprintf(" 等 %d 人", len(names))
	}
	return strings.Join(names, "、")
}

// eventLine is one event in list_events, times in loc: a time line and an
// indented line with attendees, a notes preview and the id.
func eventLine(e personal.Event, loc *time.Location) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s[%s] %s", deletedPrefix(e.DeletedAt, loc), eventWhen(e, loc), orText(e.Title, "（无标题）"))
	if e.Location != "" {
		fmt.Fprintf(&b, " @%s", e.Location)
	}
	if e.CalendarName != "" {
		fmt.Fprintf(&b, "（%s）", e.CalendarName)
	}
	b.WriteString("\n    ")
	if names := attendeeNames(e.Attendees); names != "" {
		fmt.Fprintf(&b, "参会：%s   ", names)
	}
	if notes := strings.TrimSpace(e.Notes); notes != "" {
		fmt.Fprintf(&b, "备注：%s   ", preview(notes, 100))
	}
	fmt.Fprintf(&b, "id：ev%d\n", e.ID)
	return b.String()
}

func attendeeWho(a personal.Attendee) string {
	switch {
	case a.Name != "" && a.Email != "":
		return a.Name + " <" + a.Email + ">"
	case a.Name != "":
		return a.Name
	case a.Email != "":
		return a.Email
	}
	return "（无名）"
}

func attendeeStatus(status string) string {
	if l, ok := attendeeStatusLabels[status]; ok {
		return l
	}
	return "未知"
}

// deviceLine names the phone a row came from, and says when it stopped
// syncing (personal.StaleAfter).
func deviceLine(label string, stale bool) string {
	if stale {
		return "设备：" + label + "（超过 30 天没有同步）\n"
	}
	return "设备：" + label + "\n"
}

// syncLines are a row's sync times in loc.
func syncLines(first, updated, deleted time.Time, loc *time.Location) string {
	s := "首次同步：" + inZone(first, loc).Format(detailTimeLayout) + "\n最近更新：" + inZone(updated, loc).Format(detailTimeLayout) + "\n"
	if !deleted.IsZero() {
		s += "已删除：" + inZone(deleted, loc).Format(detailTimeLayout) + "\n"
	}
	return s
}

// eventDetail is get_event's answer, times in loc.
func eventDetail(e personal.Event, device string, stale bool, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(orText(e.Title, "（无标题）") + "\n时间：")
	switch {
	case !e.AllDay:
		fmt.Fprintf(&b, "%s – %s", inZone(e.Start, loc).Format(listTimeLayout), inZone(e.End, loc).Format(listTimeLayout))
		b.WriteString(eventZoneText(e, loc))
	case e.EndDate == "" || e.EndDate == e.StartDate:
		fmt.Fprintf(&b, "%s（全天）", e.StartDate)
	default:
		fmt.Fprintf(&b, "%s 至 %s（全天）", e.StartDate, e.EndDate)
	}
	b.WriteString("\n")
	if e.Location != "" {
		fmt.Fprintf(&b, "地点：%s\n", e.Location)
	}
	fmt.Fprintf(&b, "日历：%s", orText(e.CalendarName, "未知"))
	if e.AccountName != "" {
		fmt.Fprintf(&b, "（%s）", e.AccountName)
	}
	b.WriteString("\n")
	b.WriteString(deviceLine(device, stale))
	switch {
	case e.RecurrenceRule != "":
		fmt.Fprintf(&b, "重复：%s\n", e.RecurrenceRule)
	case e.Recurring:
		b.WriteString("重复：是\n")
	}
	if e.URL != "" {
		fmt.Fprintf(&b, "链接：%s\n", e.URL)
	}
	if len(e.Attendees) > 0 {
		fmt.Fprintf(&b, "参会（%d 人）：\n", len(e.Attendees))
		for _, a := range e.Attendees {
			fmt.Fprintf(&b, "    %s：%s", attendeeWho(a), attendeeStatus(a.Status))
			if a.Role == "optional" {
				b.WriteString("（可选）")
			}
			b.WriteString("\n")
		}
	}
	if strings.TrimSpace(e.Notes) != "" {
		b.WriteString("备注：\n" + e.Notes)
		if !strings.HasSuffix(e.Notes, "\n") {
			b.WriteString("\n")
		}
	}
	b.WriteString(syncLines(e.FirstSyncedAt, e.UpdatedAt, e.DeletedAt, loc))
	fmt.Fprintf(&b, "id：ev%d\n", e.ID)
	return b.String()
}

// contactLine is one person in search_contacts; a deletion date is in loc.
func contactLine(c personal.Contact, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(deletedPrefix(c.DeletedAt, loc) + orText(c.DisplayName, "（无名）"))
	if len(c.Organizations) > 0 {
		if org := joinNonEmpty("·", c.Organizations[0].Company, c.Organizations[0].JobTitle); org != "" {
			fmt.Fprintf(&b, "（%s）", org)
		}
	}
	if phones := joinValues(c.Phones); phones != "" {
		b.WriteString(" " + phones)
	}
	if emails := joinValues(c.Emails); emails != "" {
		b.WriteString(" " + emails)
	}
	fmt.Fprintf(&b, " id：ct%d\n", c.ID)
	return b.String()
}

// contactDateText shows a birthday or anniversary. The phone sends a
// year-less date as year 0, and some synced address books store one as
// 1604; both count as unknown, as in personal.UpcomingDates.
func contactDateText(d personal.ContactDate) string {
	if d.Year > 1604 {
		return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
	}
	return fmt.Sprintf("%d月%d日（年份未知）", d.Month, d.Day)
}

func labeledBlock(b *strings.Builder, title string, values []personal.LabeledValue, names map[string]string) {
	if len(values) == 0 {
		return
	}
	b.WriteString(title + "：\n")
	for _, v := range values {
		fmt.Fprintf(b, "    %s：%s\n", labelText(v.Label, v.CustomLabel, names), v.Value)
	}
}

// contactCard is get_contact_card's answer, sync times in loc.
func contactCard(c personal.Contact, device string, stale bool, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(orText(c.DisplayName, "（无名）") + "\n")
	n := c.Name
	var parts []string
	for _, p := range [][2]string{{"姓", n.Family}, {"名", n.Given}, {"中间名", n.Middle}, {"前缀", n.Prefix}, {"后缀", n.Suffix}} {
		if p[1] != "" {
			parts = append(parts, p[0]+"："+p[1])
		}
	}
	if len(parts) > 0 {
		b.WriteString(strings.Join(parts, "   ") + "\n")
	}
	if s := joinNonEmpty(" ", n.PhoneticFamily, n.PhoneticMiddle, n.PhoneticGiven); s != "" {
		b.WriteString("拼音：" + s + "\n")
	}
	if n.Nickname != "" {
		b.WriteString("昵称：" + n.Nickname + "\n")
	}
	for _, o := range c.Organizations {
		if s := joinNonEmpty(" · ", o.Company, o.Department, o.JobTitle); s != "" {
			b.WriteString("公司：" + s + "\n")
		}
	}
	labeledBlock(&b, "电话", c.Phones, phoneLabels)
	labeledBlock(&b, "邮箱", c.Emails, emailLabels)
	if len(c.Addresses) > 0 {
		b.WriteString("地址：\n")
		for _, a := range c.Addresses {
			where := strings.ReplaceAll(a.Formatted, "\n", " ")
			if where == "" {
				where = joinNonEmpty(" ", a.Country, a.State, a.City, a.Street, a.PostalCode)
			}
			fmt.Fprintf(&b, "    %s：%s\n", labelText(a.Label, a.CustomLabel, addressLabels), where)
		}
	}
	if len(c.Dates) > 0 {
		b.WriteString("纪念日：\n")
		for _, d := range c.Dates {
			fmt.Fprintf(&b, "    %s：%s\n", labelText(d.Label, d.CustomLabel, dateLabels), contactDateText(d))
		}
	}
	labeledBlock(&b, "网址", c.Websites, websiteLabels)
	labeledBlock(&b, "社交账号", c.Social, socialLabels)
	labeledBlock(&b, "关系", c.Relations, relationLabels)
	if len(c.Groups) > 0 {
		b.WriteString("分组：" + strings.Join(c.Groups, "、") + "\n")
	}
	if c.HasAvatar {
		b.WriteString("头像：有\n")
	} else {
		b.WriteString("头像：无\n")
	}
	b.WriteString(deviceLine(device, stale))
	b.WriteString(syncLines(c.FirstSyncedAt, c.UpdatedAt, c.DeletedAt, loc))
	fmt.Fprintf(&b, "id：ct%d\n", c.ID)
	return b.String()
}

func inDaysText(n int) string {
	switch n {
	case 0:
		return "今天"
	case 1:
		return "明天"
	}
	return fmt.Sprintf("%d 天后", n)
}

// birthdayLine is one date in upcoming_birthdays:
// "10月3日 周六（3 天后）何伟 生日，36 岁   id：ct12".
func birthdayLine(u personal.Upcoming) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d月%d日 %s（%s）%s %s", int(u.On.Month()), u.On.Day(), weekdayCN[u.On.Weekday()],
		inDaysText(u.InDays), orText(u.DisplayName, "（无名）"), labelText(u.Label, u.CustomLabel, dateLabels))
	if u.Age > 0 {
		if u.Label == "birthday" {
			fmt.Fprintf(&b, "，%d 岁", u.Age)
		} else {
			fmt.Fprintf(&b, "，%d 周年", u.Age)
		}
	}
	if u.Month == 2 && u.Day == 29 && u.On.Day() == 28 {
		b.WriteString("（2月29日，平年按 2月28日）")
	}
	fmt.Fprintf(&b, "   id：ct%d\n", u.ContactID)
	return b.String()
}
