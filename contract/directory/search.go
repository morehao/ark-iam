// 本文件是目录搜索 API（/v1/rp/directory/*/search）的 wire 契约。
//
// 设计基线：.dsh/docs/specs/2026-12-28-directory-query-design.md §4、§6、§7。
//
// 依赖纪律：仅标准库（与 directory.go 相同），不 import gin/gorm/redis，也不 import pkg/sdk。
package directory

// ---------------------------------------------------------------------------
// 共享枚举（具名类型：全链路复用，禁止裸字符串）
// ---------------------------------------------------------------------------

// MemberStatus 是成员筛选用的会员状态枚举（wire 值对齐 iam_user.status）。
type MemberStatus string

const (
	MemberStatusActive    MemberStatus = "active"
	MemberStatusSuspended MemberStatus = "suspended"
)

// MemberUserType 是成员筛选用的账号类型枚举（wire 值对齐 iam_user.user_type）。
type MemberUserType string

const (
	MemberUserTypeMember  MemberUserType = "member"
	MemberUserTypeMachine MemberUserType = "machine"
)

// DepartmentRelationType 是部门关系枚举（wire 值对齐 iam_department_user.relation_type）。
type DepartmentRelationType string

const (
	DepartmentRelationPrimary   DepartmentRelationType = "primary"
	DepartmentRelationSecondary DepartmentRelationType = "secondary"
	DepartmentRelationLeader    DepartmentRelationType = "leader"
)

// DepartmentScope 是部门谓词的子树范围：direct 只看直接命中该部门，
// subtree 含自身（按 dept_path 判断）。
type DepartmentScope string

const (
	DepartmentScopeDirect  DepartmentScope = "direct"
	DepartmentScopeSubtree DepartmentScope = "subtree"
)

// NameMatchMethod 是 name 谓词的匹配方法（区分大小写、字面匹配）。
type NameMatchMethod string

const (
	NameMatchExact    NameMatchMethod = "exact"
	NameMatchPrefix   NameMatchMethod = "prefix"
	NameMatchContains NameMatchMethod = "contains"
)

// SortDirection 是排序方向。
type SortDirection string

const (
	SortDirectionAsc  SortDirection = "asc"
	SortDirectionDesc SortDirection = "desc"
)

// MemberSortField 是成员搜索允许的排序字段（默认按根主键 id 序）。
type MemberSortField string

const (
	MemberSortFieldID   MemberSortField = "id"
	MemberSortFieldName MemberSortField = "name"
)

// MemberExpand 是成员搜索的一级展开项。
type MemberExpand string

const (
	MemberExpandDepartments MemberExpand = "departments"
	MemberExpandRoles       MemberExpand = "roles"
)

// DepartmentExpand 是部门搜索的一级展开项。
type DepartmentExpand string

const (
	DepartmentExpandParent DepartmentExpand = "parent"
)

// DepartmentMembershipExpand 是部门关系搜索的一级展开项。
type DepartmentMembershipExpand string

const (
	DepartmentMembershipExpandMember     DepartmentMembershipExpand = "member"
	DepartmentMembershipExpandDepartment DepartmentMembershipExpand = "department"
)

// RoleAssignmentExpand 是角色绑定搜索的一级展开项。
type RoleAssignmentExpand string

const (
	RoleAssignmentExpandMember RoleAssignmentExpand = "member"
	RoleAssignmentExpandRole   RoleAssignmentExpand = "role"
)

// ---------------------------------------------------------------------------
// 通用叶子：非空 in 集合 / 名称谓词 / eq 精确值
// ---------------------------------------------------------------------------

// InFilter 是「非空 in 集合」叶子（ID 与枚举统一用此形状）：集合内任一命中。
// 例：{"status":{"in":["active"]}}。
type InFilter[T any] struct {
	In []T `json:"in"`
}

// NameFilter 是 name 谓词：method 取 exact/prefix/contains，value 非空。
// 例：{"name":{"method":"prefix","value":"张"}}。
type NameFilter struct {
	Method NameMatchMethod `json:"method"`
	Value  string          `json:"value"`
}

// EqFilter 是单值精确叶子（email / phone 用）：单个非空 eq。
// 例：{"phone":{"eq":"+8613800000000"}}。
type EqFilter struct {
	Eq string `json:"eq"`
}

// ---------------------------------------------------------------------------
// 结构化叶子：成员搜索的 department / role
// ---------------------------------------------------------------------------

