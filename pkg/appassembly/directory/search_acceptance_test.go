package directory

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/contract"
	contractdir "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	searchTenantA = "tenant-s-a"
	searchTenantB = "tenant-s-b"
)

func scopedForTest(db *gorm.DB) *gorm.DB {
	return db.WithContext(dbclient.CurrentTenantContext(context.Background(), searchTenantA))
}

type searchFixture struct {
	zhang, zhangSame, machine, noPhone, alice string
	otherTenant                               string
	deptA, deptChild, deptB, deptOff          string
	roleAdmin, roleViewer, roleOps            string
}

func searchConfig(allowedApps []string, perMin int) *config.Config {
	return &config.Config{
		OIDC: config.OIDC{
			Issuer:        testIssuer,
			Audiences:     []string{testAudience},
			EncryptionKey: "directory-search-test-encryption-key",
		},
		Directory: config.DirectoryConfig{AllowedAppIDs: allowedApps, ContactLookupPerMinute: perMin},
	}
}

func newSearchEngine(t *testing.T, keySource contract.KeySource, cfg *config.Config) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	Mount(engine, cfg, keySource, buildTestVerifier)
	return engine
}

func seedSearchFixture(t *testing.T) (*gorm.DB, searchFixture) {
	t.Helper()
	db := setupSQLite(t,
		&model.PersonEntity{}, &model.UserEntity{}, &model.DepartmentEntity{},
		&model.DepartmentUserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{},
	)
	fx := searchFixture{}
	sp := func(s string) *string { return &s }
	persons := []model.PersonEntity{
		{Name: "张三", PrimaryEmail: sp("zhang@example.com"), PrimaryPhone: sp("+8613800000000")},
		{Name: "张三同名", PrimaryEmail: sp("zhang2@example.com"), PrimaryPhone: sp("+8613800000001")},
		{Name: "无手机", PrimaryEmail: sp("nophone@example.com"), PrimaryPhone: sp("")},
		{Name: "Alice", PrimaryEmail: sp("alice@example.com"), PrimaryPhone: sp("+8613800000002")},
		{Name: "他租户张三", PrimaryEmail: sp("other@example.com"), PrimaryPhone: sp("+8613900000000")},
	}
	require.NoError(t, db.Create(&persons).Error)
	users := []model.UserEntity{
		{TenantID: searchTenantA, PersonID: persons[0].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
		{TenantID: searchTenantA, PersonID: persons[1].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
		{TenantID: searchTenantA, UserType: model.UserTypeMachine, Name: "服务账号", Status: model.UserStatusSuspended},
		{TenantID: searchTenantA, PersonID: persons[2].ID, UserType: model.UserTypeMember, Name: "李四", Status: model.UserStatusActive},
		{TenantID: searchTenantA, PersonID: persons[3].ID, UserType: model.UserTypeMember, Name: "Alice", Status: model.UserStatusActive},
		{TenantID: searchTenantB, PersonID: persons[4].ID, UserType: model.UserTypeMember, Name: "张三", Status: model.UserStatusActive},
	}
	require.NoError(t, db.Create(&users).Error)
	fx.zhang, fx.zhangSame, fx.machine, fx.noPhone, fx.alice, fx.otherTenant =
		users[0].ID, users[1].ID, users[2].ID, users[3].ID, users[4].ID, users[5].ID

	depts := []model.DepartmentEntity{
		{TenantID: searchTenantA, Name: "研发部", Status: model.DeptNodeStatusEnable, DeptDepth: 1},
		{TenantID: searchTenantA, Name: "研发一组", Status: model.DeptNodeStatusEnable, DeptDepth: 2},
		{TenantID: searchTenantA, Name: "平台部", Status: model.DeptNodeStatusEnable, DeptDepth: 1},
		{TenantID: searchTenantA, Name: "停用部", Status: model.DeptNodeStatusDisable, DeptDepth: 1},
	}
	require.NoError(t, db.Create(&depts).Error)
	depts[0].DeptPath = "/" + depts[0].ID
	depts[1].ParentID = depts[0].ID
	depts[1].DeptPath = depts[0].DeptPath + "/" + depts[1].ID
	depts[2].DeptPath = "/" + depts[2].ID
	depts[3].DeptPath = "/" + depts[3].ID
	require.NoError(t, scopedForTest(db).Save(&depts).Error)
	fx.deptA, fx.deptChild, fx.deptB, fx.deptOff = depts[0].ID, depts[1].ID, depts[2].ID, depts[3].ID

	rels := []model.DepartmentUserEntity{
		{TenantID: searchTenantA, DepartmentID: fx.deptA, UserID: fx.zhang, RelationType: model.DeptUserRelationPrimary},
		{TenantID: searchTenantA, DepartmentID: fx.deptB, UserID: fx.zhang, RelationType: model.DeptUserRelationLeader},
		{TenantID: searchTenantA, DepartmentID: fx.deptA, UserID: fx.zhangSame, RelationType: model.DeptUserRelationPrimary},
		{TenantID: searchTenantA, DepartmentID: fx.deptB, UserID: fx.noPhone, RelationType: model.DeptUserRelationPrimary},
		{TenantID: searchTenantA, DepartmentID: fx.deptOff, UserID: fx.noPhone, RelationType: model.DeptUserRelationPrimary},
	}
	require.NoError(t, db.Create(&rels).Error)

	roles := []model.RoleEntity{
		{TenantID: searchTenantA, AppID: "app1", Code: "admin", Name: "管理员"},
		{TenantID: searchTenantA, AppID: "app1", Code: "viewer", Name: "查看者"},
		{TenantID: searchTenantA, AppID: "app2", Code: "ops", Name: "运维"},
	}
	require.NoError(t, db.Create(&roles).Error)
	fx.roleAdmin, fx.roleViewer, fx.roleOps = roles[0].ID, roles[1].ID, roles[2].ID

	urs := []model.UserRoleEntity{
		{TenantID: searchTenantA, UserID: fx.zhang, RoleID: fx.roleAdmin},
		{TenantID: searchTenantA, UserID: fx.zhang, RoleID: fx.roleViewer},
		{TenantID: searchTenantA, UserID: fx.zhang, RoleID: fx.roleOps},
		{TenantID: searchTenantA, UserID: fx.zhangSame, RoleID: fx.roleViewer},
	}
	require.NoError(t, db.Create(&urs).Error)
	return db, fx
}

type searchEnvelope struct {
	Code      int             `json:"code"`
	RequestID string          `json:"requestID"`
	Msg       string          `json:"msg"`
	Data      json.RawMessage `json:"data"`
}

func postSearch(t *testing.T, engine *gin.Engine, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// queryCounter 统计 gorm query callback 的调用次数（验证 403 时目录数据 SQL 为零 / SQL 条数上限）。
type queryCounter struct{ n atomic.Int64 }

func attachQueryCounter(db *gorm.DB) *queryCounter {
	c := &queryCounter{}
	db.Callback().Query().Before("gorm:query").Register("test:directory:count", func(tx *gorm.DB) {
		c.n.Add(1)
	})
	return c
}

func (c *queryCounter) reset() { c.n.Store(0) }
func (c *queryCounter) count() int64 {
	return c.n.Load()
}

const memberSearchPath = "/v1/rp/directory/members/search"

var allMemberScopes = "directory.members:search directory.contacts:lookup directory.departments:read directory.roles:read"

// 手机号 + 主部门子树 + active：一次目录 HTTP 请求；三项权限缺一即 403。
func TestSearchMembers_RequiresAllThreeScopes(t *testing.T) {
	_, fx := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))

	body := `{"filter":{"and":[
		{"phone":{"eq":"+8613800000000"}},
		{"status":{"in":["active"]}},
		{"department":{"departmentIDs":["` + fx.deptA + `"],"scope":"subtree","relationTypes":["primary"]}}
	]}}`

	// 三项齐 → 200 且命中张三。
	w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience), body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, 0, env.Code)
	var resp contractdir.MemberSearchResp
	require.NoError(t, json.Unmarshal(env.Data, &resp))
	require.Len(t, resp.List, 1)
	assert.Equal(t, fx.zhang, resp.List[0].UserID)

	// 缺 contacts:lookup → 403；缺 departments:read → 403；缺 members:search → 403。
	for _, scopes := range []string{
		"directory.members:search directory.departments:read",
		"directory.members:search directory.contacts:lookup",
		"directory.contacts:lookup directory.departments:read",
		"directory.read",
	} {
		w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, scopes, searchTenantA, testAudience), body)
		assert.Equal(t, http.StatusForbidden, w.Code, "scopes=%q", scopes)
	}

	// 无令牌 → 401；错误 aud → 401。
	w = postSearch(t, engine, memberSearchPath, "", body)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w = postSearch(t, engine, memberSearchPath,
		signM2MToken(t, key, allMemberScopes, searchTenantA, "wrong-aud"), body)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 有权限但无 tenant_id → 403。
	w = postSearch(t, engine, memberSearchPath,
		signM2MToken(t, key, allMemberScopes, "", testAudience), body)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// 跨租户手机号 / 部门不符 / 不存在部门 → 200 空列表。
	emptyCases := []string{
		`{"filter":{"phone":{"eq":"+8613900000000"}}}`,
		`{"filter":{"department":{"departmentIDs":["` + fx.deptChild + `"],"relationTypes":["leader"]}}}`,
		`{"filter":{"department":{"departmentIDs":["no-such-dept"],"scope":"subtree"}}}`,
	}
	for _, b := range emptyCases {
		w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience), b)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var e2 searchEnvelope
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e2))
		var r2 contractdir.MemberSearchResp
		require.NoError(t, json.Unmarshal(e2.Data, &r2))
		assert.Len(t, r2.List, 0, "case=%s", b)
	}
}

