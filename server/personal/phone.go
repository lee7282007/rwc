package personal

import "strings"

// minPhoneQueryDigits: a contact search is matched against phone numbers only
// when the query has at least this many digits (spec: 至少 4 位数字才按电话匹配).
const minPhoneQueryDigits = 4

// NormalizePhone reduces a phone number as typed ("+86 138-0013-8000",
// "(010) 1234-5678", full-width "１３８…") to its digits, so spellings of one
// number compare equal (§9.1). A mainland mobile number loses its country
// code: 13 digits starting 861 drop the 86, 15 digits starting 00861 drop the
// 0086. It returns "" when s has no digits.
func NormalizePhone(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= '０' && r <= '９':
			b.WriteRune('0' + (r - '０'))
		}
	}
	d := b.String()
	switch {
	case len(d) == 15 && strings.HasPrefix(d, "00861"):
		return d[4:]
	case len(d) == 13 && strings.HasPrefix(d, "861"):
		return d[2:]
	}
	return d
}

// phonesNorm is a contact's phones_norm column: each non-empty normalized
// number with a space on both sides (" 13800138000 01012345678 "), so a LIKE
// on it matches within one number only; "" when there are none.
func phonesNorm(phones []LabeledValue) string {
	var nums []string
	for _, p := range phones {
		if n := NormalizePhone(p.Value); n != "" {
			nums = append(nums, n)
		}
	}
	if len(nums) == 0 {
		return ""
	}
	return " " + strings.Join(nums, " ") + " "
}