// MemberDepartmentFilter 是成员搜索的 department 谓词。
//
// DepartmentIDs 必填非空；Scope 缺省 direct；RelationTypes 省略表示任一可见关系。
type MemberDepartmentFilter struct {
	DepartmentIDs []string                 `json:"departmentIDs"`
	Scope         DepartmentScope          `json:"scope,omitempty"`
	RelationTypes []DepartmentRelationType `json:"relationTypes,omitempty"`
}

// MemberRoleFilter 是成员搜索的 role 谓词：roleIDs 与 appID(+可选 codes) 互斥二选一。
type MemberRoleFilter struct {
	RoleIDs []string `json:"roleIDs,omitempty"`
	AppID   string   `json:"appID,omitempty"`
	Codes   []string `json:"codes,omitempty"`
}

// ---------------------------------------------------------------------------
// 过滤树节点（资源专属强类型）
// ---------------------------------------------------------------------------

// MemberFilter 是成员搜索的一个过滤节点（每个节点恰有一个非零字段）。
type MemberFilter struct {
	And []MemberFilter `json:"and,omitempty"`
	Or  []MemberFilter `json:"or,omitempty"`
	Not *MemberFilter  `json:"not,omitempty"`

	UserID     *InFilter[string]         `json:"userID,omitempty"`
	Name       *NameFilter               `json:"name,omitempty"`
	Status     *InFilter[MemberStatus]   `json:"status,omitempty"`
	UserType   *InFilter[MemberUserType] `json:"userType,omitempty"`
	Email      *EqFilter                 `json:"email,omitempty"`
	Phone      *EqFilter                 `json:"phone,omitempty"`
	Department *MemberDepartmentFilter   `json:"department,omitempty"`
	Role       *MemberRoleFilter         `json:"role,omitempty"`
}

// DepartmentFilter 是部门资源搜索的一个过滤节点。
type DepartmentFilter struct {
	And []DepartmentFilter `json:"and,omitempty"`
	Or  []DepartmentFilter `json:"or,omitempty"`
	Not *DepartmentFilter  `json:"not,omitempty"`

	DepartmentID *InFilter[string] `json:"departmentID,omitempty"`
	ParentID     *InFilter[string] `json:"parentID,omitempty"`
	Name         *NameFilter       `json:"name,omitempty"`
	SubtreeOf    *InFilter[string] `json:"subtreeOf,omitempty"`
}

// RoleFilter 是角色资源搜索的一个过滤节点。
type RoleFilter struct {
	And []RoleFilter `json:"and,omitempty"`
	Or  []RoleFilter `json:"or,omitempty"`
	Not *RoleFilter  `json:"not,omitempty"`

	RoleID *InFilter[string] `json:"roleID,omitempty"`
	AppID  *InFilter[string] `json:"appID,omitempty"`
	Code   *InFilter[string] `json:"code,omitempty"`
	Name   *NameFilter       `json:"name,omitempty"`
}

// DepartmentMembershipFilterNode 是部门关系搜索的一个过滤节点。
type DepartmentMembershipFilterNode struct {
	And []DepartmentMembershipFilterNode `json:"and,omitempty"`
	Or  []DepartmentMembershipFilterNode `json:"or,omitempty"`
	Not *DepartmentMembershipFilterNode  `json:"not,omitempty"`

	UserID       *InFilter[string]                 `json:"userID,omitempty"`
	DepartmentID *InFilter[string]                 `json:"departmentID,omitempty"`
	SubtreeOf    *InFilter[string]                 `json:"subtreeOf,omitempty"`
	RelationType *InFilter[DepartmentRelationType] `json:"relationType,omitempty"`
}

// RoleAssignmentFilterNode 是角色绑定搜索的一个过滤节点。
type RoleAssignmentFilterNode struct {
	And []RoleAssignmentFilterNode `json:"and,omitempty"`
	Or  []RoleAssignmentFilterNode `json:"or,omitempty"`
	Not *RoleAssignmentFilterNode  `json:"not,omitempty"`

	UserID *InFilter[string] `json:"userID,omitempty"`
	RoleID *InFilter[string] `json:"roleID,omitempty"`
	AppID  *InFilter[string] `json:"appID,omitempty"`
}

// ---------------------------------------------------------------------------
// 分页 / 排序
// ---------------------------------------------------------------------------

