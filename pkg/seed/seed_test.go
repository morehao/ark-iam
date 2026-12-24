package seed_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/seed"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// setupDB 打开独立内存 SQLite 并 AutoMigrate 全部 IAM 表（seed 不依赖全局 iam 库注册）。
func setupDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:seed_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := model.AutoMigrateAll(db); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() {
		sqlDB, _ := db.DB()
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// TestSeedIamSQLite 在内存 SQLite 上验证种子数据：首次写入 + 二次幂等，
// 并断言管理员用户从属顶级部门（primary 行政主部门）。
func TestBootstrapSQLite(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()

	// 首次引导写入全部内置数据（幂等性与"二次零写入"由
	// TestBootstrap_SecondCallIsNoop 与 TestBootstrapAll_SecondRunCreatesNothing 覆盖）
	if _, _, err := seed.Bootstrap(ctx, db, testDefinition(t)); err != nil {
		t.Fatalf("bootstrap fail: %v", err)
	}

	assertCount := func(tbl string, want int64) {
		t.Helper()
		var n int64
		if err := db.Table(tbl).Count(&n).Error; err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if n != want {
			t.Fatalf("table %s: want %d rows, got %d", tbl, want, n)
		}
	}
	assertCount(model.TableNameTenant, 1)
	assertCount(model.TableNameApplication, 2)
	assertCount(model.TableNameRole, 2)
	assertCount(model.TableNameMenu, 27)
	assertCount(model.TableNamePerson, 1)
	assertCount(model.TableNameUser, 1)
	assertCount(model.TableNameApplicationClient, 2)
	assertCount(model.TableNameUserRole, 2)
	assertCount(model.TableNameUserApplication, 2)
	assertCount(model.TableNameRoleMenu, 26)
	assertCount(model.TableNameAPIResource, 2)
	assertCount(model.TableNameTenantApplication, 2)
	assertCount(model.TableNameDepartment, 1)
	assertCount(model.TableNameDepartmentUser, 1)

	// 内置角色：admin 属平台管理后台、tenant_admin 属租户管理后台（source=builtin、admin_type=admin）。
	// 角色无业务编码，按所属应用定位（每种内置角色在其应用内唯一）。
	appIDByName := map[string]string{}
	var apps []model.ApplicationEntity
	if err := db.Find(&apps).Error; err != nil {
		t.Fatalf("query applications: %v", err)
	}
	for _, a := range apps {
		appIDByName[a.Name] = a.ID
	}
	var roles []model.RoleEntity
	if err := db.Find(&roles).Error; err != nil {
		t.Fatalf("query roles: %v", err)
	}
	roleByAppName := map[string]*model.RoleEntity{}
	for i := range roles {
		if roles[i].Source != model.RoleSourceBuiltin {
			continue
		}
		for appName, appID := range appIDByName {
			if appID == roles[i].AppID {
				roleByAppName[appName] = &roles[i]
			}
		}
	}
	adminRole := roleByAppName["平台管理后台"]
	tenantAdminRole := roleByAppName["租户管理后台"]
	if adminRole == nil || adminRole.AdminType != model.SysAdminTypeAdmin || adminRole.Name != "管理员" {
		t.Fatalf("seed admin role mismatch: %+v", adminRole)
	}
	// 编码是跨系统授权契约值（OIDC groups 取值），跑通下游策略映射依赖它被播种
	if adminRole.Code != model.RoleCodePlatformAdmin {
		t.Fatalf("seed admin role code mismatch: %+v", adminRole)
	}
	if tenantAdminRole == nil || tenantAdminRole.AdminType != model.SysAdminTypeAdmin || tenantAdminRole.Name != "租户管理员" {
		t.Fatalf("seed tenant_admin role mismatch: %+v", tenantAdminRole)
	}
	if tenantAdminRole.Code != model.RoleCodeTenantAdmin {
		t.Fatalf("seed tenant_admin role code mismatch: %+v", tenantAdminRole)
	}

	// 不变式 I1：平台管理员对两个内置应用的准入必须齐备——platform_admin 由 seedAdminUserRole
	// 直接写 user_role 时补，tenant_admin 由 ProvisionTenantAdmin 补。缺任一条，
	// 门禁开启后平台将无人能登录、且界面无法自救。
	var grants []model.UserApplicationEntity
	if err := db.Find(&grants).Error; err != nil {
		t.Fatalf("query user_application: %v", err)
	}
	grantByAppID := map[string]model.UserApplicationEntity{}
	for _, g := range grants {
		grantByAppID[g.AppID] = g
	}
	for _, appName := range []string{"平台管理后台", "租户管理后台"} {
		g, ok := grantByAppID[appIDByName[appName]]
		if !ok {
			t.Fatalf("平台管理员缺少 %s 应用准入（grant 缺失即门禁开启后无法登录）", appName)
		}
		if g.Status != model.UserApplicationStatusEnable || g.Source != model.UserApplicationSourceProvision {
			t.Fatalf("%s 应用准入 expect enable/provision, got %+v", appName, g)
		}
	}

	// tenant_admin 预授权租户管理后台应用全部 9 个菜单
	wantMenuCodes := map[string]bool{"department": false, "tenant-user": false, "tenant-role": false, "service-account": false, "tenant-menu": false, "tenant-domain": false, "mcp-catalog": false, "mcp-resources": false, "mcp-grants": false}
	menuIDByCode := map[string]string{}
	var menus []model.MenuEntity
	if err := db.Find(&menus).Error; err != nil {
		t.Fatalf("query menus: %v", err)
	}
	for _, m := range menus {
		menuIDByCode[m.Code] = m.ID
	}
	var tenantAdminMenus []model.RoleMenuEntity
	if err := db.Where("role_id = ?", tenantAdminRole.ID).Find(&tenantAdminMenus).Error; err != nil {
		t.Fatalf("query tenant_admin role_menu: %v", err)
	}
	if len(tenantAdminMenus) != len(wantMenuCodes) {
		t.Fatalf("tenant_admin role_menu count: want %d, got %d", len(wantMenuCodes), len(tenantAdminMenus))
	}
	for _, rm := range tenantAdminMenus {
		for code, id := range menuIDByCode {
			if rm.MenuID == id {
				wantMenuCodes[code] = true
			}
		}
	}
	for code, found := range wantMenuCodes {
		if !found {
			t.Fatalf("tenant_admin role_menu missing menu %s", code)
		}
	}

	// 管理员从属顶级部门（primary 行政主部门）
	// 平台租户编码为固定值 t_platform（与自动生成规则 t_<12 位随机 hex> 同前缀）
	var tenant model.TenantEntity
	if err := db.Where("code = ?", "t_platform").First(&tenant).Error; err != nil {
		t.Fatalf("platform tenant not found: %v", err)
	}
	var adminUser model.UserEntity
	if err := db.Where("tenant_id = ? AND owner_type = ?", tenant.ID, model.OwnerTypeOwner).First(&adminUser).Error; err != nil {
		t.Fatalf("admin user not found: %v", err)
	}

	// 默认管理员用户额外多绑 tenant_admin（拥有 admin + tenant_admin 两角色，非替换）
	roleIDsOfAdmin := map[string]bool{}
	var adminRoles []model.UserRoleEntity
	if err := db.Where("user_id = ?", adminUser.ID).Find(&adminRoles).Error; err != nil {
		t.Fatalf("query admin user_role: %v", err)
	}
	for _, ur := range adminRoles {
		roleIDsOfAdmin[ur.RoleID] = true
	}
	if len(roleIDsOfAdmin) != 2 ||
		!roleIDsOfAdmin[adminRole.ID] ||
		!roleIDsOfAdmin[tenantAdminRole.ID] {
		t.Fatalf("admin user roles want {admin, tenant_admin}, got %v", roleIDsOfAdmin)
	}

	var rootDept model.DepartmentEntity
	if err := db.Where("tenant_id = ? AND parent_id = ?", tenant.ID, "").First(&rootDept).Error; err != nil {
		t.Fatalf("root department not found: %v", err)
	}
	var ou model.DepartmentUserEntity
	if err := db.Where("tenant_id = ? AND user_id = ? AND department_id = ? AND relation_type = ?",
		tenant.ID, adminUser.ID, rootDept.ID, model.DeptUserRelationPrimary).First(&ou).Error; err != nil {
		t.Fatalf("admin department relation not found: %v", err)
	}
}

// TestSeedPlatformMenuStructure 在全新库上验证平台管理后台菜单树终稿结构：
// 开发期按「全新项目」处理（可删库重建），故本测试直接锁定重建后的目标 IA，
// 防止后续调整 seed 时悄然漂移。
func TestSeedPlatformMenuStructure(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	if _, _, err := seed.Bootstrap(ctx, db, testDefinition(t)); err != nil {
		t.Fatalf("bootstrap fail: %v", err)
	}

	var adminApp model.ApplicationEntity
	if err := db.Where("name = ?", "平台管理后台").First(&adminApp).Error; err != nil {
		t.Fatalf("admin app not found: %v", err)
	}

	// 目标 IA：code / name / parentCode / sort / type（全部为平台管理后台应用菜单）
	type wantDef struct {
		code       string
		name       string
		parentCode string
		sort       int
		dir        bool
	}
	wantDefs := []wantDef{
		{code: "dashboard", name: "工作台", sort: 1},
		{code: "grp-tenant", name: "租户中心", sort: 2, dir: true},
		{code: "tenant", name: "租户管理", parentCode: "grp-tenant", sort: 1},
		{code: "tenant-application", name: "租户应用", parentCode: "grp-tenant", sort: 2},
		{code: "domain", name: "自定义域名", parentCode: "grp-tenant", sort: 3},
		{code: "grp-app", name: "应用中心", sort: 3, dir: true},
		{code: "application", name: "应用管理", parentCode: "grp-app", sort: 1},
		{code: "oauth-client", name: "OAuth客户端", parentCode: "grp-app", sort: 2},
		{code: "api-resource", name: "API 资源", parentCode: "grp-app", sort: 3},
		{code: "grp-platform", name: "平台管理", sort: 4, dir: true},
		{code: "setting", name: "配置中心", parentCode: "grp-platform", sort: 2},
		{code: "connector", name: "身份连接器", parentCode: "grp-platform", sort: 3},
		// 授权治理（MCP 用户委托授权）：目录 + 4 页
		{code: "grp-oauth", name: "授权治理", sort: 5, dir: true},
		{code: "oauth-trust-domain", name: "信任域", parentCode: "grp-oauth", sort: 1},
		{code: "oauth-quota", name: "配额", parentCode: "grp-oauth", sort: 2},
		{code: "oauth-audit", name: "授权审计", parentCode: "grp-oauth", sort: 3},
		{code: "oauth-revoke", name: "兜底撤销", parentCode: "grp-oauth", sort: 4},
	}

	var menus []model.MenuEntity
	if err := db.Where("app_id = ?", adminApp.ID).Find(&menus).Error; err != nil {
		t.Fatalf("query admin menus: %v", err)
	}
	if len(menus) != len(wantDefs) {
		t.Fatalf("admin app menu count: want %d, got %d", len(wantDefs), len(menus))
	}

	byCode := make(map[string]*model.MenuEntity, len(menus))
	codeOfID := make(map[string]string, len(menus)) // id -> code
	for i := range menus {
		byCode[menus[i].Code] = &menus[i]
		codeOfID[menus[i].ID] = menus[i].Code
	}
	parentCodeOf := make(map[string]string, len(menus)) // menu id -> parent code
	for i := range menus {
		if menus[i].ParentID != "" {
			parentCodeOf[menus[i].ID] = codeOfID[menus[i].ParentID]
		}
	}
	wantType := model.MenuTypeMenu
	wantTypeDir := model.MenuTypeDirectory
	for _, want := range wantDefs {
		got := byCode[want.code]
		if got == nil {
			t.Fatalf("menu %s not seeded", want.code)
		}
		if got.Name != want.name {
			t.Errorf("menu %s name: want %q, got %q", want.code, want.name, got.Name)
		}
		if got.Sort != want.sort {
			t.Errorf("menu %s sort: want %d, got %d", want.code, want.sort, got.Sort)
		}
		wantTyp := wantType
		if want.dir {
			wantTyp = wantTypeDir
		}
		if got.Type != wantTyp {
			t.Errorf("menu %s type: want %s, got %s", want.code, wantTyp, got.Type)
		}
		if want.parentCode == "" {
			if got.ParentID != "" {
				t.Errorf("menu %s should be top-level, got parent %s", want.code, got.ParentID)
			}
		} else if parentCodeOf[got.ID] != want.parentCode {
			t.Errorf("menu %s parent: want %s, got %s", want.code, want.parentCode, parentCodeOf[got.ID])
		}
	}

	// 一级菜单展示顺序（sort 升序）：工作台 → 租户中心 → 应用中心 → 平台管理
	var topMenus []model.MenuEntity
	if err := db.Where("app_id = ? AND parent_id = ?", adminApp.ID, "").Order("sort asc").Find(&topMenus).Error; err != nil {
		t.Fatalf("query top menus: %v", err)
	}
	wantOrder := []string{"dashboard", "grp-tenant", "grp-app", "grp-platform", "grp-oauth"}
	if len(topMenus) != len(wantOrder) {
		t.Fatalf("top-level menu count: want %d, got %d", len(wantOrder), len(topMenus))
	}
	for i, want := range wantOrder {
		if topMenus[i].Code != want {
			t.Errorf("top-level order[%d]: want %s, got %s", i, want, topMenus[i].Code)
		}
	}

	// 已下线模块不应再出现：system / grp-ops / 旧目录名 grp-org；
	// 用户与角色已无平台端入口（收敛到租户管理后台），平台应用不应再种子 grp-identity / user / role。
	for _, stale := range []string{"system", "grp-ops", "grp-org", "grp-identity", "user", "role"} {
		if byCode[stale] != nil {
			t.Errorf("retired menu %s should not be seeded", stale)
		}
	}

	// admin 角色菜单授权集合（平台应用菜单 + 租户管理后台菜单）
	var adminRole model.RoleEntity
	if err := db.Where("app_id = ? AND source = ?", adminApp.ID, model.RoleSourceBuiltin).First(&adminRole).Error; err != nil {
		t.Fatalf("admin role not found: %v", err)
	}
	var adminMenuLinks []model.RoleMenuEntity
	if err := db.Where("role_id = ?", adminRole.ID).Find(&adminMenuLinks).Error; err != nil {
		t.Fatalf("query admin role_menu: %v", err)
	}
	if len(adminMenuLinks) != 17 {
		t.Fatalf("admin role_menu count: want 17, got %d", len(adminMenuLinks))
	}
	// 授权集合涉及平台应用与租户管理后台两个应用的菜单，用全量映射解析
	var allMenus []model.MenuEntity
	if err := db.Find(&allMenus).Error; err != nil {
		t.Fatalf("query all menus: %v", err)
	}
	codeEntityAll := make(map[string]*model.MenuEntity, len(allMenus))
	for i := range allMenus {
		codeEntityAll[allMenus[i].Code] = &allMenus[i]
	}
	granted := make(map[string]bool, len(adminMenuLinks))
	for _, link := range adminMenuLinks {
		for code, m := range codeEntityAll {
			if m.ID == link.MenuID {
				granted[code] = true
			}
		}
	}
	for _, want := range []string{"dashboard", "tenant-menu", "connector", "tenant", "application", "tenant-application", "oauth-client", "domain", "department", "tenant-user", "tenant-role", "api-resource", "oauth-trust-domain", "oauth-quota", "oauth-audit", "oauth-revoke"} {
		if !granted[want] {
			t.Errorf("admin role missing menu grant %s", want)
		}
	}
	if granted["system"] {
		t.Error("admin role should not grant retired menu system")
	}
}
