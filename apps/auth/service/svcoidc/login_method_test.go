package svcoidc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/op"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objauth"
	"github.com/morehao/ark-iam/pkg/oidcctx"
	"github.com/morehao/ark-iam/pkg/testsetup"
	"github.com/morehao/golib/gerror"
)

// 本文件覆盖登录方式门禁（应用级 ∩ D 租户级）与 /oidc/login-config 的生效登录方式：
//   - CompleteLogin：在密码校验前按生效集合拒绝未开放的组合登录方式（110019），写失败审计，
//     不调用密码认证；空标识跳过门禁由下游判 AuthIdentifierRequiredError；策略求值系统错误
//     返回 OIDCServerError。
//   - LoginConfig：返回与登录门禁同源的生效集合（非 nil，[] 表示全关），保留品牌字段与
//     allowPersonCreateTenant；策略求值错误 fail-closed 为 OIDCServerError；无效票据仍
//     OIDCSessionNotFound。
//   - requestIssuer：oidcctx（入口 Host 解析）优先于 op.IssuerFromContext。
//
// 夹具：SQLite（真实 dao + 租户插件）+ 内存 ProtocolStateStore（不依赖 Redis/OP 协议栈），
// 因此不触碰真实库/Redis，断言完全确定。issuer 按生产自定义 handler 的方式由
// oidcctx.WithIssuer 注入请求 ctx。

const (
	loginMethodTestPlatformIssuer  = "https://iam.example.com/oidc"
	loginMethodTestDedicatedIssuer = "https://login.acme.example.com/oidc"
)

// loginMethodTestStopAfterGate 作为 fake 密码认证的返回值：到达密码认证即说明门禁已放行，
// 不再继续走后续发码/会话链路（本文件只关心门禁与 login-config）。
var errLoginMethodTestStopAfterGate = errors.New("login method gate passed: stop before password auth")

// loginMethodTestStore 只覆盖 AuthRequestByID：按 id 返回预置票据；其余协议态方法由
// 同包 stubProtocolStateStore 提供空实现，避免依赖 Redis。
type loginMethodTestStore struct {
	stubProtocolStateStore
	reqs map[string]op.AuthRequest
}

func (s *loginMethodTestStore) AuthRequestByID(_ context.Context, id string) (op.AuthRequest, error) {
	req, ok := s.reqs[id]
	if !ok {
		return nil, oidcop.ErrSessionNotFound
	}
	return req, nil
}

type loginMethodTestEnv struct {
	db         *gorm.DB
	store      *loginMethodTestStore
	svc        *oidcAuthSvc
	authCalls  int
	lastAuthID string
}

func newLoginMethodTestEnv(t *testing.T, authErr error) *loginMethodTestEnv {
	t.Helper()
	// 本文件用 SQLite 覆盖全局 iam 库，Cleanup 会清掉全局注册（testutil.SetupSQLite 行为）。
	// 文件名字典序排在 login_log_test.go 之后，而后者收尾后 testsetup 的 sync.Once 已消费，
	// 若直接清空注册会让后续依赖全局库的用例拿到 nil。因此这里在 SQLite 清理完成后
	// （t.Cleanup 为 LIFO：先 SetupSQLite 清理、后本回调）重建 testsetup 环境。
	testsetup.Initialize(testsetup.AppNameAuth)
	t.Cleanup(func() {
		testsetup.Done(testsetup.AppNameAuth)
		testsetup.Initialize(testsetup.AppNameAuth)
	})
	db := testutil.SetupSQLite(t,
		&model.ApplicationEntity{},
		&model.ApplicationClientEntity{},
		&model.TenantEntity{},
		&model.AuditLogEntity{},
	)
	if authErr == nil {
		authErr = errLoginMethodTestStopAfterGate
	}
	store := &loginMethodTestStore{reqs: map[string]op.AuthRequest{}}
	storage := oidcop.NewOIDCStorage(store, nil, nil, "")
	env := &loginMethodTestEnv{
		db:    db,
		store: store,
		svc: &oidcAuthSvc{
			db:       dbclient.IamDB,
			provider: &OIDCProvider{Storage: storage},
		},
	}
	env.svc.authSvc = &fakePasswordAuthenticator{
		authenticate: func(_ context.Context, identifier, _ string) (*model.PersonEntity, *model.UserEntity, []objauth.TenantOption, error) {
			env.authCalls++
			env.lastAuthID = identifier
			return nil, nil, nil, authErr
		},
	}
	return env
}

