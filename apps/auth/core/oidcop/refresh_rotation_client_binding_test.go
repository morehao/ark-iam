package oidcop

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// TestRefreshTokenRotationKeepsClientBinding 覆盖轮换后 refresh token 的 client 归属：
// 刷新流（*refreshTokenRequest）也要像授权码流一样把 clientID 落到新行，
// 否则下一次刷新在 ValidateRefreshTokenRequest 的 client.GetID() ==
// request.GetClientID() 校验处 invalid_grant（Headlamp 10 分钟掉登录的根因）。
func TestRefreshTokenRotationKeepsClientBinding(t *testing.T) {
	const (
		issuer     = "https://iam.example.com/oidc"
		clientCode = "headlamp_web"
		clientID   = "acl-headlamp-web"
	)
	ctx := op.ContextWithIssuer(context.Background(), issuer)

	users := []model.UserEntity{
		{BaseEntity: gormdao.BaseEntity{StringID: gormdao.StringID{ID: "21"}}, TenantID: "7", PersonID: "88"},
	}
	storage, db := newTenantClaimTestStore(t, users)

	if err := db.Create(&model.ApplicationClientEntity{
		BaseEntity:      gormdao.BaseEntity{StringID: gormdao.StringID{ID: clientID}},
		Code:            clientCode,
		Issuer:          issuer,
		GrantTypes:      model.GrantTypeList{model.GrantTypeAuthorizationCode, model.GrantTypeRefreshToken},
		AccessTokenTTL:  3600,
		RefreshTokenTTL: 2592000,
	}).Error; err != nil {
		t.Fatalf("seed application client: %v", err)
	}

	authReq := &AuthRequest{
		Subject:   BuildSubject("88"),
		ClientID:  clientCode,
		TenantID:  "7",
		SessionID: "sid-1",
		Scopes:    []string{oidc.ScopeOpenID, oidc.ScopeProfile, "offline_access"},
		AMR:       []string{"pwd"},
	}
	_, firstRefresh, firstExp, err := storage.CreateAccessAndRefreshTokens(ctx, authReq, "")
	if err != nil {
		t.Fatalf("grant token creation failed: %v", err)
	}
	if remaining := time.Until(firstExp); remaining < 59*time.Minute || remaining > 61*time.Minute {
		t.Fatalf("access token ttl should follow client config (3600s), got %v", remaining)
	}

	// 第一次续期：模拟 OP 从 refresh token 还原请求后校验 client。
	refreshReq, err := storage.TokenRequestByRefreshToken(ctx, firstRefresh)
	if err != nil {
		t.Fatalf("TokenRequestByRefreshToken(first) failed: %v", err)
	}
	if got := refreshReq.GetClientID(); got != clientCode {
		t.Fatalf("initial refresh request clientID = %q, want %q", got, clientCode)
	}
	_, rotated, rotatedExp, err := storage.CreateAccessAndRefreshTokens(ctx, refreshReq, firstRefresh)
	if err != nil {
		t.Fatalf("first rotation failed: %v", err)
	}

	var rotatedRow model.RefreshTokenEntity
	if err := db.Table(model.TableNameRefreshToken).
		Where("token = ?", hashToken(rotated)).First(&rotatedRow).Error; err != nil {
		t.Fatalf("rotated refresh token not stored: %v", err)
	}
	if rotatedRow.ApplicationClientID != clientID {
		t.Fatalf("rotated refresh token lost client binding: application_client_id = %q, want %q",
			rotatedRow.ApplicationClientID, clientID)
	}
	if rotatedRow.Issuer != issuer {
		t.Fatalf("rotated refresh token issuer = %q, want %q", rotatedRow.Issuer, issuer)
	}
	if remaining := time.Until(rotatedExp); remaining < 59*time.Minute || remaining > 61*time.Minute {
		t.Fatalf("refreshed access token ttl should follow client config (3600s), got %v", remaining)
	}

	// 第二次续期：用轮换出的 token 再还原一次，client 归属必须还是同一个
	// （这正是没有修复时返回 invalid_grant 的那一步）。
	refreshReq2, err := storage.TokenRequestByRefreshToken(ctx, rotated)
	if err != nil {
		t.Fatalf("TokenRequestByRefreshToken(rotated) failed: %v", err)
	}
	if got := refreshReq2.GetClientID(); got != clientCode {
		t.Fatalf("rotated refresh request clientID = %q, want %q", got, clientCode)
	}
	if _, _, _, err := storage.CreateAccessAndRefreshTokens(ctx, refreshReq2, rotated); err != nil {
		t.Fatalf("second rotation failed: %v", err)
	}
}
