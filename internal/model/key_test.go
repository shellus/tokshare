package model

import "testing"

func TestNormalizeAndFormatKey(t *testing.T) {
	// I/L -> 1, O -> 0, 大小写与连字符/空格容错
	got, err := NormalizeKey("abio-l012-xy z9")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "AB101012XYZ9" {
		t.Fatalf("got %q, want %q", got, "AB101012XYZ9")
	}
	if f := FormatKey("abio-l012-xyz9"); f != "AB10-1012-XYZ9" {
		t.Fatalf("FormatKey = %q, want %q", f, "AB10-1012-XYZ9")
	}

	// 拒绝 U、错误长度和非法字符
	for _, bad := range []string{
		"ABCD1234EFGU", // 含 U
		"ABCD1234EFG",  // 11 位
		"ABCD1234EFGH1",
		"ABCD1234EFG!",
		"",
	} {
		if _, err := NormalizeKey(bad); err == nil {
			t.Fatalf("expected error for invalid key %q", bad)
		}
	}
}
