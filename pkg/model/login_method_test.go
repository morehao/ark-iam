package model

import (
	"reflect"
	"testing"
)

func TestAllLoginMethodsCanonicalOrder(t *testing.T) {
	got := AllLoginMethods()
	want := LoginMethodList{LoginMethodUsernamePassword, LoginMethodEmailPassword, LoginMethodPhonePassword}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AllLoginMethods() = %v, want %v", got, want)
	}
	// 返回值必须是新切片：调用方修改不得影响后续调用。
	got[0] = LoginMethod("mutated")
	if again := AllLoginMethods(); !reflect.DeepEqual(again, want) {
		t.Fatalf("AllLoginMethods() leaked shared slice: %v", again)
	}
}

func TestLoginMethodFor(t *testing.T) {
	cases := []struct {
		identifier LoginIdentifierType
		credential LoginCredentialType
		want       LoginMethod
		wantOK     bool
	}{
		{LoginIdentifierUsername, LoginCredentialPassword, LoginMethodUsernamePassword, true},
		{LoginIdentifierEmail, LoginCredentialPassword, LoginMethodEmailPassword, true},
		{LoginIdentifierPhone, LoginCredentialPassword, LoginMethodPhonePassword, true},
		// 未实现的验证码组合/未知凭证方式/未知标识类型一律不接受（fail-closed）。
		{LoginIdentifierEmail, LoginCredentialType("otp"), "", false},
		{LoginIdentifierPhone, LoginCredentialType("otp"), "", false},
		{LoginIdentifierType("wechat"), LoginCredentialPassword, "", false},
		{LoginIdentifierUsername, LoginCredentialType(""), "", false},
	}
	for _, c := range cases {
		got, ok := LoginMethodFor(c.identifier, c.credential)
		if ok != c.wantOK || got != c.want {
			t.Errorf("LoginMethodFor(%q,%q) = (%q,%v), want (%q,%v)", c.identifier, c.credential, got, ok, c.want, c.wantOK)
		}
	}
}

func TestNormalizeLoginMethods(t *testing.T) {
	cases := []struct {
		name   string
		in     LoginMethodList
		want   LoginMethodList
		wantOK bool
	}{
		{name: "nil", in: nil, want: LoginMethodList{}, wantOK: true},
		{name: "empty", in: LoginMethodList{}, want: LoginMethodList{}, wantOK: true},
		{
			name:   "all in reverse order",
			in:     LoginMethodList{LoginMethodPhonePassword, LoginMethodEmailPassword, LoginMethodUsernamePassword},
			want:   AllLoginMethods(),
			wantOK: true,
		},
		{
			name:   "dedupe",
			in:     LoginMethodList{LoginMethodEmailPassword, LoginMethodEmailPassword},
			want:   LoginMethodList{LoginMethodEmailPassword},
			wantOK: true,
		},
		{name: "invalid legacy identifier value", in: LoginMethodList{LoginMethod("email")}, want: nil, wantOK: false},
		{name: "reserved future otp not accepted yet", in: LoginMethodList{LoginMethod("email_otp")}, want: nil, wantOK: false},
		{name: "invalid", in: LoginMethodList{LoginMethodEmailPassword, LoginMethod("wechat_password")}, want: nil, wantOK: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := NormalizeLoginMethods(c.in)
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v", ok, c.wantOK)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("NormalizeLoginMethods() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestLoginMethodListIntersect(t *testing.T) {
	a := LoginMethodList{LoginMethodPhonePassword, LoginMethodUsernamePassword}
	b := LoginMethodList{LoginMethodEmailPassword, LoginMethodPhonePassword}
	got := a.Intersect(b)
	want := LoginMethodList{LoginMethodPhonePassword}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Intersect() = %v, want %v", got, want)
	}
	if got := a.Intersect(LoginMethodList{}); len(got) != 0 {
		t.Fatalf("Intersect empty = %v, want empty", got)
	}
	if !a.Contains(LoginMethodUsernamePassword) || a.Contains(LoginMethodEmailPassword) {
		t.Fatalf("Contains mismatch")
	}
}

func TestApplicationAllowedLoginMethodsDefaultsAndDisable(t *testing.T) {
	cases := []struct {
		name string
		app  *ApplicationEntity
		want LoginMethodList
	}{
		{name: "nil app => unrestricted", app: nil, want: AllLoginMethods()},
		{name: "zero value => legacy all enabled", app: &ApplicationEntity{}, want: AllLoginMethods()},
		{
			name: "only explicit disable or unknown denies",
			app: &ApplicationEntity{
				AllowUsernamePasswordLogin: AppUsernamePasswordLoginPolicyDisable,
				AllowEmailPasswordLogin:    AppEmailPasswordLoginPolicyEnable,
				AllowPhonePasswordLogin:    AppPhonePasswordLoginPolicy("unexpected"),
			},
			want: LoginMethodList{LoginMethodEmailPassword},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.app.AllowedLoginMethods(); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("AllowedLoginMethods() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestTenantAllowedLoginMethodsDefaultsAndDisable(t *testing.T) {
	cases := []struct {
		name   string
		tenant *TenantEntity
		want   LoginMethodList
	}{
		{name: "nil tenant => unrestricted", tenant: nil, want: AllLoginMethods()},
		{name: "zero value => legacy all enabled", tenant: &TenantEntity{}, want: AllLoginMethods()},
		{
			name: "all disabled",
			tenant: &TenantEntity{
				AllowUsernamePasswordLogin: TenantUsernamePasswordLoginPolicyDisable,
				AllowEmailPasswordLogin:    TenantEmailPasswordLoginPolicyDisable,
				AllowPhonePasswordLogin:    TenantPhonePasswordLoginPolicyDisable,
			},
			want: LoginMethodList{},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.tenant.AllowedLoginMethods(); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("AllowedLoginMethods() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestSetLoginMethodsWritesAllThreeSwitches(t *testing.T) {
	app := &ApplicationEntity{}
	app.SetLoginMethods(LoginMethodList{LoginMethodEmailPassword})
	if app.AllowUsernamePasswordLogin != AppUsernamePasswordLoginPolicyDisable ||
		app.AllowEmailPasswordLogin != AppEmailPasswordLoginPolicyEnable ||
		app.AllowPhonePasswordLogin != AppPhonePasswordLoginPolicyDisable {
		t.Fatalf("unexpected application switches: %+v", app)
	}
	tenant := &TenantEntity{}
	tenant.SetLoginMethods(LoginMethodList{LoginMethodUsernamePassword, LoginMethodPhonePassword})
	if tenant.AllowUsernamePasswordLogin != TenantUsernamePasswordLoginPolicyEnable ||
		tenant.AllowEmailPasswordLogin != TenantEmailPasswordLoginPolicyDisable ||
		tenant.AllowPhonePasswordLogin != TenantPhonePasswordLoginPolicyEnable {
		t.Fatalf("unexpected tenant switches: %+v", tenant)
	}
}
