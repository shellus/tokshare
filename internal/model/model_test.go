package model

import "testing"

func TestMaskAPIKey(t *testing.T) {
	if got := MaskAPIKey("short"); len(got) != 8 {
		t.Fatalf("短 KEY 只能输出哈希: %q", got)
	}
	k := "abcd-synthetic-key"
	if got := MaskAPIKey(k); len(got) != 13 || got[:5] != "abcd-" {
		t.Fatalf("got %q", got)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	if got := NormalizeBaseURL("https://u:p@API.example.com/v1/?k=1#f"); got != "https://api.example.com/v1" {
		t.Fatal(got)
	}
}

func TestTokensTotalExcludesReasoning(t *testing.T) {
	if (Tokens{Input: 1, Output: 2, Reasoning: 2}).Total() != 3 {
		t.Fatal("reasoning 不得重复计入")
	}
}