func loginMethodTestContext(issuer string) context.Context {
	ctx := context.Background()
	if issuer == "" {
		return ctx
	}
	return oidcctx.WithIssuer(ctx, issuer)
}

func (e *loginMethodTestEnv) addAuthRequest(id, clientID string) {
	e.store.reqs[id] = &oidcop.AuthRequest{
		ID:           id,
		ClientID:     clientID,
		RedirectURI:  "https://client.example.com/callback",
		Scopes:       []string{"openid"},
		ResponseType: "code",
		ResponseMode: "query",
		ExpiresAt:    time.Now().Add(time.Hour),
	}
}

// loginMethodsPtr 返回显式登录方式集合指针：nil 表示不调用 SetLoginMethods（保留零值/库默认），
// 指向空集合表示显式全关。
func loginMethodsPtr(methods ...model.LoginMethod) *model.LoginMethodList {
	list := model.LoginMethodList(methods)
	return &list
}

// seedLoginMethodApp 建应用 + 绑定客户端（issuer 与请求 issuer 匹配，客户端挂到该应用）。
func seedLoginMethodApp(t *testing.T, db *gorm.DB, clientID, issuer string, methods *model.LoginMethodList, allowCreateTenant bool) *model.ApplicationEntity {
	t.Helper()
	app := &model.ApplicationEntity{
		Code:         "app_" + clientID,
		Name:         "应用-" + clientID,
		LogoURL:      "https://app.example.com/logo.png",
		HomepageURL:  "https://app.example.com",
		Status:       model.AppStatusEnable,
		RoleTemplate: model.RoleTemplateItemList{},
	}
	if allowCreateTenant {
		app.AllowPersonCreateTenant = model.AppPersonCreateTenantPolicyEnable
	} else {
		app.AllowPersonCreateTenant = model.AppPersonCreateTenantPolicyDisable
	}
	if methods != nil {
		app.SetLoginMethods(*methods)
	}
	seedCtx := dbclient.CrossTenantContext(context.Background())
	require.NoError(t, db.WithContext(seedCtx).Create(app).Error)

	client := &model.ApplicationClientEntity{
		AppID:                  app.ID,
		Code:                   clientID,
		Issuer:                 issuer,
		Name:                   "客户端-" + clientID,
		RedirectURIs:           model.RedirectURIList{"https://client.example.com/callback"},
		PostLogoutRedirectURIs: model.PostLogoutRedirectURIList{},
		GrantTypes:             model.GrantTypeList{model.GrantTypeAuthorizationCode},
		ResponseTypes:          model.ResponseTypeList{model.ResponseTypeCode},
		AllowedOrigins:         model.AllowedOriginList{},
		DefaultScopes:          model.DefaultScopeList{model.ScopeOpenID},
		Status:                 model.ApplicationClientStatusEnable,
	}
	require.NoError(t, db.WithContext(seedCtx).Create(client).Error)
	return app
}

func seedLoginMethodTenant(t *testing.T, db *gorm.DB, code, issuer string, mode model.TenantIsolationMode, methods *model.LoginMethodList) *model.TenantEntity {
	t.Helper()
	tenant := &model.TenantEntity{
		Code:          code,
		Name:          code,
		Status:        model.TenantStatusActive,
		IsolationMode: mode,
		Issuer:        issuer,
	}
	if methods != nil {
		tenant.SetLoginMethods(*methods)
	}
	seedCtx := dbclient.CrossTenantContext(context.Background())
	require.NoError(t, db.WithContext(seedCtx).Create(tenant).Error)
	return tenant
}

// newClosedLoginMethodTestDB 返回底层连接已关闭的 *gorm.DB，用于模拟策略求值时的数据库故障。
func newClosedLoginMethodTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:login_method_closed?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	return db
}

