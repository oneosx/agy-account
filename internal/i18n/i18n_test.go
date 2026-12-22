package i18n

import "testing"

func TestDetectFromLocale(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want Lang
		ok   bool
	}{
		{raw: "zh_CN.UTF-8", want: LangZH, ok: true},
		{raw: "zh-Hans-CN", want: LangZH, ok: true},
		{raw: "zh_TW:zh:en_US", want: LangZH, ok: true},
		{raw: "en_US.UTF-8", want: LangEN, ok: true},
		{raw: "ja_JP.UTF-8", want: LangEN, ok: true},
		{raw: "C.UTF-8", want: "", ok: false},
		{raw: "POSIX", want: "", ok: false},
		{raw: "", want: "", ok: false},
	}

	for _, tc := range cases {
		got, ok := DetectFromLocale(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("DetectFromLocale(%q) = (%q, %t), want (%q, %t)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDetectEnvPrecedence(t *testing.T) {
	t.Setenv("AGY_ACCOUNT_LANG", "zh")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("LANG", "en_US.UTF-8")
	ResetForTest()
	if got := Detect(); got != LangZH {
		t.Fatalf("Detect() with AGY_ACCOUNT_LANG=zh = %q, want zh", got)
	}
	if got := T("Hello", "你好"); got != "你好" {
		t.Fatalf("T() = %q, want 你好", got)
	}

	t.Setenv("AGY_ACCOUNT_LANG", "")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	ResetForTest()
	if got := Detect(); got != LangEN {
		t.Fatalf("Detect() with LC_ALL=en_US.UTF-8 = %q, want en", got)
	}
	if got := T("Hello", "你好"); got != "Hello" {
		t.Fatalf("T() = %q, want Hello", got)
	}
}