// PageRequest 是单页请求：Limit 默认 20，最大 100。
type PageRequest struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// PageResponse 是分页响应：HasMore=true 时 NextCursor 非空。
type PageResponse struct {
	HasMore    bool   `json:"hasMore"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// SortSpec 是一条排序：Field 必须是对应资源允许的字段，Direction 缺省 asc。
type SortSpec struct {
	Field     string        `json:"field"`
	Direction SortDirection `json:"direction,omitempty"`
}

// ---------------------------------------------------------------------------
// 摘要与搜索结果（五类资源）
// ---------------------------------------------------------------------------

// MemberDepartmentSummary 是成员摘要中的一条部门关系。
type MemberDepartmentSummary struct {
	DepartmentID string                 `json:"departmentID"`
	Name         string                 `json:"name"`
	RelationType DepartmentRelationType `json:"relationType"`
}

// RoleSummary 是角色摘要（含 roleID、appID、code、name）。
type RoleSummary struct {
	RoleID string `json:"roleID"`
	AppID  string `json:"appID"`
	Code   string `json:"code"`
	Name   string `json:"name"`
}

// MemberSummary 是成员搜索的摘要行（不回显联系方式）。
//
// Departments/Roles 为可选具名切片指针：nil = 未请求该展开；
// 非 nil 空切片 = 已加载且为空。
type MemberSummary struct {
	UserID      string                     `json:"userID"`
	Name        string                     `json:"name"`
	Avatar      string                     `json:"avatar"`
	Status      MemberStatus               `json:"status"`
	UserType    MemberUserType             `json:"userType"`
	Departments *[]MemberDepartmentSummary `json:"departments,omitempty"`
	Roles       *[]RoleSummary             `json:"roles,omitempty"`
}

// MemberSearchReq 是 POST /v1/rp/directory/members/search 的请求体。
type MemberSearchReq struct {
	Filter *MemberFilter  `json:"filter,omitempty"`
	Expand []MemberExpand `json:"expand,omitempty"`
	Sort   []SortSpec     `json:"sort,omitempty"`
	Page   PageRequest    `json:"page,omitempty"`
}

// MemberSearchResp 是成员搜索响应（放入统一 envelope 的 data）。
type MemberSearchResp struct {
	List []MemberSummary `json:"list"`
	Page PageResponse    `json:"page"`
}

// DepartmentSummary 是部门搜索的摘要行。Parent 非 nil 表示已加载父节点。
type DepartmentSummary struct {
	DepartmentID string             `json:"departmentID"`
	ParentID     string             `json:"parentID"`
	Name         string             `json:"name"`
	Parent       *DepartmentSummary `json:"parent,omitempty"`
}

// DepartmentSearchReq 是 POST /v1/rp/directory/departments/search 的请求体。
type DepartmentSearchReq struct {
	Filter *DepartmentFilter  `json:"filter,omitempty"`
	Expand []DepartmentExpand `json:"expand,omitempty"`
	Sort   []SortSpec         `json:"sort,omitempty"`
	Page   PageRequest        `json:"page,omitempty"`
}

// DepartmentSearchResp 是部门搜索响应。
type DepartmentSearchResp struct {
	List []DepartmentSummary `json:"list"`
	Page PageResponse        `json:"page"`
}

// RoleSearchReq 是 POST /v1/rp/directory/roles/search 的请求体。
type RoleSearchReq struct {
	Filter *RoleFilter `json:"filter,omitempty"`
	Sort   []SortSpec  `json:"sort,omitempty"`
	Page   PageRequest `json:"page,omitempty"`
}

// RoleSearchResp 是角色搜索响应。
type RoleSearchResp struct {
	List []RoleSummary `json:"list"`
	Page PageResponse  `json:"page"`
}

// DepartmentMembershipSummary 是部门关系搜索的一行。
type DepartmentMembershipSummary struct {
	UserID       string                 `json:"userID"`
	DepartmentID string                 `json:"departmentID"`
	RelationType DepartmentRelationType `json:"relationType"`
	Member       *MemberSummary         `json:"member,omitempty"`
	Department   *DepartmentSummary     `json:"department,omitempty"`
}

// DepartmentMembershipSearchReq 是 POST /v1/rp/directory/department-memberships/search 的请求体。
type DepartmentMembershipSearchReq struct {
	Filter *DepartmentMembershipFilterNode `json:"filter,omitempty"`
	Expand []DepartmentMembershipExpand    `json:"expand,omitempty"`
	Sort   []SortSpec                      `json:"sort,omitempty"`
	Page   PageRequest                     `json:"page,omitempty"`
}

// DepartmentMembershipSearchResp 是部门关系搜索响应。
type DepartmentMembershipSearchResp struct {
	List []DepartmentMembershipSummary `json:"list"`
	Page PageResponse                  `json:"page"`
}

// RoleAssignmentSummary 是角色绑定搜索的一行。
type RoleAssignmentSummary struct {
	UserID string         `json:"userID"`
	RoleID string         `json:"roleID"`
	Member *MemberSummary `json:"member,omitempty"`
	Role   *RoleSummary   `json:"role,omitempty"`
}

// RoleAssignmentSearchReq 是 POST /v1/rp/directory/role-assignments/search 的请求体。
type RoleAssignmentSearchReq struct {
	Filter *RoleAssignmentFilterNode `json:"filter,omitempty"`
	Expand []RoleAssignmentExpand    `json:"expand,omitempty"`
	Sort   []SortSpec                `json:"sort,omitempty"`
	Page   PageRequest               `json:"page,omitempty"`
}

// RoleAssignmentSearchResp 是角色绑定搜索响应。
type RoleAssignmentSearchResp struct {
	List []RoleAssignmentSummary `json:"list"`
	Page PageResponse            `json:"page"`
}

// ---------------------------------------------------------------------------
// 预算 / 上限（设计 §7.1）
// ---------------------------------------------------------------------------

const (
	// MaxSearchRequestBytes 是单个搜索请求体的字节上限（64 KiB）。
	MaxSearchRequestBytes = 64 * 1024
	// MaxFilterDepth 是过滤树深度上限（树深 5）。
	MaxFilterDepth = 5
	// MaxFilterNodes 是一棵过滤树的节点数上限（50）。
	MaxFilterNodes = 50
	// MaxGroupChildren 是 and/or 单组子节点数上限（20）。
	MaxGroupChildren = 20
	// MaxIDSetSize 是单个 ID 集合的元素数上限（100）。
	MaxIDSetSize = 100
	// MaxSubtreeRoots 是单次搜索子树根合计上限（10）。
	MaxSubtreeRoots = 10
	// MaxExpandRowsPerPage 是每类展开每页的行数上限（500）。
	MaxExpandRowsPerPage = 500
	// MaxPageLimit 是单页最大条数（100）。
	MaxPageLimit = 100
	// DefaultPageLimit 是单页默认条数（20）。
	DefaultPageLimit = 20
)

// ---------------------------------------------------------------------------
// 搜索错误码（wire 契约，映射 400 的细分 reason）
// ---------------------------------------------------------------------------

// SearchErrorCode 是目录搜索 400 错误信封中的细分错误码。
type SearchErrorCode string

const (
	// SearchErrorInvalidFilter：filter 不合法（未知字段、重复键、空节点、错误枚举、深度超限等）。
	SearchErrorInvalidFilter SearchErrorCode = "invalid_filter"
	// SearchErrorQueryTooComplex：请求超出预算（节点数、ID 集合数、子树根数、请求体大小）。
	SearchErrorQueryTooComplex SearchErrorCode = "query_too_complex"
	// SearchErrorInvalidCursor：分页游标无效、过期或与当前请求/租户不匹配。
	SearchErrorInvalidCursor SearchErrorCode = "invalid_cursor"
	// SearchErrorExpandLimit：展开结果超出每页上限（500 行）。
	SearchErrorExpandLimit SearchErrorCode = "expand_limit"
)

// SearchError 是 wire 契约校验的错误载体（Code 稳定可判，Msg 给人看）。
type SearchError struct {
	Code SearchErrorCode
	Msg  string
}

func (e *SearchError) Error() string {
	if e == nil {
		return ""
	}
	return string(e.Code) + ": " + e.Msg
}

// ---------------------------------------------------------------------------
// 搜索权限 scope 常量（设计 §7.2）
// ---------------------------------------------------------------------------

const (
	// ScopeMembersSearch 是成员搜索的端点权限。
	ScopeMembersSearch = "directory.members:search"
	// ScopeContactsLookup 是 email/phone 叶子的额外权限（两者共享）。
	ScopeContactsLookup = "directory.contacts:lookup"
	// ScopeDepartmentsRead 是部门资源、部门谓词及展开的权限。
	ScopeDepartmentsRead = "directory.departments:read"
	// ScopeRolesRead 是角色资源、角色谓词及展开的权限。
	ScopeRolesRead = "directory.roles:read"
)