func requireLoginMethodErrorCode(t *testing.T, err error, want int) {
	t.Helper()
	require.Error(t, err)
	var gerr gerror.Error
	require.ErrorAs(t, err, &gerr)
	require.Equal(t, want, gerr.Code)
}

func loadLoginMethodAuditRows(t *testing.T) []model.AuditLogEntity {
	t.Helper()
	readCtx := dbclient.CrossTenantContext(context.Background())
	db := dbclient.IamDB(readCtx)
	require.NotNil(t, db, "测试库必须已注册")
	var rows []model.AuditLogEntity
	require.NoError(t, db.WithContext(readCtx).Order("created_at asc").Find(&rows).Error)
	return rows
}

// TestCompleteLoginEnforcesApplicationLoginMethods 覆盖应用级门禁：
// 未开放方式在密码认证之前被拒（110019），已开放方式继续走到密码认证。
func TestCompleteLoginEnforcesApplicationLoginMethods(t *testing.T) {
	cases := []struct {
		name       string
		clientID   string
		identifier string
		methods    *model.LoginMethodList
		wantAllow  bool
	}{
		{
			name:       "app allows only email rejects username",
			clientID:   "mail_only_client",
			identifier: "alice",
			methods:    loginMethodsPtr(model.LoginMethodEmailPassword),
		},
		{
			name:       "app allows only email allows email",
			clientID:   "mail_only_client",
			identifier: "alice@example.com",
			methods:    loginMethodsPtr(model.LoginMethodEmailPassword),
			wantAllow:  true,
		},
		{
			name:       "app disables phone rejects phone",
			clientID:   "no_phone_client",
			identifier: "13800138000",
			methods:    loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword),
		},
		{
			name:       "app disables phone allows username",
			clientID:   "no_phone_client",
			identifier: "alice",
			methods:    loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword),
			wantAllow:  true,
		},
		{
			name:       "default app policy allows all methods",
			clientID:   "default_client",
			identifier: "13800138000",
			methods:    nil,
			wantAllow:  true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLoginMethodTestEnv(t, nil)
			seedLoginMethodApp(t, env.db, tc.clientID, loginMethodTestPlatformIssuer, tc.methods, false)
			env.addAuthRequest("ar-app", tc.clientID)

			_, err := env.svc.CompleteLogin(loginMethodTestContext(loginMethodTestPlatformIssuer), &dtooidc.OIDCLoginReq{
				AuthRequestID: "ar-app",
				Identifier:    tc.identifier,
				Password:      "Password1",
			})
			if tc.wantAllow {
				require.ErrorIs(t, err, errLoginMethodTestStopAfterGate)
				require.Equal(t, 1, env.authCalls)
				require.Equal(t, tc.identifier, env.lastAuthID)
				return
			}
			requireLoginMethodErrorCode(t, err, code.AuthLoginMethodNotAllowedError)
			require.Zero(t, env.authCalls, "密码认证不得在登录方式被拒后被调用")
			require.Empty(t, env.lastAuthID)
		})
	}
}

