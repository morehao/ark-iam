package svctenant

import (
	"context"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/dbaccess/dbredis"
	"github.com/morehao/golib/glog"
	_ "github.com/morehao/golib/glog/driver/zap" // 注册 zap 日志驱动，dbredis 初始化依赖已初始化的 glog 配置
	"gorm.io/gorm"
)

// initOffboardRedis 初始化独立 Redis 逻辑库（DB 7），隔离于开发/其它测试的 logout worker。
func initOffboardRedis(t *testing.T) {
	t.Helper()
	_ = glog.InitLogger(&glog.LogConfig{
		Service: "svctenant-test", Module: "test", Level: glog.WarnLevel,
		LoggerType: glog.LoggerTypeZap,
		Writers:    []glog.WriterConfig{{Type: glog.WriterConsole}},
	})
	oldCli := dbclient.RedisCli
	if err := dbclient.InitRedis(dbredis.RedisConfig{Service: "iam", Addr: "127.0.0.1:6379", DB: 7}, nil); err != nil {
		t.Fatalf("init redis: %v", err)
	}
	t.Cleanup(func() { dbclient.RedisCli = oldCli })
}

// seedMemberRefreshToken 播种一条未撤销、携带 issuer 的 refresh token（D 租户成员）。
func seedMemberRefreshToken(t *testing.T, db *gorm.DB, token, personID, tenantID, issuer string) {
	t.Helper()
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.RefreshTokenEntity{
		PersonID: personID,
		TenantID: tenantID,
		Issuer:   issuer,
		Token:    token,
	}).Error; err != nil {
		t.Fatalf("seed refresh token %s: %v", token, err)
	}
}

// memberTokenRevoked 返回某 token 的 revoked_at（nil 表示未撤销）。
func memberTokenRevoked(t *testing.T, db *gorm.DB, token string) *time.Time {
	t.Helper()
	var tk model.RefreshTokenEntity
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Where("token = ?", token).First(&tk).Error; err != nil {
		t.Fatalf("get refresh token %s: %v", token, err)
	}
	return tk.RevokedAt
}

// TestOffboardRevokesSessionsScopedToTenantIssuer 验证 I-6 / DG-SESSION-2：
// offboard（D 租户退役）在 DB 提交后调用 RevokeMemberSessionsByIssuer，以 offboard **前**的
// D issuer 为范围撤销成员会话；同一自然人在**其它 issuer**（如平台中央）的 refresh token 不被波及，
// 即 offboard 撤销是 (tenant, issuer) 并集而非 person 级全撤。
func TestOffboardRevokesSessionsScopedToTenantIssuer(t *testing.T) {
	db := setupDedicatedEnv(t)
	initOffboardRedis(t)
	ctx := scopeCtx("")
	svc := &tenantSvc{db: dbclient.IamDB}

	req := newTenantCreateReq("Acme D", "admin@acme-d.com")
	req.IsolationMode = model.TenantIsolationDedicated
	req.PrimaryDomain = "login.acme.com"
	resp, err := svc.Create(requestCtx(ctx), req)
	if err != nil {
		t.Fatalf("Create D: %v", err)
	}
	tid := resp.TenantID

	dIssuer := "https://login.acme.com/oidc"
	oIssuer := "https://platform.example.com/oidc"
	setTenantActive(t, db, tid, dIssuer)
	db.WithContext(dbclient.ExplicitTenantContext(context.Background(), tid)).
		Model(&model.DomainEntity{}).Where("domain_role = ?", model.DomainRolePrimary).
		Update("status", model.DomainStatusActive)

	// 该租户下有一个成员用户，持有 D issuer 与平台 issuer 各一枚 refresh token。
	personID := "person-offboard-1"
	now := time.Now()
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.UserEntity{
		TenantID: tid, PersonID: personID, Name: "member", JoinedAt: &now,
	}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	seedMemberRefreshToken(t, db, "tok-d", personID, tid, dIssuer)
	seedMemberRefreshToken(t, db, "tok-o", personID, tid, oIssuer)

	// 播种两条分 issuer 的 SSO 会话（Redis）。
	ssos := sso.NewSSOSessionStore()
	sidD, err := ssos.CreateSession(context.WithValue(context.Background(), sso.ContextKeyIssuer, dIssuer), personID, []string{"pwd"})
	if err != nil {
		t.Fatalf("create d sso session: %v", err)
	}
	sidO, err := ssos.CreateSession(context.WithValue(context.Background(), sso.ContextKeyIssuer, oIssuer), personID, []string{"pwd"})
	if err != nil {
		t.Fatalf("create o sso session: %v", err)
	}
	t.Cleanup(func() { _ = ssos.RevokeSessionsByPersonID(context.Background(), personID) })

	if err := svc.Offboard(requestCtx(ctx), &dtotenant.TenantOffboardReq{TenantID: tid, Operator: operatorOf(ctx)}); err != nil {
		t.Fatalf("Offboard: %v", err)
	}

	// D issuer 的 refresh token 被撤、平台 issuer 不被波及。
	if memberTokenRevoked(t, db, "tok-d") == nil {
		t.Fatal("offboard 应撤销 D issuer 的 refresh token")
	}
	if memberTokenRevoked(t, db, "tok-o") != nil {
		t.Fatal("offboard 不得撤销其它 issuer 的 refresh token（非 person 级全撤）")
	}
	// D issuer 的 SSO 会话失效、平台 issuer 保持。
	if _, e := ssos.ValidateSession(context.Background(), sidD); e == nil {
		t.Fatal("offboard 应撤销 D issuer 的 SSO 会话")
	}
	if remain, e := ssos.ValidateSession(context.Background(), sidO); e != nil || remain != personID {
		t.Fatalf("offboard 不得撤销其它 issuer 的 SSO 会话，got remain=%q err=%v", remain, e)
	}
}
