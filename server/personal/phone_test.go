package personal

import "testing"

func TestNormalizePhone(t *testing.T) {
	cases := []struct{ in, want string }{
		{"+86 138-0013-8000", "13800138000"},
		{"+86 138 0013 8000", "13800138000"},
		{"0086 13800138000", "13800138000"},
		{"8613800138000", "13800138000"},
		{"138 0013 8000", "13800138000"},
		{"(010) 1234-5678", "01012345678"},
		{"010-12345678", "01012345678"},
		{"+86 10 1234 5678", "861012345678"},      // 12 digits: not a mobile number, kept whole
		{"00861380013800", "00861380013800"},      // 14 digits: no rule applies
		{"+86 755 1234 5678", "8675512345678"},    // 13 digits, but 867 is not 861: kept whole
		{"0086 755 1234 5678", "008675512345678"}, // 15 digits, but 00867 is not 00861: kept whole
		{"１３８", "138"},
		{"＋８６ １３８ ００１３ ８０００", "13800138000"},
		{"+852 9123 4567", "85291234567"},
		{"+1 (415) 555-2671", "14155552671"},
		{"95588", "95588"},
		{"未知", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := NormalizePhone(c.in); got != c.want {
			t.Errorf("NormalizePhone(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPhonesNormJoinsNormalizedNumbersWithSpaces(t *testing.T) {
	phones := []LabeledValue{
		{Value: "+86 138-0013-8000", Label: "mobile"},
		{Value: "未知", Label: "other"},
		{Value: "010-12345678", Label: "custom", CustomLabel: "工作2"},
	}
	if got, want := phonesNorm(phones), " 13800138000 01012345678 "; got != want {
		t.Fatalf("phonesNorm = %q, want %q", got, want)
	}
	if got := phonesNorm(nil); got != "" {
		t.Fatalf("phonesNorm(nil) = %q, want empty", got)
	}
	if got := phonesNorm([]LabeledValue{{Value: "未知", Label: "other"}}); got != "" {
		t.Fatalf("phonesNorm(no digits) = %q, want empty", got)
	}
}