// TestCompleteLoginUnsupportedLoginMethodValuesFailClosed 旧值（标识类型 "email"）与预留未实现
// 的组合（email_otp / phone_otp）都不是有效登录方式：经策略写入口写入时落为全关，库里直接写入
// 非法开关值也按关闭处理（fail-closed），/oidc/login-config 不得下发、/oidc/login 不得放行。
func TestCompleteLoginUnsupportedLoginMethodValuesFailClosed(t *testing.T) {
	const dIssuer = loginMethodTestDedicatedIssuer
	cases := []struct {
		name       string
		identifier string
		setup      func(t *testing.T, env *loginMethodTestEnv, clientID string)
	}{
		{
			name:       "legacy identifier value email is not a valid policy",
			identifier: "alice@example.com",
			setup: func(t *testing.T, env *loginMethodTestEnv, clientID string) {
				seedLoginMethodApp(t, env.db, clientID, dIssuer, loginMethodsPtr(model.LoginMethod("email")), false)
			},
		},
		{
			name:       "reserved email_otp does not allow email password login",
			identifier: "alice@example.com",
			setup: func(t *testing.T, env *loginMethodTestEnv, clientID string) {
				seedLoginMethodApp(t, env.db, clientID, dIssuer, loginMethodsPtr(model.LoginMethod("email_otp")), false)
			},
		},
		{
			name:       "reserved phone_otp does not allow phone password login",
			identifier: "13800138000",
			setup: func(t *testing.T, env *loginMethodTestEnv, clientID string) {
				seedLoginMethodApp(t, env.db, clientID, dIssuer, loginMethodsPtr(model.LoginMethod("phone_otp")), false)
			},
		},
		{
			name:       "invalid stored switch value fails closed",
			identifier: "alice@example.com",
			setup: func(t *testing.T, env *loginMethodTestEnv, clientID string) {
				app := seedLoginMethodApp(t, env.db, clientID, dIssuer, loginMethodsPtr(model.LoginMethodEmailPassword), false)
				seedCtx := dbclient.CrossTenantContext(context.Background())
				require.NoError(t, env.db.WithContext(seedCtx).Model(app).Update("allow_email_password_login", "email_otp").Error)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLoginMethodTestEnv(t, nil)
			tc.setup(t, env, "unsupported_client")
			env.addAuthRequest("ar-unsupported", "unsupported_client")

			// /oidc/login-config：非法/未实现值不得被当作有效方式下发。
			cfg, err := env.svc.LoginConfig(loginMethodTestContext(dIssuer), "ar-unsupported")
			require.NoError(t, err)
			require.NotNil(t, cfg.LoginMethods)
			require.Empty(t, cfg.LoginMethods)

			// /oidc/login：对应标识的密码登录被拒，密码认证不得被调用。
			_, err = env.svc.CompleteLogin(loginMethodTestContext(dIssuer), &dtooidc.OIDCLoginReq{
				AuthRequestID: "ar-unsupported",
				Identifier:    tc.identifier,
				Password:      "Password1",
			})
			requireLoginMethodErrorCode(t, err, code.AuthLoginMethodNotAllowedError)
			require.Zero(t, env.authCalls)
		})
	}
}

// TestCompleteLoginRejectedLoginMethodWritesAuditDetail 被拒时写登录失败审计，
// detail 含方式与原因（可聚合指标来源），且不改授权票据状态。
func TestCompleteLoginRejectedLoginMethodWritesAuditDetail(t *testing.T) {
	env := newLoginMethodTestEnv(t, nil)
	seedLoginMethodApp(t, env.db, "audit_client", loginMethodTestPlatformIssuer, loginMethodsPtr(model.LoginMethodEmailPassword), false)
	env.addAuthRequest("ar-audit", "audit_client")

	_, err := env.svc.CompleteLogin(loginMethodTestContext(loginMethodTestPlatformIssuer), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-audit",
		Identifier:    "alice",
		Password:      "Password1",
	})
	requireLoginMethodErrorCode(t, err, code.AuthLoginMethodNotAllowedError)
	require.Zero(t, env.authCalls)

	rows := loadLoginMethodAuditRows(t)
	require.Len(t, rows, 1)
	require.Equal(t, model.AuditActionLogin, rows[0].Action)
	require.Equal(t, model.AuditResultFailure, rows[0].Result)
	require.Equal(t, model.AuditTargetTypePerson, rows[0].TargetType)
	require.Equal(t, "audit_client", rows[0].ClientID)
	require.Contains(t, rows[0].Detail, "method:username_password")
	require.Contains(t, rows[0].Detail, "reason:login method not allowed")

	stored, ok := env.store.reqs["ar-audit"].(*oidcop.AuthRequest)
	require.True(t, ok)
	require.False(t, stored.Done(), "登录方式被拒不得完成授权票据")
}

