package appassembly

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

// seedTenantEpoch 播种/更新一个 tenant 的 domain_epoch（跨租户）。
func setTenantEpoch(t *testing.T, db *gorm.DB, id string, epoch int64, status model.TenantStatus) {
	t.Helper()
	cross := dbclient.CrossTenantContext(context.Background())
	var tn model.TenantEntity
	err := db.WithContext(cross).Where("id = ?", id).First(&tn).Error
	if err == gorm.ErrRecordNotFound {
		tn = model.TenantEntity{Status: status, IsolationMode: model.TenantIsolationDedicated, DomainEpoch: epoch}
		tn.ID = id
		if e := db.WithContext(cross).Create(&tn).Error; e != nil {
			t.Fatalf("seed tenant: %v", e)
		}
		return
	}
	if err != nil {
		t.Fatalf("load tenant: %v", err)
	}
	if e := db.WithContext(cross).Model(&model.TenantEntity{}).Where("id = ?", id).Update("domain_epoch", epoch).Error; e != nil {
		t.Fatalf("update epoch: %v", e)
	}
}

func resolveEngineFor(t *testing.T, app *App) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(app.HostResolveMiddleware())
	r.GET("/config.json", func(c *gin.Context) { c.String(200, "ok") })
	r.GET("/v1/auth/ping", func(c *gin.Context) { c.String(200, "ok") })
	return r
}

func hit(r *gin.Engine, host, path string) int {
	req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
	req.Host = host
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec.Code
}

// TestRouteCacheHitAndEpochGuard 缓存命中 + 主库 epoch 变更后旧决策被拒（重新解析）。
func TestRouteCacheHitAndEpochGuard(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	app.SetRouteCache(NewMemoryRouteCache())
	setTenantEpoch(t, db, "t1", 5, model.TenantStatusActive)
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	r := resolveEngineFor(t, app)

	if c := hit(r, "login.acme.com", "/v1/auth/ping"); c != 200 {
		t.Fatalf("first resolve want 200, got %d", c)
	}
	if _, ok := app.routeCache.Get("login.acme.com"); !ok {
		t.Fatalf("expected decision cached")
	}
	// 命中（epoch 未变）仍 200。
	if c := hit(r, "login.acme.com", "/v1/auth/ping"); c != 200 {
		t.Fatalf("cache hit want 200, got %d", c)
	}
	// 主库 epoch 变更：缓存决策的 epoch=5 变旧 → 命中比对失败 → 重新解析仍 200（binding 仍 enable）。
	setTenantEpoch(t, db, "t1", 6, model.TenantStatusActive)
	if c := hit(r, "login.acme.com", "/v1/auth/ping"); c != 200 {
		t.Fatalf("after epoch bump want 200 (rebuild), got %d", c)
	}
	d, ok := app.routeCache.Get("login.acme.com")
	if !ok || d.Epoch != 6 {
		t.Fatalf("cache should be rebuilt with epoch 6, got %+v ok=%v", d, ok)
	}
}

// TestRouteCacheBindingDisableNoStaleRoute：binding 停用 + epoch bump 后，新请求不见旧路由。
func TestRouteCacheBindingDisableNoStaleRoute(t *testing.T) {
	app, db := newResolveTestAppPinned(t, "t1")
	app.SetRouteCache(NewMemoryRouteCache())
	setTenantEpoch(t, db, "t1", 5, model.TenantStatusActive)
	seedBinding(t, db, "login.acme.com", model.ConsoleBindingKindTenant, model.ConsoleBindingStatusEnable, "t1", "https://login.acme.com/oidc")
	r := resolveEngineFor(t, app)
	if c := hit(r, "login.acme.com", "/v1/auth/ping"); c != 200 {
		t.Fatalf("before disable want 200, got %d", c)
	}
	// 模拟 binding 停用 + epoch bump（服务层同事务完成；此处直接改库 + 失效缓存）。
	if err := db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Model(&model.ConsoleBindingEntity{}).Where("host = ? AND kind = ?", "login.acme.com", model.ConsoleBindingKindTenant).
		Update("status", model.ConsoleBindingStatusDisable).Error; err != nil {
		t.Fatalf("disable binding: %v", err)
	}
	setTenantEpoch(t, db, "t1", 6, model.TenantStatusActive)
	app.routeCache.Delete("login.acme.com") // 失效通知
	// 现在：无 enable binding，D 域行也不存在 → 404。
	if c := hit(r, "login.acme.com", "/v1/auth/ping"); c != http.StatusNotFound {
		t.Fatalf("after disable want 404, got %d", c)
	}
}

// TestRouteCacheMasterEpochUnavailable503：缓存命中但主库 epoch 取不到（表缺失→查询报错）→ 503（不 404）。
func TestRouteCacheMasterEpochUnavailable503(t *testing.T) {
	// 建只含 console_binding 的库（缺 iam_tenant）→ masterEpoch 查询报错。
	dsn := fmt.Sprintf("file:rc_no_tenant_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { if s, _ := db.DB(); s != nil { _ = s.Close() } })
	dbclient.RegisterDBForTest(dbclient.ServiceNameIam, db)
	t.Cleanup(func() { dbclient.ClearDBForTest(dbclient.ServiceNameIam) })
	app := &App{cfg: Config{PinnedTenant: "t1", DedicatedD: true}, dbGetter: gormdao.DBGetter(func(context.Context) *gorm.DB { return db })}
	app.SetRouteCache(NewMemoryRouteCache())
	app.routeCache.Set("login.acme.com", routeDecision{TenantID: "t1", Issuer: "x", Kind: model.ConsoleBindingKindTenant, Epoch: 5})
	r := resolveEngineFor(t, app)
	c := hit(r, "login.acme.com", "/v1/auth/ping")
	if c != http.StatusServiceUnavailable {
		t.Fatalf("master epoch unavailable on cache hit should 503, got %d", c)
	}
}