// 缺对应权限（姓名 OR 邮箱 / NOT 角色 / 展开部门）→ 403 且目录数据 SQL 为零。
func TestSearchMembers_ForbiddenMeansZeroSQL(t *testing.T) {
	db, fx := seedSearchFixture(t)
	counter := attachQueryCounter(db)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))

	_ = fx
	cases := []struct {
		scopes string
		body   string
	}{
		// 姓名 OR 邮箱，缺 contacts:lookup。
		{"directory.members:search", `{"filter":{"or":[{"name":{"method":"exact","value":"张三"}},{"email":{"eq":"zhang@example.com"}}]}}`},
		// NOT 角色，缺 roles:read。
		{"directory.members:search", `{"filter":{"not":{"role":{"roleIDs":["` + fx.roleAdmin + `"]}}}}`},
		// 展开部门，缺 departments:read。
		{"directory.members:search", `{"expand":["departments"]}`},
		// 展开角色，缺 roles:read。
		{"directory.members:search", `{"expand":["roles"]}`},
	}
	for _, tc := range cases {
		counter.reset()
		w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, tc.scopes, searchTenantA, testAudience), tc.body)
		assert.Equal(t, http.StatusForbidden, w.Code, "body=%s", tc.body)
		assert.Equal(t, int64(0), counter.count(), "目录数据 SQL 必须为零: body=%s", tc.body)
	}
}