// TestCrossIssuerAuthRequestRejected 票据固化的 issuer 必须与本次请求可信 issuer 一致：
// 把 D Host 的授权票据提交到中央 Host 的 /oidc/login 或 /oidc/login-config 时，若按请求
// issuer 求策略会解析不到应用/D 租户而回落全部允许，绕过登录方式门禁；现统一按无效票据拒绝
// （OIDCSessionNotFound），密码认证不得被调用；匹配 issuer 时仍正常求值。
func TestCrossIssuerAuthRequestRejected(t *testing.T) {
	const dIssuer = loginMethodTestDedicatedIssuer
	env := newLoginMethodTestEnv(t, nil)
	seedLoginMethodApp(t, env.db, "d_cross_client", dIssuer, loginMethodsPtr(model.LoginMethodEmailPassword), false)
	seedLoginMethodTenant(t, env.db, "t_cross", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodEmailPassword))
	env.addAuthRequest("ar-cross", "d_cross_client")
	env.store.reqs["ar-cross"].(*oidcop.AuthRequest).Issuer = dIssuer

	// 跨 Host：提交到中央 issuer → 无效票据，门禁/密码认证均不执行。
	_, err := env.svc.CompleteLogin(loginMethodTestContext(loginMethodTestPlatformIssuer), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-cross",
		Identifier:    "alice",
		Password:      "Password1",
	})
	requireLoginMethodErrorCode(t, err, code.OIDCSessionNotFound)
	require.Zero(t, env.authCalls, "跨 issuer 票据不得进入密码认证")

	_, err = env.svc.LoginConfig(loginMethodTestContext(loginMethodTestPlatformIssuer), "ar-cross")
	requireLoginMethodErrorCode(t, err, code.OIDCSessionNotFound)

	// 匹配 issuer：策略按 D 租户级 email 求值；email 通过门禁进入密码认证（fake 提前停止）。
	resp, err := env.svc.LoginConfig(loginMethodTestContext(dIssuer), "ar-cross")
	require.NoError(t, err)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, resp.LoginMethods)

	_, err = env.svc.CompleteLogin(loginMethodTestContext(dIssuer), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-cross",
		Identifier:    "alice@example.com",
		Password:      "Password1",
	})
	require.ErrorIs(t, err, errLoginMethodTestStopAfterGate)
	require.Equal(t, 1, env.authCalls)
}

// TestCompleteLoginEnforcesDedicatedTenantLoginMethods 覆盖 D 租户级门禁与交集语义：
// 请求 issuer 命中 dedicated 租户时，生效集合 = 应用级 ∩ 租户级。
func TestCompleteLoginEnforcesDedicatedTenantLoginMethods(t *testing.T) {
	const dIssuer = loginMethodTestDedicatedIssuer
	cases := []struct {
		name       string
		clientID   string
		identifier string
		setup      func(t *testing.T, env *loginMethodTestEnv)
		wantAllow  bool
	}{
		{
			name:       "D tenant phone-only rejects username",
			clientID:   "d_client",
			identifier: "alice",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "d_client", dIssuer, nil, false)
				seedLoginMethodTenant(t, env.db, "t_phone", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
		},
		{
			name:       "D tenant phone-only allows phone",
			clientID:   "d_client",
			identifier: "13800138000",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "d_client", dIssuer, nil, false)
				seedLoginMethodTenant(t, env.db, "t_phone", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
			wantAllow: true,
		},
		{
			name:       "empty intersection rejects username",
			clientID:   "empty_client",
			identifier: "alice",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "empty_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword), false)
				seedLoginMethodTenant(t, env.db, "t_empty", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
		},
		{
			name:       "empty intersection rejects phone",
			clientID:   "empty_client",
			identifier: "13800138000",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "empty_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword), false)
				seedLoginMethodTenant(t, env.db, "t_empty", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
		},
		{
			name:       "empty intersection rejects email",
			clientID:   "empty_client",
			identifier: "alice@example.com",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "empty_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword), false)
				seedLoginMethodTenant(t, env.db, "t_empty", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
		},
		{
			name:       "intersection allows email common to both layers",
			clientID:   "intersect_client",
			identifier: "alice@example.com",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "intersect_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword), false)
				seedLoginMethodTenant(t, env.db, "t_intersect", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodEmailPassword, model.LoginMethodPhonePassword))
			},
			wantAllow: true,
		},
		{
			name:       "D tenant layer removes app-allowed username",
			clientID:   "intersect_client",
			identifier: "alice",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "intersect_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword), false)
				seedLoginMethodTenant(t, env.db, "t_intersect", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodEmailPassword, model.LoginMethodPhonePassword))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLoginMethodTestEnv(t, nil)
			tc.setup(t, env)
			env.addAuthRequest("ar-d", tc.clientID)

			_, err := env.svc.CompleteLogin(loginMethodTestContext(dIssuer), &dtooidc.OIDCLoginReq{
				AuthRequestID: "ar-d",
				Identifier:    tc.identifier,
				Password:      "Password1",
			})
			if tc.wantAllow {
				require.ErrorIs(t, err, errLoginMethodTestStopAfterGate)
				require.Equal(t, 1, env.authCalls)
				require.Equal(t, tc.identifier, env.lastAuthID)
				return
			}
			requireLoginMethodErrorCode(t, err, code.AuthLoginMethodNotAllowedError)
			require.Zero(t, env.authCalls, "密码认证不得在登录方式被拒后被调用")
			require.Empty(t, env.lastAuthID)
		})
	}
}

