package tenantdomain

import "testing"

// TestNormalizeHostG3 覆盖 G3：大小写/端口/尾点/punycode 单一归一入口，且 DeriveIssuer 复用。
func TestNormalizeHostG3(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Login.ACME.com", "login.acme.com"},
		{"login.acme.com:443", "login.acme.com"},
		{"login.acme.com.", "login.acme.com"},
		{"  login.acme.com  ", "login.acme.com"},
		{"LOGIN.ACME.COM.:8443", "login.acme.com"},
		{"", ""},
		{"例子.测试", "xn--fsqu00a.xn--0zwm56d"}, // IDN → punycode
	}
	for _, c := range cases {
		if got := NormalizeHost(c.in); got != c.want {
			t.Fatalf("NormalizeHost(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestDeriveIssuerNormalizesHostG3：DeriveIssuer 复用 NormalizeHost，大小写/尾点派生同一 issuer。
func TestDeriveIssuerNormalizesHostG3(t *testing.T) {
	a := DeriveIssuer("Login.ACME.com.", "/iam")
	b := DeriveIssuer("login.acme.com", "/iam")
	if a != b {
		t.Fatalf("DeriveIssuer should normalize host: %q != %q", a, b)
	}
	if a != "https://login.acme.com/iam/oidc" {
		t.Fatalf("DeriveIssuer = %q", a)
	}
}
