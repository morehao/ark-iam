package oidcop

import (
	"context"
	"testing"

	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// TestGetClientByClientIDLoginURLUsesClientIssuer 覆盖多 issuer 登录跳转回归：
// D 租户（自定义域）的 client，其 LoginURL 必须指向 **client 自身 issuer**（D 域），
// 而不是进程静态 issuer（中央域）。否则 D 域 authorize 会被弹到中央域登录页，回调在中央域
// 完成时请求 issuer=中央，反查 D client 报 "client not found"（运行态实测的 bug）。
func TestGetClientByClientIDLoginURLUsesClientIssuer(t *testing.T) {
	db := testutil.SetupSQLite(t, &model.ApplicationClientEntity{})
	_ = db

	const (
		centralIssuer = "https://iam.example.com/oidc"      // 进程静态 issuer（WithIssuer 注入）
		dIssuer       = "https://tenant-a.example.com/oidc" // D client 自身 issuer
	)
	store := NewPersistentStore(WithIssuer(centralIssuer))

	// 两个不同 issuer 下各一个 client，code 相同（(issuer, code) 唯一）。
	require.NoError(t, db.Create(&model.ApplicationClientEntity{
		BaseEntity:   gormdao.BaseEntity{StringID: gormdao.StringID{ID: "client-central"}},
		Code:         "console",
		Issuer:       centralIssuer,
		Name:         "中央控制台客户端",
		RedirectURIs: model.RedirectURIList{"https://iam.example.com/admin/callback"},
		Status:       model.ApplicationClientStatusEnable,
	}).Error)
	require.NoError(t, db.Create(&model.ApplicationClientEntity{
		BaseEntity:   gormdao.BaseEntity{StringID: gormdao.StringID{ID: "client-d"}},
		Code:         "console",
		Issuer:       dIssuer,
		Name:         "D 控制台客户端",
		RedirectURIs: model.RedirectURIList{"https://tenant-a.example.com/admin/callback"},
		Status:       model.ApplicationClientStatusEnable,
	}).Error)

	// 在 D issuer 请求上下文反查：拿到的 client.LoginURL 必须落到 D issuer。
	ctxD := op.ContextWithIssuer(context.Background(), dIssuer)
	clientD, err := store.GetClientByClientID(ctxD, "console")
	require.NoError(t, err)
	require.Equal(t, dIssuer+"/sso-login?authRequestID=ar-1", clientD.(interface{ LoginURL(string) string }).LoginURL("ar-1"),
		"D client 的 LoginURL 必须指向其自身 issuer，而非进程静态 issuer")

	// 中央 issuer 上下文反查：LoginURL 落到中央 issuer（平台/共享客户端行为不变）。
	ctxC := op.ContextWithIssuer(context.Background(), centralIssuer)
	clientC, err := store.GetClientByClientID(ctxC, "console")
	require.NoError(t, err)
	require.Equal(t, centralIssuer+"/sso-login?authRequestID=ar-9", clientC.(interface{ LoginURL(string) string }).LoginURL("ar-9"),
		"中央 client 的 LoginURL 必须仍指向中央 issuer")
}