// TestCompleteLoginIgnoresSharedTenantLoginMethods 共享（非 dedicated）租户不应用租户层，
// 即使其 issuer 列恰好等于请求 issuer。
func TestCompleteLoginIgnoresSharedTenantLoginMethods(t *testing.T) {
	const dIssuer = loginMethodTestDedicatedIssuer
	env := newLoginMethodTestEnv(t, nil)
	seedLoginMethodApp(t, env.db, "shared_client", dIssuer, nil, false)
	seedLoginMethodTenant(t, env.db, "t_shared", dIssuer, model.TenantIsolationShared, loginMethodsPtr(model.LoginMethodPhonePassword))
	env.addAuthRequest("ar-shared", "shared_client")

	_, err := env.svc.CompleteLogin(loginMethodTestContext(dIssuer), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-shared",
		Identifier:    "alice",
		Password:      "Password1",
	})
	require.ErrorIs(t, err, errLoginMethodTestStopAfterGate)
	require.Equal(t, 1, env.authCalls)
}

// TestCompleteLoginEmptyIdentifierSkipsLoginMethodGate 空标识不做登录方式分类，
// 门禁跳过并交给下游返回 AuthIdentifierRequiredError。
func TestCompleteLoginEmptyIdentifierSkipsLoginMethodGate(t *testing.T) {
	const dIssuer = loginMethodTestDedicatedIssuer
	env := newLoginMethodTestEnv(t, code.GetError(code.AuthIdentifierRequiredError))
	seedLoginMethodApp(t, env.db, "empty_id_client", dIssuer, loginMethodsPtr(model.LoginMethodEmailPassword), false)
	seedLoginMethodTenant(t, env.db, "t_empty_id", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
	env.addAuthRequest("ar-empty", "empty_id_client")

	_, err := env.svc.CompleteLogin(loginMethodTestContext(dIssuer), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-empty",
		Identifier:    "",
		Password:      "Password1",
	})
	requireLoginMethodErrorCode(t, err, code.AuthIdentifierRequiredError)
	require.Equal(t, 1, env.authCalls, "空标识应到达下游，而不是被门禁拒绝")
	require.Empty(t, env.lastAuthID)
}

// TestCompleteLoginLoginMethodPolicyErrorReturnsServerError 策略求值（DB）故障必须
// 返回 OIDCServerError（fail-closed），不得放行到密码认证。
func TestCompleteLoginLoginMethodPolicyErrorReturnsServerError(t *testing.T) {
	env := newLoginMethodTestEnv(t, nil)
	env.addAuthRequest("ar-err", "any_client")
	closed := newClosedLoginMethodTestDB(t)
	env.svc.db = func(ctx context.Context) *gorm.DB { return closed.WithContext(ctx) }

	_, err := env.svc.CompleteLogin(context.Background(), &dtooidc.OIDCLoginReq{
		AuthRequestID: "ar-err",
		Identifier:    "alice",
		Password:      "Password1",
	})
	requireLoginMethodErrorCode(t, err, code.OIDCServerError)
	require.Zero(t, env.authCalls)
}

