package tenantdirectory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contractdir "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/appassembly/mcp"
	"github.com/morehao/ark-iam/pkg/code"
)

// rawObjectKeys 返回 JSON object 的顶层字段名（用于「字段集必须逐字等于 contract/directory」的断言）。
func rawObjectKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &obj))
	out := make([]string, 0, len(obj))
	for k := range obj {
		out = append(out, k)
	}
	return out
}

// TestInputSchemasAreExact 逐字断言 4 个工具的 inputSchema：
// 只有清单允许的入参，members.batch 的 maxItems=contract/directory.MaxBatchMemberIDs，
// 且任何 schema 都不接受 tenantID / tenant_id 入参。
func TestInputSchemasAreExact(t *testing.T) {
	tools := Tools()
	schemaOf := func(name string) map[string]any {
		t.Helper()
		tl := findTool(t, tools, name)
		require.NotEmpty(t, tl.InputSchema, name)
		var m map[string]any
		require.NoError(t, json.Unmarshal(tl.InputSchema, &m), name)
		assert.Equal(t, "object", m["type"], name)
		return m
	}

	get := schemaOf(ToolMembersGet)
	getProps, ok := get["properties"].(map[string]any)
	require.True(t, ok)
	require.Len(t, getProps, 1)
	assert.Equal(t, "string", getProps["userID"].(map[string]any)["type"])
	assert.Equal(t, []any{"userID"}, get["required"])
	assert.Equal(t, false, get["additionalProperties"])

	batch := schemaOf(ToolMembersBatch)
	batchProps, ok := batch["properties"].(map[string]any)
	require.True(t, ok)
	require.Len(t, batchProps, 1)
	ids, ok := batchProps["ids"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "array", ids["type"])
	assert.Equal(t, float64(contractdir.MaxBatchMemberIDs), ids["maxItems"])
	items, _ := ids["items"].(map[string]any)
	assert.Equal(t, "string", items["type"])
	assert.Equal(t, []any{"ids"}, batch["required"])

	for _, name := range []string{ToolDepartmentsTree, ToolRolesList} {
		s := schemaOf(name)
		props, _ := s["properties"].(map[string]any)
		assert.Empty(t, props, name)
	}

	for _, tl := range tools {
		lower := strings.ToLower(string(tl.InputSchema))
		assert.NotContains(t, lower, "tenantid", tl.Name)
		assert.NotContains(t, lower, "tenant_id", tl.Name)
	}
}

