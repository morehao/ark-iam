package svcauth

import (
	"context"
	"testing"

	"github.com/gin-gonic/gin"

	appconfig "github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoauth"
	"github.com/morehao/ark-iam/pkg/code"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/golib/biz/gcontext"
)

// logoutAllPersonCtx 构造带 person 身份与请求 issuer 的登出 ctx，
// 并返回填充好 Operator 的请求体（身份走 DTO 的 Operator，不走 ctx）。
func logoutAllPersonCtx(t *testing.T, personID, issuer string) (context.Context, *dtoauth.LogoutAllReq) {
	t.Helper()
	ginCtx, _ := gin.CreateTestContext(nil)
	ginCtx.Request = httptestRequest(t)
	ginCtx.Set(gcontext.KeyPersonID, personID)
	ctx := requestCtx(ginCtx)
	if issuer != "" {
		ctx = oidcctx.WithIssuer(ctx, issuer)
	}
	return ctx, &dtoauth.LogoutAllReq{Operator: operatorOf(ginCtx)}
}

// TestLogoutAllDHostReturns410 D 租户 Host（请求 issuer != 平台中央 issuer）的 /logoutAll
// 必须 fail-closed 返回 410（DG-LOGOUT-1 / I-4）：D Host 不支持跨 issuer 全局登出，
// 且**不得**退化为 person 级全撤（不得撤销任何 refresh token）。
func TestLogoutAllDHostReturns410(t *testing.T) {
	const central = "https://platform.example.com/oidc"
	prevConf := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{Issuer: central}}
	defer func() { appconfig.Conf = prevConf }()

	var revokeCalled bool
	restore := swapRefreshTokenStoreFactory(func() authRefreshTokenStore {
		return &fakeAuthRefreshTokenStore{
			revokeByPersonIDFunc: func(ctx context.Context, personID string) error {
				revokeCalled = true
				return nil
			},
		}
	})
	defer restore()

	svc := &authSvc{}
	ctx, req := logoutAllPersonCtx(t, "person-d", "https://tenant-d.example.com/oidc")
	err := svc.LogoutAll(ctx, req)
	assertCode(t, err, code.AuthLogoutAllDisabledError)
	if revokeCalled {
		t.Fatal("D Host /logoutAll 返回 410 时不得撤销任何会话")
	}
}

// TestLogoutAllPlatformHostRevokesPlatform 平台 Host（请求 issuer == 平台中央 issuer）
// 放行 person 级全局登出：调用撤销并成功返回（I-5 平台侧语义保留）。
func TestLogoutAllPlatformHostRevokesPlatform(t *testing.T) {
	const central = "https://platform.example.com/oidc"
	prevConf := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{Issuer: central}}
	defer func() { appconfig.Conf = prevConf }()

	var revokedPersonID string
	restore := swapRefreshTokenStoreFactory(func() authRefreshTokenStore {
		return &fakeAuthRefreshTokenStore{
			revokeByPersonIDFunc: func(ctx context.Context, personID string) error {
				revokedPersonID = personID
				return nil
			},
		}
	})
	defer restore()

	svc := &authSvc{}
	ctx, req := logoutAllPersonCtx(t, "person-p", central)
	if err := svc.LogoutAll(ctx, req); err != nil {
		t.Fatalf("platform host LogoutAll should succeed, got %v", err)
	}
	if revokedPersonID != "person-p" {
		t.Fatalf("platform host LogoutAll should revoke person tokens, got %q", revokedPersonID)
	}
}

// TestLogoutAllNoIssuerTreatedAsPlatform 缺少请求 issuer（无 Host binding 的默认入口）
// 视同平台 Host：放行 person 级登出，不误判为 D Host 而拒绝。
func TestLogoutAllNoIssuerTreatedAsPlatform(t *testing.T) {
	prevConf := appconfig.Conf
	appconfig.Conf = &pkgconfig.Config{OIDC: pkgconfig.OIDC{Issuer: "https://platform.example.com/oidc"}}
	defer func() { appconfig.Conf = prevConf }()

	var revokedPersonID string
	restore := swapRefreshTokenStoreFactory(func() authRefreshTokenStore {
		return &fakeAuthRefreshTokenStore{
			revokeByPersonIDFunc: func(ctx context.Context, personID string) error {
				revokedPersonID = personID
				return nil
			},
		}
	})
	defer restore()

	svc := &authSvc{}
	ctx, req := logoutAllPersonCtx(t, "person-n", "")
	if err := svc.LogoutAll(ctx, req); err != nil {
		t.Fatalf("no-issuer LogoutAll should succeed, got %v", err)
	}
	if revokedPersonID != "person-n" {
		t.Fatalf("no-issuer LogoutAll should revoke person tokens, got %q", revokedPersonID)
	}
}