// 同一部门节点要求同一条关系：A 主职 / B 负责的张三不得命中「A 负责人」。
func TestSearchMembers_SameRecordSemantics(t *testing.T) {
	_, fx := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))

	body := `{"filter":{"department":{"departmentIDs":["` + fx.deptA + `"],"scope":"direct","relationTypes":["leader"]}}}`
	w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience), body)
	require.Equal(t, http.StatusOK, w.Code)
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var resp contractdir.MemberSearchResp
	require.NoError(t, json.Unmarshal(env.Data, &resp))
	assert.Len(t, resp.List, 0, "zhang is not deptA leader")
}

// 双展开至多 3 条数据 SQL（与页内人数无关）。
func TestSearchMembers_DoubleExpandAtMostThreeDataSQL(t *testing.T) {
	db, _ := seedSearchFixture(t)
	counter := attachQueryCounter(db)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))

	counter.reset()
	w := postSearch(t, engine, memberSearchPath,
		signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience),
		`{"filter":{"status":{"in":["active"]}},"expand":["departments","roles"],"page":{"limit":5}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, int64(3), counter.count(), "双展开应恰为 3 条数据 SQL（根搜索 + 部门展开 + 角色展开）")
}

// 同名静态数据遍历无重漏；换租户复用游标失败（invalid_cursor）。
func TestSearchMembers_PaginationCursorBinding(t *testing.T) {
	db, _ := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience)

	// 额外造 25 个同名成员（验证按 name 排序 + 主键 tie-break 遍历无重漏）。
	const extra = 25
	var batch []model.UserEntity
	for i := 0; i < extra; i++ {
		batch = append(batch, model.UserEntity{TenantID: searchTenantA, UserType: model.UserTypeMember, Name: "同名成员", Status: model.UserStatusActive})
	}
	require.NoError(t, db.Create(&batch).Error)

	seen := map[string]int{}
	cursor := ""
	rounds := 0
	for {
		body := `{"filter":{"name":{"method":"exact","value":"同名成员"}},"sort":[{"field":"name","direction":"asc"}],"page":{"limit":7`
		if cursor != "" {
			body += `,"cursor":"` + cursor + `"`
		}
		body += `}}`
		w := postSearch(t, engine, memberSearchPath, token, body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var env searchEnvelope
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		var resp contractdir.MemberSearchResp
		require.NoError(t, json.Unmarshal(env.Data, &resp))
		for _, m := range resp.List {
			seen[m.UserID]++
		}
		rounds++
		if !resp.Page.HasMore {
			break
		}
		require.NotEmpty(t, resp.Page.NextCursor)
		cursor = resp.Page.NextCursor
		require.Less(t, rounds, 10)
	}
	assert.Len(t, seen, extra, "遍历应恰好覆盖全部同名成员")
	for id, n := range seen {
		assert.Equal(t, 1, n, "成员 %s 重复出现", id)
	}

	// 换租户复用游标 → 400 invalid_cursor。
	w := postSearch(t, engine, memberSearchPath, token,
		`{"filter":{"name":{"method":"exact","value":"同名成员"}},"sort":[{"field":"name","direction":"asc"}],"page":{"limit":7,"cursor":"`+cursor+`"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	tokenB := signM2MToken(t, key, allMemberScopes, searchTenantB, testAudience)
	w = postSearch(t, engine, memberSearchPath, tokenB,
		`{"filter":{"name":{"method":"exact","value":"同名成员"}},"sort":[{"field":"name","direction":"asc"}],"page":{"limit":7,"cursor":"`+cursor+`"}}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var reason struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &reason))
	assert.Equal(t, "invalid_cursor", reason.Reason)
}

// 5 部门 × 8 角色只返回一名成员；展开返回全部 5/8 条关系。
func TestSearchMembers_ManyRelationsReturnOneMember(t *testing.T) {
	db, fx := seedSearchFixture(t)
	// 给 zhang 追加 5 个部门关系（含已有 2 个 → 共 5），和 8 个角色绑定。
	deptIDs := make([]string, 0, 5)
	deptIDs = append(deptIDs, fx.deptA, fx.deptB)
	for i := 0; i < 3; i++ {
		d := model.DepartmentEntity{TenantID: searchTenantA, Name: "部门" + string(rune('X'+i)), Status: model.DeptNodeStatusEnable, DeptDepth: 1}
		require.NoError(t, db.Create(&d).Error)
		require.NoError(t, scopedForTest(db).Model(&model.DepartmentEntity{}).Where("id = ?", d.ID).Update("dept_path", "/"+d.ID).Error)
		deptIDs = append(deptIDs, d.ID)
	}
	for i := 2; i < len(deptIDs); i++ {
		require.NoError(t, db.Create(&model.DepartmentUserEntity{TenantID: searchTenantA, DepartmentID: deptIDs[i], UserID: fx.zhang, RelationType: model.DeptUserRelationSecondary}).Error)
	}
	for i := 0; i < 5; i++ {
		r := model.RoleEntity{TenantID: searchTenantA, AppID: "app1", Code: model.RoleCode("extra" + string(rune('a'+i))), Name: "额外角色" + string(rune('a'+i))}
		require.NoError(t, db.Create(&r).Error)
		require.NoError(t, db.Create(&model.UserRoleEntity{TenantID: searchTenantA, UserID: fx.zhang, RoleID: r.ID}).Error)
	}

	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	body := `{"filter":{"userID":{"in":["` + fx.zhang + `"]}},"expand":["departments","roles"]}`
	w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience), body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var resp contractdir.MemberSearchResp
	require.NoError(t, json.Unmarshal(env.Data, &resp))
	require.Len(t, resp.List, 1, "5 部门 × 8 角色只返回一名成员")
	require.NotNil(t, resp.List[0].Departments)
	require.NotNil(t, resp.List[0].Roles)
	assert.Len(t, *resp.List[0].Departments, 5)
	assert.Len(t, *resp.List[0].Roles, 8)
}

// 关系端点按绑定分页（role-assignments 用绑定记录主键游标）。
func TestSearchRoleAssignments_PaginatedByBinding(t *testing.T) {
	_, fx := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key,
		"directory.members:search directory.roles:read", searchTenantA, testAudience)

	seen := map[string]bool{}
	cursor := ""
	for {
		body := `{"filter":{"userID":{"in":["` + fx.zhang + `"]}},"expand":["role"],"page":{"limit":1`
		if cursor != "" {
			body += `,"cursor":"` + cursor + `"`
		}
		body += `}}`
		w := postSearch(t, engine, "/v1/rp/directory/role-assignments/search", token, body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var env searchEnvelope
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		var resp contractdir.RoleAssignmentSearchResp
		require.NoError(t, json.Unmarshal(env.Data, &resp))
		for _, row := range resp.List {
			require.NotNil(t, row.Role)
			key := row.UserID + "|" + row.RoleID
			require.False(t, seen[key], "duplicate binding row: %s", key)
			seen[key] = true
		}
		if !resp.Page.HasMore {
			break
		}
		cursor = resp.Page.NextCursor
	}
	assert.Len(t, seen, 3, "zhang has 3 role bindings")
}

// 400 invalid_filter（未知字段）、400 query_too_complex（超预算）。
func TestSearchMembers_ErrorEnvelopes(t *testing.T) {
	_, _ = seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience)

	w := postSearch(t, engine, memberSearchPath, token, `{"filter":{"bogus":{"in":["x"]}}}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var reason struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &reason))
	assert.Equal(t, "invalid_filter", reason.Reason)

	// 深度超限 → query_too_complex。
	deep := `{"filter":{"not":{"not":{"not":{"not":{"not":{"status":{"in":["active"]}}}}}}}}`
	w = postSearch(t, engine, memberSearchPath, token, deep)
	require.Equal(t, http.StatusBadRequest, w.Code)
	var env2 searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env2))
	require.NoError(t, json.Unmarshal(env2.Data, &reason))
	assert.Equal(t, "query_too_complex", reason.Reason)
}