// TestToolResultJSONFieldNamesExact 断言 4 个工具的出参只有 contract/directory 既有 DTO 的字段
// （JSON 名逐字），没有多造字段，也没有 PII 增列。
func TestToolResultJSONFieldNamesExact(t *testing.T) {
	fx := seedDirectory(t)
	tools := Tools()

	// directory.members.get → contract/directory.Member 的 6 个既有字段。
	res, err := findTool(t, tools, ToolMembersGet).Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersGet,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"userID": fx.memberID}),
	})
	require.NoError(t, err)
	memberJSON := mustJSON(t, res)
	assert.ElementsMatch(t,
		[]string{"userID", "name", "avatar", "status", "userType", "departmentNames"},
		rawObjectKeys(t, memberJSON))
	assert.JSONEq(t, fmt.Sprintf(
		`{"userID":%q,"name":"张三","avatar":"https://avatar.example/zhangsan.png","status":"active","userType":"member","departmentNames":["平台组","总部"]}`,
		fx.memberID), string(memberJSON))
	for _, forbidden := range []string{"email", "phone", "mobile", "password", "idcard"} {
		assert.NotContains(t, strings.ToLower(string(memberJSON)), forbidden)
	}

	// directory.members.batch → contract/directory.MemberListResp（list / missing）。
	res, err = findTool(t, tools, ToolMembersBatch).Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersBatch,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"ids": []string{fx.memberID, fx.machineID}}),
	})
	require.NoError(t, err)
	batchJSON := mustJSON(t, res)
	assert.ElementsMatch(t, []string{"list", "missing"}, rawObjectKeys(t, batchJSON))
	var batchObj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(batchJSON, &batchObj))
	var batchList []json.RawMessage
	require.NoError(t, json.Unmarshal(batchObj["list"], &batchList))
	require.Len(t, batchList, 2)
	for _, item := range batchList {
		assert.ElementsMatch(t,
			[]string{"userID", "name", "avatar", "status", "userType", "departmentNames"},
			rawObjectKeys(t, item))
	}

	// directory.departments.tree → contract/directory.Department（id/parentID/name/children）。
	res, err = findTool(t, tools, ToolDepartmentsTree).Handler(context.Background(), &mcp.Call{
		Tool:      ToolDepartmentsTree,
		Identity:  testIdentity(ScopeDepartmentsRead),
		Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	treeJSON := mustJSON(t, res)
	var treeNodes []json.RawMessage
	require.NoError(t, json.Unmarshal(treeJSON, &treeNodes))
	require.Len(t, treeNodes, 1)
	assert.ElementsMatch(t, []string{"id", "parentID", "name", "children"}, rawObjectKeys(t, treeNodes[0]))
	var rootObj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(treeNodes[0], &rootObj))
	var children []json.RawMessage
	require.NoError(t, json.Unmarshal(rootObj["children"], &children))
	require.Len(t, children, 1)
	assert.ElementsMatch(t, []string{"id", "parentID", "name"}, rawObjectKeys(t, children[0]))

	// directory.roles.list → contract/directory.RoleListResp（list / truncated）与 Role（code/name/appID）。
	res, err = findTool(t, tools, ToolRolesList).Handler(context.Background(), &mcp.Call{
		Tool:      ToolRolesList,
		Identity:  testIdentity(ScopeRolesRead),
		Arguments: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	rolesJSON := mustJSON(t, res)
	assert.ElementsMatch(t, []string{"list", "truncated"}, rawObjectKeys(t, rolesJSON))
	var rolesObj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(rolesJSON, &rolesObj))
	var rolesList []json.RawMessage
	require.NoError(t, json.Unmarshal(rolesObj["list"], &rolesList))
	require.Len(t, rolesList, 1)
	assert.ElementsMatch(t, []string{"code", "name", "appID"}, rawObjectKeys(t, rolesList[0]))
}

// TestAllThreeScopesGrantAllTools 对应 VM-09 ⑥：三个 scope 全授 → 4 个工具全 200（无错）。
func TestAllThreeScopesGrantAllTools(t *testing.T) {
	fx := seedDirectory(t)
	tools := Tools()
	all := testIdentity(ScopeMembersRead, ScopeDepartmentsRead, ScopeRolesRead)

	calls := []struct {
		name string
		args json.RawMessage
	}{
		{ToolMembersGet, mustJSON(t, map[string]any{"userID": fx.memberID})},
		{ToolMembersBatch, mustJSON(t, map[string]any{"ids": []string{fx.memberID, fx.machineID}})},
		{ToolDepartmentsTree, json.RawMessage(`{}`)},
		{ToolRolesList, json.RawMessage(`{}`)},
	}
	for _, c := range calls {
		res, err := findTool(t, tools, c.name).Handler(context.Background(), &mcp.Call{
			Tool:      c.name,
			Identity:  all,
			Arguments: c.args,
		})
		require.NoError(t, err, c.name)
		assert.NotNil(t, res, c.name)
	}
}

// TestCrossTenantErrorIndistinguishableFromMissing 断言「跨租户=不存在」：两者错误文案逐字相同（防枚举）。
func TestCrossTenantErrorIndistinguishableFromMissing(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersGet)
	call := func(id string) error {
		_, err := tl.Handler(context.Background(), &mcp.Call{
			Tool:      ToolMembersGet,
			Identity:  testIdentity(ScopeMembersRead),
			Arguments: mustJSON(t, map[string]any{"userID": id}),
		})
		return err
	}
	foreignErr := call(fx.foreignMemberID)
	missingErr := call("does-not-exist")
	require.Error(t, foreignErr)
	require.Error(t, missingErr)
	assert.Equal(t, missingErr.Error(), foreignErr.Error())
	assert.ErrorIs(t, foreignErr, code.GetError(code.RpDirectoryNotFoundError))
}

// TestDirectoryMembersBatchEmptyShapeAndDedupLimit 断言空 ids 的 JSON 形状是空数组（不是 null），
// 以及「去空白去重后」才计入 100 上限（原 102 个原始项归一为 100 → 允许）。
func TestDirectoryMembersBatchEmptyShapeAndDedupLimit(t *testing.T) {
	_ = seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersBatch)

	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersBatch,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: json.RawMessage(`{"ids":[]}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"list":[],"missing":[]}`, string(mustJSON(t, res)))

	ids := make([]string, 0, 102)
	for i := 0; i < 100; i++ {
		ids = append(ids, fmt.Sprintf("id-%03d", i))
	}
	ids = append(ids, "  id-000  ", "")
	res, err = tl.Handler(context.Background(), &mcp.Call{
		Tool:      ToolMembersBatch,
		Identity:  testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{"ids": ids}),
	})
	require.NoError(t, err)
	resp, ok := res.(*contractdir.MemberListResp)
	require.True(t, ok)
	assert.Len(t, resp.Missing, 100)
}

// TestBatchIgnoresTenantIDArguments 断言 arguments 里塞 tenantID / tenant_id 不改租户（VM-14 ④）：
// 仍只命中 Identity.TenantID 的成员，别租户 id 落 missing。
func TestBatchIgnoresTenantIDArguments(t *testing.T) {
	fx := seedDirectory(t)
	tl := findTool(t, Tools(), ToolMembersBatch)
	res, err := tl.Handler(context.Background(), &mcp.Call{
		Tool:     ToolMembersBatch,
		Identity: testIdentity(ScopeMembersRead),
		Arguments: mustJSON(t, map[string]any{
			"ids":       []string{fx.memberID, fx.foreignMemberID},
			"tenantID":  otherTenantID,
			"tenant_id": otherTenantID,
		}),
	})
	require.NoError(t, err)
	resp, ok := res.(*contractdir.MemberListResp)
	require.True(t, ok)
	require.Len(t, resp.List, 1)
	assert.Equal(t, fx.memberID, resp.List[0].UserID)
	assert.Equal(t, []string{fx.foreignMemberID}, resp.Missing)
}
