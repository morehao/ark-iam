package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
	dbgormsqlite "github.com/morehao/golib/dbaccess/dbgorm/driver/sqlite"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAudienceMatchesPath(t *testing.T) {
	cases := []struct {
		audience string
		path     string
		want     bool
	}{
		{"https://mcp-a.example.test/mcp/v1/tenant-directory", "/mcp/v1/tenant-directory", true},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory/", "/mcp/v1/tenant-directory", true},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory", "/mcp/v1/tenant-directory/", true},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory-extra", "/mcp/v1/tenant-directory", false},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory/sub", "/mcp/v1/tenant-directory", false},
		{"http://mcp-a.example.test/mcp/v1/tenant-directory", "/mcp/v1/tenant-directory", false},
		{"https://user@mcp-a.example.test/mcp/v1/tenant-directory", "/mcp/v1/tenant-directory", false},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory?x=1", "/mcp/v1/tenant-directory", false},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory#frag", "/mcp/v1/tenant-directory", false},
		{"not-a-url", "/mcp/v1/tenant-directory", false},
		{"https://mcp-a.example.test/mcp/v1/tenant-directory", "", false},
	}
	for _, tc := range cases {
		if got := audienceMatchesPath(tc.audience, tc.path); got != tc.want {
			t.Errorf("audienceMatchesPath(%q, %q)=%v want %v", tc.audience, tc.path, got, tc.want)
		}
	}
}

func newAudienceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:mcp_audience_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(dbgormsqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.APIResourceEntity{}, &model.APIResourceScopeEntity{}); err != nil {
		t.Fatalf("automigrate: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, _ := db.DB(); sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func TestAPIResourceAudienceSourceFilters(t *testing.T) {
	db := newAudienceTestDB(t)
	getter := gormdao.DBGetter(func(context.Context) *gorm.DB { return db })
	resourceDao := dao.NewAPIResourceDao(dao.WithDBGetter(getter))
	ctx := context.Background()

	insert := func(audience string, kind model.APIResourceKind) {
		t.Helper()
		if err := resourceDao.Insert(ctx, &model.APIResourceEntity{
			Audience:     audience,
			Name:         audience,
			ResourceKind: kind,
		}); err != nil {
			t.Fatalf("insert %q: %v", audience, err)
		}
	}
	insert("https://a.example.test/mcp/v1/tenant-directory", model.APIResourceKindMCP)
	insert("https://b.example.test/mcp/v1/tenant-directory", model.APIResourceKindMCP)
	insert("https://g.example.test/mcp/v1/tenant-directory/", model.APIResourceKindMCP)
	insert("https://c.example.test/mcp/v1/tenant-directory-extra", model.APIResourceKindMCP)
	insert("https://d.example.test/mcp/v1/tenant-directory", model.APIResourceKindAPI)
	insert("http://e.example.test/mcp/v1/tenant-directory", model.APIResourceKindMCP)

	src := NewAPIResourceAudienceSource(getter)
	got, err := src.Audiences(ctx, "/mcp/v1/tenant-directory")
	if err != nil {
		t.Fatalf("Audiences: %v", err)
	}
	want := map[string]bool{
		"https://a.example.test/mcp/v1/tenant-directory":  true,
		"https://b.example.test/mcp/v1/tenant-directory":  true,
		"https://g.example.test/mcp/v1/tenant-directory/": true,
	}
	if len(got) != len(want) {
		t.Fatalf("Audiences got %v, want %d entries", got, len(want))
	}
	for _, aud := range got {
		if !want[aud] {
			t.Errorf("unexpected audience %q", aud)
		}
	}

	// 另一个 path 不应命中。
	other, err := src.Audiences(ctx, "/mcp/v1/other")
	if err != nil || len(other) != 0 {
		t.Fatalf("other path Audiences=%v err=%v, want empty", other, err)
	}

	// nil getter → 报错（fail-closed）。
	if _, err := NewAPIResourceAudienceSource(nil).Audiences(ctx, "/mcp/v1/tenant-directory"); err == nil {
		t.Fatal("nil db getter should error")
	}
}

func TestAPIResourceAudienceSourceProtectedResources(t *testing.T) {
	db := newAudienceTestDB(t)
	getter := gormdao.DBGetter(func(context.Context) *gorm.DB { return db })
	ctx := context.Background()
	resourceDao := dao.NewAPIResourceDao(dao.WithDBGetter(getter))
	scopeDao := dao.NewAPIResourceScopeDao(dao.WithDBGetter(getter))

	res := &model.APIResourceEntity{
		Audience:     "https://a.example.test/mcp/v1/tenant-directory",
		Name:         "A",
		ResourceKind: model.APIResourceKindMCP,
	}
	if err := resourceDao.Insert(ctx, res); err != nil {
		t.Fatalf("insert resource: %v", err)
	}
	if res.ID == "" {
		t.Fatal("inserted resource has empty ID")
	}
	for _, sc := range []struct {
		code   string
		status model.APIResourceScopeStatus
	}{
		{"directory.roles:read", model.APIResourceScopeStatusEnable},
		{"directory.members:read", model.APIResourceScopeStatusEnable},
		{"directory.departments:read", model.APIResourceScopeStatusDisable},
	} {
		if err := scopeDao.Insert(ctx, &model.APIResourceScopeEntity{
			TenantID: "tenant-a", ResourceID: res.ID, Code: sc.code, Name: sc.code, Status: sc.status,
		}); err != nil {
			t.Fatalf("insert scope %q: %v", sc.code, err)
		}
	}

	src := NewAPIResourceAudienceSource(getter)
	infos, err := src.ProtectedResources(ctx, "/mcp/v1/tenant-directory")
	if err != nil {
		t.Fatalf("ProtectedResources: %v", err)
	}
	if len(infos) != 1 {
		t.Fatalf("ProtectedResources len=%d want 1: %+v", len(infos), infos)
	}
	if infos[0].Audience != res.Audience {
		t.Errorf("ProtectedResources audience=%q want %q", infos[0].Audience, res.Audience)
	}
	if got, want := strings.Join(infos[0].Scopes, " "), "directory.members:read directory.roles:read"; got != want {
		t.Errorf("ProtectedResources scopes=%q want %q (only enabled, sorted)", got, want)
	}
}