// 角色 code 必须绑定 appID。
func TestSearchRoles_CodeRequiresAppID(t *testing.T) {
	_, _ = seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key, "directory.roles:read", searchTenantA, testAudience)

	w := postSearch(t, engine, "/v1/rp/directory/roles/search", token,
		`{"filter":{"code":{"in":["admin"]}}}`)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	w = postSearch(t, engine, "/v1/rp/directory/roles/search", token,
		`{"filter":{"and":[{"appID":{"in":["app1"]}},{"code":{"in":["admin"]}}]}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// 联系方式检索限流：超限 429 且带 Retry-After。
func TestSearchMembers_ContactLookupRateLimit(t *testing.T) {
	_, _ = seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 1))
	token := signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience)

	body := `{"filter":{"phone":{"eq":"+8613800000000"}}}`
	w := postSearch(t, engine, memberSearchPath, token, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = postSearch(t, engine, memberSearchPath, token, body)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
	assert.True(t, strings.Contains(w.Body.String(), "too many"), w.Body.String())
}

// 展开超 500 行 → 400 expand_limit（不静默截断）。
func TestSearchMembers_ExpandLimit(t *testing.T) {
	db, fx := seedSearchFixture(t)
	// 给 zhang 造 501 个部门关系（用 batch）。
	depts := make([]model.DepartmentEntity, 0, 501)
	for i := 0; i < 501; i++ {
		depts = append(depts, model.DepartmentEntity{TenantID: searchTenantA, Name: "大量部门", Status: model.DeptNodeStatusEnable, DeptDepth: 1})
	}
	require.NoError(t, db.CreateInBatches(depts, 100).Error)
	for i := range depts {
		require.NoError(t, scopedForTest(db).Model(&model.DepartmentEntity{}).Where("id = ?", depts[i].ID).Update("dept_path", "/"+depts[i].ID).Error)
	}
	rels := make([]model.DepartmentUserEntity, 0, 501)
	for i := range depts {
		rels = append(rels, model.DepartmentUserEntity{TenantID: searchTenantA, DepartmentID: depts[i].ID, UserID: fx.zhang, RelationType: model.DeptUserRelationSecondary})
	}
	require.NoError(t, db.CreateInBatches(rels, 100).Error)

	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	body := `{"filter":{"userID":{"in":["` + fx.zhang + `"]}},"expand":["departments"]}`
	w := postSearch(t, engine, memberSearchPath, signM2MToken(t, key, allMemberScopes, searchTenantA, testAudience), body)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var reason struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &reason))
	assert.Equal(t, "expand_limit", reason.Reason)
}

// 部门搜索：subtreeOf + expand parent；缺 departments:read 403。
func TestSearchDepartments_SubtreeAndExpandParent(t *testing.T) {
	_, fx := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key, "directory.departments:read", searchTenantA, testAudience)

	body := `{"filter":{"subtreeOf":{"in":["` + fx.deptA + `"]}},"expand":["parent"]}`
	w := postSearch(t, engine, "/v1/rp/directory/departments/search", token, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var resp contractdir.DepartmentSearchResp
	require.NoError(t, json.Unmarshal(env.Data, &resp))
	require.Len(t, resp.List, 2) // deptA + deptChild
	var child *contractdir.DepartmentSummary
	for i := range resp.List {
		if resp.List[i].DepartmentID == fx.deptChild {
			child = &resp.List[i]
		}
	}
	require.NotNil(t, child)
	require.NotNil(t, child.Parent)
	assert.Equal(t, fx.deptA, child.Parent.DepartmentID)

	// 缺 departments:read → 403。
	w = postSearch(t, engine, "/v1/rp/directory/departments/search",
		signM2MToken(t, key, "directory.members:search", searchTenantA, testAudience), body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// 部门关系搜索：成员搜索 + 部门 read；可展开 member / department。
func TestSearchDepartmentMemberships_Basic(t *testing.T) {
	_, fx := seedSearchFixture(t)
	key, ks := newKey(t)
	engine := newSearchEngine(t, ks, searchConfig([]string{"app1", "app2"}, 0))
	token := signM2MToken(t, key, "directory.members:search directory.departments:read", searchTenantA, testAudience)

	body := `{"filter":{"and":[{"userID":{"in":["` + fx.zhang + `"]}},{"relationType":{"in":["leader"]}}]},"expand":["member","department"]}`
	w := postSearch(t, engine, "/v1/rp/directory/department-memberships/search", token, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env searchEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	var resp contractdir.DepartmentMembershipSearchResp
	require.NoError(t, json.Unmarshal(env.Data, &resp))
	require.Len(t, resp.List, 1)
	assert.Equal(t, fx.deptB, resp.List[0].DepartmentID)
	assert.Equal(t, contractdir.DepartmentRelationLeader, resp.List[0].RelationType)
	require.NotNil(t, resp.List[0].Member)
	assert.Equal(t, fx.zhang, resp.List[0].Member.UserID)
	require.NotNil(t, resp.List[0].Department)
	assert.Equal(t, "平台部", resp.List[0].Department.Name)

	// 缺 departments:read → 403。
	w = postSearch(t, engine, "/v1/rp/directory/department-memberships/search",
		signM2MToken(t, key, "directory.members:search", searchTenantA, testAudience), body)
	assert.Equal(t, http.StatusForbidden, w.Code)
}
