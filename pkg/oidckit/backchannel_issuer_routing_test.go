package oidckit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postLogoutToken 以 form 形式向指定引擎 post logout_token，返回状态码。
func postLogoutToken(engine *gin.Engine, path, token string) int {
	form := url.Values{}
	form.Set("logout_token", token)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp := httptest.NewRecorder()
	engine.ServeHTTP(resp, req)
	return resp.Code
}

// TestBackChannelIssuerRouting_Isolation H-7：多 issuer 部署时，每个 back-channel 接收端
// 只接受 **自己 issuer** 的 logout_token，来自其它 issuer 的 token 一律 400 且**不触发**
// 本端的会话撤销回调。即按 issuer 分发：命中本 issuer → 200+撤销；跨 issuer → 隔离拒绝。
func TestBackChannelIssuerRouting_Isolation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		issuerA = "https://tenant-a.example.com/oidc"
		issuerB = "https://tenant-b.example.com/oidc"
		clientA = "tenant_a_console"
		clientB = "tenant_b_console"
	)
	// 两个 issuer 各自的签名密钥（隔离验签：A 的 token 用 B 的公钥验不过）。
	privA, sourceA, kidA := newTestKeyAndSource(t)
	privB, sourceB, _ := newTestKeyAndSource(t)
	_ = privB

	var revokedA, revokedB []*LogoutTokenClaims
	hA := NewBackChannelLogoutHandler(sourceA, issuerA, clientA, func(_ context.Context, c *LogoutTokenClaims) error {
		revokedA = append(revokedA, c)
		return nil
	})
	hB := NewBackChannelLogoutHandler(sourceB, issuerB, clientB, func(_ context.Context, c *LogoutTokenClaims) error {
		revokedB = append(revokedB, c)
		return nil
	})
	engine := gin.New()
	engine.POST("/bc/a", hA.Handler())
	engine.POST("/bc/b", hB.Handler())

	// 用 issuerA+clientA+kidA 签发一枚合法 logout_token（aud=clientA、iss=issuerA）。
	tokenA := buildTestLogoutTokenWithKID(t, privA, kidA, issuerA, clientA, "sid-a", "person-a", true)

	// 1) 命中 A 端：200 且触发 A 的撤销，B 不受影响。
	assert.Equal(t, http.StatusOK, postLogoutToken(engine, "/bc/a", tokenA))
	require.Len(t, revokedA, 1)
	assert.Equal(t, "sid-a", revokedA[0].SessionID)

	// 2) 同一 token 投到 B 端：issuer 不匹配 → 400，B 的撤销回调绝不触发（隔离）。
	assert.Equal(t, http.StatusBadRequest, postLogoutToken(engine, "/bc/b", tokenA))
	assert.Empty(t, revokedB, "跨 issuer 的 logout_token 不得触发其它 issuer 接收端的撤销")
	// B 端应记录本次无效投递（可观测），且 parse 失败。
	recentB := hB.Recent()
	require.Len(t, recentB, 1)
	assert.False(t, recentB[0].Valid)
}

// TestBackChannelIssuerRouting_DispatchByIssuer H-7：两个接收端并存时，各自 issuer 的 token
// 分别命中各自端点（按 issuer 正确分发），互不串台。
func TestBackChannelIssuerRouting_DispatchByIssuer(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const (
		issuerA = "https://a.example.com/oidc"
		issuerB = "https://b.example.com/oidc"
	)
	privA, sourceA, kidA := newTestKeyAndSource(t)
	privB, sourceB, kidB := newTestKeyAndSource(t)

	var hitA, hitB int
	hA := NewBackChannelLogoutHandler(sourceA, issuerA, "client-a", func(_ context.Context, _ *LogoutTokenClaims) error {
		hitA++
		return nil
	})
	hB := NewBackChannelLogoutHandler(sourceB, issuerB, "client-b", func(_ context.Context, _ *LogoutTokenClaims) error {
		hitB++
		return nil
	})
	engine := gin.New()
	engine.POST("/bc/a", hA.Handler())
	engine.POST("/bc/b", hB.Handler())

	tokenA := buildTestLogoutTokenWithKID(t, privA, kidA, issuerA, "client-a", "sid-a", "person-a", true)
	tokenB := buildTestLogoutTokenWithKID(t, privB, kidB, issuerB, "client-b", "sid-b", "person-b", true)

	// A 的 token 只命中 A。
	assert.Equal(t, http.StatusOK, postLogoutToken(engine, "/bc/a", tokenA))
	assert.Equal(t, http.StatusBadRequest, postLogoutToken(engine, "/bc/a", tokenB)) // 投错端点 → 400
	assert.Equal(t, http.StatusOK, postLogoutToken(engine, "/bc/b", tokenB))
	assert.Equal(t, http.StatusBadRequest, postLogoutToken(engine, "/bc/b", tokenA))

	assert.Equal(t, 1, hitA, "只有 A 的合法 token 触发 A 的撤销")
	assert.Equal(t, 1, hitB, "只有 B 的合法 token 触发 B 的撤销")
}
