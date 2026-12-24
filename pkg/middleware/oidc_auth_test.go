package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/identity"
)

// profilePolicyStubVerifier 是 contract.Verifier 的桩：用于验证 OIDCAuth 作为
// 默认 legacy 入口，对实际 sdk/rp 验签器返回的 profile sentinel 一律 fail-closed。
type profilePolicyStubVerifier struct {
	ident *contract.Identity
	err   error
}

func (v profilePolicyStubVerifier) Verify(context.Context, string) (*contract.Identity, error) {
	return v.ident, v.err
}

// TestOIDCAuth_DefaultEntryRejectsNonLegacyProfileSentinels 覆盖默认入口边界：
// 内置服务端 OIDCAuth 未注入任何 profile 放宽项（sdk/rp 默认 legacy），当验签器
// 因 token_profile（resource_delegated / 未知值）或 typ 拒绝令牌时，中间件必须
// 返回 401、不调用业务 handler、也不写入任何 OIDC identity。
func TestOIDCAuth_DefaultEntryRejectsNonLegacyProfileSentinels(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name string
		err  error
	}{
		{name: "resource_delegated rejected by default legacy verifier",
			err: fmt.Errorf("%w: resource_delegated", contract.ErrTokenProfileMismatch)},
		{name: "unknown profile rejected",
			err: fmt.Errorf("%w: future_profile", contract.ErrUnknownTokenProfile)},
		{name: "bad typ rejected",
			err: fmt.Errorf("%w: want at+jwt", contract.ErrBadTokenType)},
		{name: "missing resource claim rejected",
			err: fmt.Errorf("%w: user_id", contract.ErrMissingClaim)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nextCalled := false
			r := gin.New()
			r.Use(OIDCAuth(WithVerifier(profilePolicyStubVerifier{err: tc.err})))
			r.GET("/protected", func(ctx *gin.Context) {
				nextCalled = true
				ctx.Status(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req.Header.Set("Authorization", "Bearer rejected-token")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401, body=%s", w.Code, w.Body.String())
			}
			if nextCalled {
				t.Fatal("business handler must not run for a profile-rejected token")
			}
		})
	}
}

// TestOIDCAuth_DefaultEntryAcceptsLegacyIdentity 确认默认入口对旧 legacy access token
// 的行为不变：验签成功后写入身份并继续（TokenProfile 由底层 verifier 标为 legacy）。
func TestOIDCAuth_DefaultEntryAcceptsLegacyIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	legacy := &contract.Identity{
		PersonID:     "person-1",
		TenantID:     "tenant-1",
		UserID:       "user-1",
		ClientID:     "platform_admin_web",
		TokenProfile: contract.TokenProfileLegacy,
	}
	var got *contract.Identity
	r := gin.New()
	r.Use(OIDCAuth(WithVerifier(profilePolicyStubVerifier{ident: legacy})))
	r.GET("/protected", func(ctx *gin.Context) {
		got = identity.OIDCIdentityFromContext(ctx)
		ctx.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer legacy-token")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if got == nil {
		t.Fatal("legacy identity must be injected into request context")
	}
	if got.TokenProfile != contract.TokenProfileLegacy {
		t.Fatalf("TokenProfile = %q, want %q", got.TokenProfile, contract.TokenProfileLegacy)
	}
	if got.PersonID != "person-1" || got.UserID != "user-1" {
		t.Fatalf("unexpected identity: %+v", got)
	}
}