// TestLoginConfigReturnsEffectiveLoginMethods 覆盖 /oidc/login-config 生效集合：
// 默认全开、应用子集、D 租户交集、空交集 [] 非 nil、shared/未命中 issuer/空 issuer 不应用租户层。
func TestLoginConfigReturnsEffectiveLoginMethods(t *testing.T) {
	const (
		platformIssuer = loginMethodTestPlatformIssuer
		dIssuer        = loginMethodTestDedicatedIssuer
	)
	cases := []struct {
		name     string
		issuer   string
		clientID string
		setup    func(t *testing.T, env *loginMethodTestEnv)
		want     model.LoginMethodList
	}{
		{
			name:     "no matching client or app policy => all methods",
			issuer:   platformIssuer,
			clientID: "unknown_client",
			want:     model.AllLoginMethods(),
		},
		{
			name:     "app defaults => all methods",
			issuer:   platformIssuer,
			clientID: "default_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "default_client", platformIssuer, nil, false)
			},
			want: model.AllLoginMethods(),
		},
		{
			name:     "app subset => subset in canonical order",
			issuer:   platformIssuer,
			clientID: "subset_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "subset_client", platformIssuer, loginMethodsPtr(model.LoginMethodPhonePassword, model.LoginMethodEmailPassword), false)
			},
			want: model.LoginMethodList{model.LoginMethodEmailPassword, model.LoginMethodPhonePassword},
		},
		{
			name:     "D tenant intersects app",
			issuer:   dIssuer,
			clientID: "d_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "d_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword), false)
				seedLoginMethodTenant(t, env.db, "t_d", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodEmailPassword, model.LoginMethodPhonePassword))
			},
			want: model.LoginMethodList{model.LoginMethodEmailPassword},
		},
		{
			name:     "empty intersection => empty non-nil list",
			issuer:   dIssuer,
			clientID: "empty_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "empty_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword), false)
				seedLoginMethodTenant(t, env.db, "t_empty", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
			want: model.LoginMethodList{},
		},
		{
			name:     "shared tenant policy is not applied",
			issuer:   dIssuer,
			clientID: "shared_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "shared_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword), false)
				seedLoginMethodTenant(t, env.db, "t_shared", dIssuer, model.TenantIsolationShared, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
			want: model.LoginMethodList{model.LoginMethodUsernamePassword},
		},
		{
			name:     "D tenant on other issuer is not applied",
			issuer:   platformIssuer,
			clientID: "other_issuer_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "other_issuer_client", platformIssuer, nil, false)
				seedLoginMethodTenant(t, env.db, "t_other", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
			want: model.AllLoginMethods(),
		},
		{
			name:     "empty request issuer does not apply tenant layer",
			issuer:   "",
			clientID: "no_issuer_client",
			setup: func(t *testing.T, env *loginMethodTestEnv) {
				seedLoginMethodApp(t, env.db, "no_issuer_client", "", nil, false)
				seedLoginMethodTenant(t, env.db, "t_no_issuer", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodPhonePassword))
			},
			want: model.AllLoginMethods(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newLoginMethodTestEnv(t, nil)
			if tc.setup != nil {
				tc.setup(t, env)
			}
			env.addAuthRequest("ar-config", tc.clientID)

			resp, err := env.svc.LoginConfig(loginMethodTestContext(tc.issuer), "ar-config")
			require.NoError(t, err)
			require.NotNil(t, resp.LoginMethods)
			require.Equal(t, tc.want, resp.LoginMethods)
		})
	}
}

// TestLoginConfigPreservesBrandAndAllowPersonCreateTenant login-config 在新增 loginMethods 后
// 仍原样返回应用品牌字段与 allowPersonCreateTenant。
func TestLoginConfigPreservesBrandAndAllowPersonCreateTenant(t *testing.T) {
	env := newLoginMethodTestEnv(t, nil)
	app := seedLoginMethodApp(t, env.db, "brand_client", loginMethodTestPlatformIssuer, loginMethodsPtr(model.LoginMethodEmailPassword), true)
	env.addAuthRequest("ar-brand", "brand_client")

	resp, err := env.svc.LoginConfig(loginMethodTestContext(loginMethodTestPlatformIssuer), "ar-brand")
	require.NoError(t, err)
	require.True(t, resp.AllowPersonCreateTenant)
	require.Equal(t, app.Name, resp.AppName)
	require.Equal(t, app.LogoURL, resp.AppLogoURL)
	require.Equal(t, app.HomepageURL, resp.AppHomepageURL)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, resp.LoginMethods)
}

