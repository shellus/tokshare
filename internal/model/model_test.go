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

func TestTokensMaxWholeRecordOrderIndependent(t *testing.T) {
	// 1. Antigravity 同 step 后值降低 input、提高 cache_read 与 output：必须整条取 Total 较大的一条，不逐分量拼出虚高值
	a := Tokens{Input: 3672, CacheRead: 49345, Output: 696}
	b := Tokens{Input: 2267, CacheRead: 50776, Output: 1160}
	if got := a.Max(b); got != b {
		t.Fatalf("a.Max(b) = %+v, want %+v", got, b)
	}
	if got := b.Max(a); got != b {
		t.Fatalf("b.Max(a) = %+v, want %+v (must be commutative)", got, b)
	}

	// 2. Total 相等时取 Output 较大的一条
	c := Tokens{Input: 100, Output: 50}
	d := Tokens{Input: 80, Output: 70}
	if c.Max(d) != d || d.Max(c) != d {
		t.Fatalf("tie on Total should pick larger Output: %+v / %+v", c.Max(d), d.Max(c))
	}

	// 3. Total 与 Output 均相等时按固定字段次序确定，与顺序无关
	e := Tokens{Input: 100, CacheRead: 20, Output: 30}
	f := Tokens{Input: 60, CacheRead: 60, Output: 30}
	if e.Max(f) != f || f.Max(e) != f {
		t.Fatalf("tie on Total+Output should be deterministic and commutative: %+v / %+v", e.Max(f), f.Max(e))
	}
}

func TestClientProviderAndAcceptsAccount(t *testing.T) {
	cases := []struct {
		client       Client
		wantProvider Provider
		wantAPI      bool
	}{
		{ClientAntigravityCLI, ProviderGoogle, false},
		{ClientAntigravityApp, ProviderGoogle, false},
		{ClientCodex, ProviderOpenAI, true},
		{ClientClaudeCode, ProviderAnthropic, true},
		{Client("unknown-client"), "", false},
	}

	providers := []Provider{ProviderGoogle, ProviderOpenAI, ProviderAnthropic, Provider("")}
	kinds := []AccountKind{AccountLogin, AccountAPI, AccountKind("")}

	for _, tc := range cases {
		if got := tc.client.Provider(); got != tc.wantProvider {
			t.Fatalf("Client(%q).Provider() = %q, want %q", tc.client, got, tc.wantProvider)
		}
		if got := tc.client.SupportsAPI(); got != tc.wantAPI {
			t.Fatalf("Client(%q).SupportsAPI() = %v, want %v", tc.client, got, tc.wantAPI)
		}
		for _, p := range providers {
			for _, k := range kinds {
				want := tc.wantProvider != "" && p == tc.wantProvider && (k == AccountLogin || (k == AccountAPI && tc.wantAPI))
				if got := tc.client.AcceptsAccount(p, k); got != want {
					t.Fatalf("Client(%q).AcceptsAccount(%q, %q) = %v, want %v", tc.client, p, k, got, want)
				}
			}
		}
	}
}
