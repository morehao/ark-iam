package directory

import (
	"encoding/json"
	"strings"
	"testing"
)

func wantCode(t *testing.T, err error, want SearchErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %q, got nil", want)
	}
	se, ok := err.(*SearchError)
	if !ok {
		t.Fatalf("expected *SearchError, got %T: %v", err, err)
	}
	if se.Code != want {
		t.Fatalf("expected code %q, got %q (%s)", want, se.Code, se.Msg)
	}
}

// 设计 §4.1 的手机号 + 部门 + 状态组合必须原样解析成功。
func TestParseMemberSearchReq_DesignExample41(t *testing.T) {
	raw := `{"filter":{"and":[
		{"phone":{"eq":"+8613800000000"}},
		{"status":{"in":["active"]}},
		{"department":{"departmentIDs":["rd"],"scope":"subtree","relationTypes":["primary"]}}
	]}}`
	req, err := ParseMemberSearchReq([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Filter == nil || len(req.Filter.And) != 3 {
		t.Fatalf("expected 3 AND children, got %+v", req.Filter)
	}
	if req.Filter.And[0].Phone == nil || req.Filter.And[0].Phone.Eq != "+8613800000000" {
		t.Fatalf("phone leaf not parsed: %+v", req.Filter.And[0])
	}
	if req.Filter.And[1].Status == nil || len(req.Filter.And[1].Status.In) != 1 || req.Filter.And[1].Status.In[0] != MemberStatusActive {
		t.Fatalf("status leaf not parsed: %+v", req.Filter.And[1])
	}
	d := req.Filter.And[2].Department
	if d == nil || d.Scope != DepartmentScopeSubtree || len(d.RelationTypes) != 1 || d.RelationTypes[0] != DepartmentRelationPrimary {
		t.Fatalf("department leaf not parsed: %+v", d)
	}
}

// 设计 §4.2 的嵌套 OR/AND + 展开 + 排序 + 分页示例必须解析成功。
func TestParseMemberSearchReq_DesignExample42(t *testing.T) {
	raw := `{
	  "filter": {"and":[
	    {"status":{"in":["active"]}},
	    {"userType":{"in":["member"]}},
	    {"or":[
	      {"department":{"departmentIDs":["rd"],"scope":"subtree","relationTypes":["leader"]}},
	      {"and":[
	        {"department":{"departmentIDs":["product"],"scope":"direct","relationTypes":["primary"]}},
	        {"role":{"roleIDs":["role-a"]}}
	      ]}
	    ]}
	  ]},
	  "expand":["departments","roles"],
	  "sort":[{"field":"name","direction":"asc"}],
	  "page":{"limit":20}
	}`
	req, err := ParseMemberSearchReq([]byte(raw))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(req.Expand) != 2 || req.Expand[0] != MemberExpandDepartments || req.Expand[1] != MemberExpandRoles {
		t.Fatalf("expand not parsed: %+v", req.Expand)
	}
	if len(req.Sort) != 1 || req.Sort[0].Field != "name" || req.Sort[0].Direction != SortDirectionAsc {
		t.Fatalf("sort not parsed: %+v", req.Sort)
	}
	if req.Page.Limit != 20 {
		t.Fatalf("page limit not parsed: %+v", req.Page)
	}
}

func TestParseMemberSearchReq_InvalidFilterCases(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want SearchErrorCode
	}{
		{"unknown field", `{"filter":{"bogus":{"in":["x"]}}}`, SearchErrorInvalidFilter},
		{"duplicate key", `{"filter":{"and":[{"status":{"in":["active"]}},{"status":{"in":["active"]}}]},"filter":{"status":{"in":["active"]}}}`, SearchErrorInvalidFilter},
		{"duplicate key in leaf", `{"filter":{"status":{"in":["active"],"in":["suspended"]}}}`, SearchErrorInvalidFilter},
		{"empty node", `{"filter":{}}`, SearchErrorInvalidFilter},
		{"explicit null filter", `{"filter":null}`, SearchErrorInvalidFilter},
		{"explicit null leaf", `{"filter":{"status":null}}`, SearchErrorInvalidFilter},
		{"empty in array", `{"filter":{"status":{"in":[]}}}`, SearchErrorInvalidFilter},
		{"wrong enum", `{"filter":{"status":{"in":["bogus"]}}}`, SearchErrorInvalidFilter},
		{"and single child", `{"filter":{"and":[{"status":{"in":["active"]}}]}}`, SearchErrorInvalidFilter},
		{"not array", `{"filter":{"not":[{"status":{"in":["active"]}}]}}`, SearchErrorInvalidFilter},
		{"name bad method", `{"filter":{"name":{"method":"regex","value":"x"}}}`, SearchErrorInvalidFilter},
		{"name missing value", `{"filter":{"name":{"method":"exact"}}}`, SearchErrorInvalidFilter},
		{"role mixed", `{"filter":{"role":{"roleIDs":["r"],"appID":"a"}}}`, SearchErrorInvalidFilter},
		{"codes without appID", `{"filter":{"role":{"codes":["c"]}}}`, SearchErrorInvalidFilter},
		{"role empty", `{"filter":{"role":{}}}`, SearchErrorInvalidFilter},
		{"department missing ids", `{"filter":{"department":{"scope":"subtree"}}}`, SearchErrorInvalidFilter},
		{"department bad scope", `{"filter":{"department":{"departmentIDs":["d"],"scope":"deep"}}}`, SearchErrorInvalidFilter},
		{"department bad relation", `{"filter":{"department":{"departmentIDs":["d"],"relationTypes":["boss"]}}}`, SearchErrorInvalidFilter},
		{"expand unknown", `{"expand":["nope"]}`, SearchErrorInvalidFilter},
		{"expand empty", `{"expand":[]}`, SearchErrorInvalidFilter},
		{"sort bad field", `{"sort":[{"field":"avatar"}]}`, SearchErrorInvalidFilter},
		{"page limit too big", `{"page":{"limit":101}}`, SearchErrorInvalidFilter},
		{"page limit zero", `{"page":{"limit":0}}`, SearchErrorInvalidFilter},
		{"unknown top-level field", `{"foo":1}`, SearchErrorInvalidFilter},
		{"empty body", ``, SearchErrorInvalidFilter},
		{"not an object", `[]`, SearchErrorInvalidFilter},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseMemberSearchReq([]byte(tc.raw))
			wantCode(t, err, tc.want)
		})
	}
}