// TestLoginConfigResolveErrorReturnsServerError 策略求值系统错误时 fail-closed 为
// OIDCServerError（不得把无法求值误当成全部允许下发登录页）。
func TestLoginConfigResolveErrorReturnsServerError(t *testing.T) {
	env := newLoginMethodTestEnv(t, nil)
	env.addAuthRequest("ar-err", "any_client")
	closed := newClosedLoginMethodTestDB(t)
	env.svc.db = func(ctx context.Context) *gorm.DB { return closed.WithContext(ctx) }

	_, err := env.svc.LoginConfig(context.Background(), "ar-err")
	requireLoginMethodErrorCode(t, err, code.OIDCServerError)
}

// TestLoginConfigInvalidAuthRequestReturnsSessionNotFound 无效授权票据仍返回 OIDCSessionNotFound。
func TestLoginConfigInvalidAuthRequestReturnsSessionNotFound(t *testing.T) {
	env := newLoginMethodTestEnv(t, nil)
	_, err := env.svc.LoginConfig(loginMethodTestContext(loginMethodTestPlatformIssuer), "missing-id")
	requireLoginMethodErrorCode(t, err, code.OIDCSessionNotFound)
}

// TestLoginConfigUsesOIDCContextIssuerOverOpIssuer 自定义 /oidc/login-config 处理器依赖
// oidcctx 的 Host issuer：oidcctx 与 op 请求上下文同时存在时必须取 oidcctx，否则 D 域
// 请求会按中央 issuer 解析，拿到错误的应用/租户策略。
func TestLoginConfigUsesOIDCContextIssuerOverOpIssuer(t *testing.T) {
	const (
		centralIssuer = loginMethodTestPlatformIssuer
		dIssuer       = loginMethodTestDedicatedIssuer
	)
	env := newLoginMethodTestEnv(t, nil)
	seedLoginMethodApp(t, env.db, "d_ctx_client", dIssuer, loginMethodsPtr(model.LoginMethodUsernamePassword, model.LoginMethodEmailPassword), false)
	seedLoginMethodTenant(t, env.db, "t_ctx", dIssuer, model.TenantIsolationDedicated, loginMethodsPtr(model.LoginMethodEmailPassword, model.LoginMethodPhonePassword))
	env.addAuthRequest("ar-ctx", "d_ctx_client")

	// op 请求上下文里写中央 issuer（错误来源），oidcctx 写 D issuer（实际 Host 解析结果）。
	ctx := op.ContextWithIssuer(context.Background(), centralIssuer)
	ctx = oidcctx.WithIssuer(ctx, dIssuer)

	resp, err := env.svc.LoginConfig(ctx, "ar-ctx")
	require.NoError(t, err)
	require.Equal(t, model.LoginMethodList{model.LoginMethodEmailPassword}, resp.LoginMethods)
}

// TestRequestIssuerPrefersOIDCContext 单测 requestIssuer 的优先级：oidcctx > op ctx > ""。
func TestRequestIssuerPrefersOIDCContext(t *testing.T) {
	require.Equal(t, "", requestIssuer(context.Background()))

	const opIssuer = "https://op.example.com/oidc"
	opCtx := op.ContextWithIssuer(context.Background(), opIssuer)
	require.Equal(t, opIssuer, requestIssuer(opCtx))

	const hostIssuer = "https://host.example.com/oidc"
	require.Equal(t, hostIssuer, requestIssuer(oidcctx.WithIssuer(opCtx, hostIssuer)))
	require.Equal(t, hostIssuer, requestIssuer(oidcctx.WithIssuer(context.Background(), hostIssuer)))
}
