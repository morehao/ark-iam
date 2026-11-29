package tenant

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// seedIssuerRefreshToken 播种一条未撤销、携带指定 issuer 的 refresh token。
func seedIssuerRefreshToken(t *testing.T, db *gorm.DB, id, personID, tenantID, issuer string) {
	t.Helper()
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.RefreshTokenEntity{
		PersonID: personID,
		TenantID: tenantID,
		Issuer:   issuer,
		Token:    "tok-" + id,
	}).Error, "seed refresh token %s", id)
	_ = id
}

// tokenRevokedAt 返回某 token 的 revoked_at（nil 表示未撤销）。
func tokenRevokedAt(t *testing.T, db *gorm.DB, token string) *time.Time {
	t.Helper()
	var tk model.RefreshTokenEntity
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("token = ?", token).First(&tk).Error)
	return tk.RevokedAt
}

// TestRevokeMemberSessionsByIssuer_ScopesToIssuerOnly 验证 DG-SESSION-2：
// offboard 按 (tenant, issuer) 撤销，只撤该 issuer 范围的 refresh token 与 SSO 会话，
// 不波及同一自然人/租户下其它 issuer 的会话（不 person 级全撤）。
func TestRevokeMemberSessionsByIssuer_ScopesToIssuerOnly(t *testing.T) {
	db := setupTenantTestEnv(t)
	ctx := context.Background()

	suffix := time.Now().UnixNano()
	tenantD := "tenant-d"
	personA := "person-a"
	dIssuer := "https://d-issuer.example.com/oidc" // offboard 目标的 D issuer
	oIssuer := "https://platform.example.com/oidc" // 其它 issuer（平台中央），不应被波及

	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.UserEntity{
		TenantID: tenantD,
		PersonID: personA,
		Name:     "member",
	}).Error)

	// 同一个人在该租户下持有两个 issuer 的 refresh token。
	seedIssuerRefreshToken(t, db, "rt-d", personA, tenantD, dIssuer)
	seedIssuerRefreshToken(t, db, "rt-o", personA, tenantD, oIssuer)

	// 播种两条分属不同 issuer 的 SSO 会话。
	ssos := sso.NewSSOSessionStore()
	sidDCtx := context.WithValue(ctx, sso.ContextKeyIssuer, dIssuer)
	sidD, err := ssos.CreateSession(sidDCtx, personA, []string{"pwd"})
	require.NoError(t, err)
	sidOCtx := context.WithValue(ctx, sso.ContextKeyIssuer, oIssuer)
	sidO, err := ssos.CreateSession(sidOCtx, personA, []string{"pwd"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ssos.RevokeSessionsByPersonID(ctx, personA) })
	_ = suffix

	require.NoError(t, RevokeMemberSessionsByIssuer(ctx, tenantD, dIssuer))

	// refresh token：D issuer 被撤、其它 issuer 完好。
	require.NotNil(t, tokenRevokedAt(t, db, "tok-rt-d"), "offboard 目标 issuer 的 refresh token 应被撤销")
	require.Nil(t, tokenRevokedAt(t, db, "tok-rt-o"), "其它 issuer 的 refresh token 不得被波及")

	// SSO 会话：D issuer 的会话失效（查不到）、其它 issuer 的会话仍有效。
	_, err = ssos.ValidateSession(ctx, sidD)
	require.Error(t, err, "D issuer 的 SSO 会话应已撤销")
	remainO, err := ssos.ValidateSession(ctx, sidO)
	require.NoError(t, err)
	require.Equal(t, personA, remainO, "其它 issuer 的 SSO 会话必须保持，不得 person 级全撤")
}

// TestRevokeMemberSessionsByIssuer_EmptyIssuerFallsBackToPerson 验证：issuer 为空时
// 退化为 person 级全撤（回退语义），确保两种撤销并集都被覆盖。
func TestRevokeMemberSessionsByIssuer_EmptyIssuerFallsBackToPerson(t *testing.T) {
	db := setupTenantTestEnv(t)
	ctx := context.Background()

	tenantD := "tenant-d"
	personA := "person-a"
	require.NoError(t, db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.UserEntity{
		TenantID: tenantD,
		PersonID: personA,
		Name:     "member",
	}).Error)
	seedIssuerRefreshToken(t, db, "rt-1", personA, tenantD, "iss-a")
	seedIssuerRefreshToken(t, db, "rt-2", personA, tenantD, "iss-b")

	require.NoError(t, RevokeMemberSessionsByIssuer(ctx, tenantD, ""))

	require.NotNil(t, tokenRevokedAt(t, db, "tok-rt-1"))
	require.NotNil(t, tokenRevokedAt(t, db, "tok-rt-2"))
}
