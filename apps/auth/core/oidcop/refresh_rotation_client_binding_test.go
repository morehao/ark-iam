package oidcop

import (
	"context"
	"errors"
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
	otherIssuerCtx := op.ContextWithIssuer(context.Background(), "https://other.example.com/oidc")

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
	// refresh token 按 (issuer, token) 定位：别的 issuer 不能拿这把 token 续期。
	if _, err := storage.TokenRequestByRefreshToken(otherIssuerCtx, firstRefresh); !errors.Is(err, op.ErrInvalidRefreshToken) {
		t.Fatalf("cross-issuer TokenRequestByRefreshToken = %v, want ErrInvalidRefreshToken", err)
	}
	if _, _, err := storage.GetRefreshTokenInfo(otherIssuerCtx, clientCode, firstRefresh); !errors.Is(err, op.ErrInvalidRefreshToken) {
		t.Fatalf("cross-issuer GetRefreshTokenInfo = %v, want ErrInvalidRefreshToken", err)
	}
	// 与 zitadel op 的 ValidateRefreshTokenRequest 同口径：client.GetID() 必须等于
	// request.GetClientID()，否则刷新会被拒为 invalid_grant。
	clientEntity, err := storage.GetClientByClientID(ctx, refreshReq.GetClientID())
	if err != nil {
		t.Fatalf("GetClientByClientID failed: %v", err)
	}
	if clientEntity.GetID() != refreshReq.GetClientID() {
		t.Fatalf("initial refresh would be invalid_grant: client.GetID() = %q, request.GetClientID() = %q",
			clientEntity.GetID(), refreshReq.GetClientID())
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
	if rotatedRow.ExpiredAt == nil {
		t.Fatal("rotated refresh token has no expiration")
	}
	if remaining := time.Until(*rotatedRow.ExpiredAt); remaining < 29*24*time.Hour || remaining > 30*24*time.Hour+time.Minute {
		t.Fatalf("rotated refresh token ttl should follow client config (2592000s), got %v", remaining)
	}
	if rotatedRow.SessionID != "sid-1" {
		t.Fatalf("rotated refresh token lost sessionID: got %q", rotatedRow.SessionID)
	}
	if got := rotatedRow.AMR.Strings(); len(got) != 1 || got[0] != "pwd" {
		t.Fatalf("rotated refresh token amr = %v, want [pwd]", got)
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
	if _, err := storage.TokenRequestByRefreshToken(otherIssuerCtx, rotated); !errors.Is(err, op.ErrInvalidRefreshToken) {
		t.Fatalf("cross-issuer TokenRequestByRefreshToken(rotated) = %v, want ErrInvalidRefreshToken", err)
	}
	clientEntity2, err := storage.GetClientByClientID(ctx, refreshReq2.GetClientID())
	if err != nil {
		t.Fatalf("GetClientByClientID after rotation failed: %v", err)
	}
	if clientEntity2.GetID() != refreshReq2.GetClientID() {
		t.Fatalf("rotated refresh would be invalid_grant: client.GetID() = %q, request.GetClientID() = %q",
			clientEntity2.GetID(), refreshReq2.GetClientID())
	}
	if _, _, _, err := storage.CreateAccessAndRefreshTokens(ctx, refreshReq2, rotated); err != nil {
		t.Fatalf("second rotation failed: %v", err)
	}
}

// TestGrantFromRequestRejectsUnsupportedTokenRequest 固定 tokenGrant 的边界：
// 本实现只给授权码流与刷新流签发 refresh token（client_credentials 走
// CreateAccessToken），其他 op.TokenRequest 必须显式报错，而不是静默产出
// 丢失 client 归属的 token。
func TestGrantFromRequestRejectsUnsupportedTokenRequest(t *testing.T) {
	if _, err := grantFromRequest(&clientCredentialsTokenRequest{clientID: "headlamp_web"}); err == nil {
		t.Fatal("expected unsupported token request type to be rejected")
	}
}
