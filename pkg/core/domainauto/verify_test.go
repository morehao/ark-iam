package domainauto

import (
	"context"
	"testing"
)

type mapResolver map[string][]string

func (m mapResolver) LookupTXT(_ context.Context, name string) ([]string, error) { return m[name], nil }

// TestVerifyTXT 覆盖归属校验：精确值命中通过；代次/token 不符 → ErrVerifyGeneration；无记录 → ErrVerifyNoMatch。
func TestVerifyTXT(t *testing.T) {
	exp := VerifyExpectation{DomainRecordID: "d1", TenantID: "t1", NormalizedHost: "login.acme.com", Token: "abc", Generation: 2}
	name := ChallengeRecordName("login.acme.com")
	good := "iam-verify;t=t1;d=d1;g=2;k=abc"

	// 命中。
	if err := VerifyTXT(context.Background(), mapResolver{name: []string{good}}, exp); err != nil {
		t.Fatalf("exact match should pass, got %v", err)
	}
	// 同域名同租户但代次不符。
	badGen := "iam-verify;t=t1;d=d1;g=1;k=abc"
	if err := VerifyTXT(context.Background(), mapResolver{name: []string{badGen}}, exp); err != ErrVerifyGeneration {
		t.Fatalf("generation mismatch want ErrVerifyGeneration, got %v", err)
	}
	// 别租户的 TXT。
	other := "iam-verify;t=t2;d=d2;g=2;k=zzz"
	if err := VerifyTXT(context.Background(), mapResolver{name: []string{other}}, exp); err != ErrVerifyNoMatch {
		t.Fatalf("other tenant want ErrVerifyNoMatch, got %v", err)
	}
	// 无记录。
	if err := VerifyTXT(context.Background(), mapResolver{}, exp); err != ErrVerifyNoMatch {
		t.Fatalf("no record want ErrVerifyNoMatch, got %v", err)
	}
}
