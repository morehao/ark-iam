package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/pkg/oidcctx"
)

// TestSilentAuthResponseIssuer 验证 prompt=none 错误响应 iss 的解析顺序：
// 请求上下文中的 Host issuer（hostresolve 写入 oidcctx）优先；未命中回落静态平台 issuer。
func TestSilentAuthResponseIssuer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const staticIssuer = "https://iam.example.com/oidc"

	newCtx := func(ctx context.Context) *gin.Context {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/oidc/authorize?prompt=none", nil)
		req = req.WithContext(ctx)
		ctxGin, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctxGin.Request = req
		return ctxGin
	}

	t.Run("request oidcctx issuer wins", func(t *testing.T) {
		ctx := newCtx(oidcctx.WithIssuer(context.Background(), "https://login.acme.test/oidc"))
		require.Equal(t, "https://login.acme.test/oidc", silentAuthResponseIssuer(ctx, staticIssuer))
	})

	t.Run("falls back to static issuer", func(t *testing.T) {
		ctx := newCtx(context.Background())
		require.Equal(t, staticIssuer, silentAuthResponseIssuer(ctx, staticIssuer))
	})

	t.Run("empty when no request issuer and no static issuer", func(t *testing.T) {
		ctx := newCtx(context.Background())
		require.Equal(t, "", silentAuthResponseIssuer(ctx, ""))
	})
}