func TestParseMemberSearchReq_BudgetCases(t *testing.T) {
	// 深度 > 5：嵌套 6 层 not。
	deep := `{"filter":{"not":{"not":{"not":{"not":{"not":{"status":{"in":["active"]}}}}}}}}`
	_, err := ParseMemberSearchReq([]byte(deep))
	wantCode(t, err, SearchErrorQueryTooComplex)

	// 节点数 > 50：51 个 OR 子节点（每个 1 节点 + 父节点 1 = 52）。
	var b strings.Builder
	b.WriteString(`{"filter":{"or":[`)
	for i := 0; i < 51; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"status":{"in":["active"]}}`)
	}
	b.WriteString(`]}}`)
	_, err = ParseMemberSearchReq([]byte(b.String()))
	wantCode(t, err, SearchErrorQueryTooComplex)

	// 单个 ID 集合 > 100。
	var ids []string
	for i := 0; i < 101; i++ {
		ids = append(ids, `"u-`+itoa(i)+`"`)
	}
	raw := `{"filter":{"userID":{"in":[` + strings.Join(ids, ",") + `]}}}`
	_, err = ParseMemberSearchReq([]byte(raw))
	wantCode(t, err, SearchErrorQueryTooComplex)

	// 请求体 > 64 KiB。
	big := `{"filter":{"name":{"method":"exact","value":"` + strings.Repeat("x", MaxSearchRequestBytes) + `"}}}`
	_, err = ParseMemberSearchReq([]byte(big))
	wantCode(t, err, SearchErrorQueryTooComplex)

	// 子树根合计 > 10。
	var depts []string
	for i := 0; i < 11; i++ {
		depts = append(depts, `"d-`+itoa(i)+`"`)
	}
	raw = `{"filter":{"department":{"departmentIDs":[` + strings.Join(depts, ",") + `],"scope":"subtree"}}}`
	_, err = ParseMemberSearchReq([]byte(raw))
	wantCode(t, err, SearchErrorQueryTooComplex)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// 未请求展开 → 字段省略；已加载且为空 → 空数组。
func TestMemberSummary_ExpandNilVsEmpty(t *testing.T) {
	notRequested := MemberSummary{UserID: "u1", Status: MemberStatusActive, UserType: MemberUserTypeMember}
	b, err := json.Marshal(notRequested)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "departments") || strings.Contains(string(b), "roles") {
		t.Fatalf("未请求展开不应出现 departments/roles: %s", b)
	}

	empty := []MemberDepartmentSummary{}
	emptyRoles := []RoleSummary{}
	loaded := MemberSummary{UserID: "u2", Status: MemberStatusActive, UserType: MemberUserTypeMember, Departments: &empty, Roles: &emptyRoles}
	b, err = json.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"departments":[]`) || !strings.Contains(string(b), `"roles":[]`) {
		t.Fatalf("已加载空集合应序列化为空数组: %s", b)
	}
}

// 其他四类资源的最小解析冒烟 + 关键失败。
func TestParseOtherSearchReqs(t *testing.T) {
	if _, err := ParseDepartmentSearchReq([]byte(`{"filter":{"subtreeOf":{"in":["d1"]}},"expand":["parent"],"page":{"limit":5}}`)); err != nil {
		t.Fatalf("department parse: %v", err)
	}
	if _, err := ParseRoleSearchReq([]byte(`{"filter":{"and":[{"appID":{"in":["a1"]}},{"code":{"in":["admin"]}},{"name":{"method":"contains","value":"管理"}}]}}`)); err != nil {
		t.Fatalf("role parse: %v", err)
	}
	if _, err := ParseDepartmentMembershipSearchReq([]byte(`{"filter":{"relationType":{"in":["leader"]}},"expand":["member","department"]}`)); err != nil {
		t.Fatalf("membership parse: %v", err)
	}
	if _, err := ParseRoleAssignmentSearchReq([]byte(`{"filter":{"and":[{"userID":{"in":["u1"]}},{"roleID":{"in":["r1"]}}]},"expand":["role"]}`)); err != nil {
		t.Fatalf("role-assignment parse: %v", err)
	}
	// 角色 code 需绑定 appID 由服务层语义约束（此处仍可单独解析 code）。
	if _, err := ParseDepartmentMembershipSearchReq([]byte(`{"filter":{"relationType":{"in":["boss"]}}}`)); err == nil {
		t.Fatalf("expected invalid relationType enum error")
	}
	if _, err := ParseRoleSearchReq([]byte(`{"expand":["departments"]}`)); err == nil {
		t.Fatalf("role search should not accept expand")
	}
}
