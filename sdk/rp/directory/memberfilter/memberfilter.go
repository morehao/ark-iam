// Package memberfilter 是成员搜索过滤树的构造器（设计 §6 的 mf 导入别名）。
//
// 仅依赖 contract/directory：构造器返回资源专属节点（*directory.MemberFilter），
// 其他资源的条件类型不能传进来（编译期保证）。
package memberfilter

import "github.com/morehao/ark-iam/contract/directory"

// And 组合多个条件（全部满足）。只有一个条件时直接返回该节点（不套一层）；
// 零个条件返回空节点（服务端会以 400 invalid_filter 拒绝，列出全部必须主动省略 filter）。
func And(children ...*directory.MemberFilter) *directory.MemberFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.MemberFilter{}
	}
	vals := make([]directory.MemberFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.MemberFilter{And: vals}
}

// Or 组合多个条件（任一满足）。语义同 And。
func Or(children ...*directory.MemberFilter) *directory.MemberFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.MemberFilter{}
	}
	vals := make([]directory.MemberFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.MemberFilter{Or: vals}
}

// Not 对条件取反（取当前可见集合内的补集）。
func Not(child *directory.MemberFilter) *directory.MemberFilter {
	if child == nil {
		return &directory.MemberFilter{}
	}
	return &directory.MemberFilter{Not: child}
}

func compact(children []*directory.MemberFilter) []*directory.MemberFilter {
	out := make([]*directory.MemberFilter, 0, len(children))
	for _, ch := range children {
		if ch == nil {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// PhoneEquals 邮箱/手机精确叶子（单个非空 eq；服务端会按 IAM 写入规则比较）。
func PhoneEquals(phone string) *directory.MemberFilter {
	return &directory.MemberFilter{Phone: &directory.EqFilter{Eq: phone}}
}

// EmailEquals 邮箱精确叶子。
func EmailEquals(email string) *directory.MemberFilter {
	return &directory.MemberFilter{Email: &directory.EqFilter{Eq: email}}
}

// StatusIs 状态 in 集合（单个）。
func StatusIs(status directory.MemberStatus) *directory.MemberFilter {
	return &directory.MemberFilter{Status: &directory.InFilter[directory.MemberStatus]{In: []directory.MemberStatus{status}}}
}

// StatusIn 状态 in 集合。
func StatusIn(statuses ...directory.MemberStatus) *directory.MemberFilter {
	return &directory.MemberFilter{Status: &directory.InFilter[directory.MemberStatus]{In: statuses}}
}

// UserTypeIs 账号类型 in 集合（单个）。
func UserTypeIs(t directory.MemberUserType) *directory.MemberFilter {
	return &directory.MemberFilter{UserType: &directory.InFilter[directory.MemberUserType]{In: []directory.MemberUserType{t}}}
}

// UserTypeIn 账号类型 in 集合。
func UserTypeIn(types ...directory.MemberUserType) *directory.MemberFilter {
	return &directory.MemberFilter{UserType: &directory.InFilter[directory.MemberUserType]{In: types}}
}

// UserIDs 成员主键 in 集合。
func UserIDs(ids ...string) *directory.MemberFilter {
	return &directory.MemberFilter{UserID: &directory.InFilter[string]{In: ids}}
}

// NameEquals 姓名精确匹配（区分大小写、字面匹配）。
func NameEquals(value string) *directory.MemberFilter {
	return &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchExact, Value: value}}
}

// NamePrefix 姓名前缀匹配。
func NamePrefix(value string) *directory.MemberFilter {
	return &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: value}}
}

// NameContains 姓名包含匹配。
func NameContains(value string) *directory.MemberFilter {
	return &directory.MemberFilter{Name: &directory.NameFilter{Method: directory.NameMatchContains, Value: value}}
}

// Department 部门关系谓词（同一条关系须满足全部条件）。
func Department(f directory.MemberDepartmentFilter) *directory.MemberFilter {
	ff := f
	return &directory.MemberFilter{Department: &ff}
}

// InDepartmentSubtree 部门子树（含自身）的某个/全部关系。
func InDepartmentSubtree(deptIDs ...string) *directory.MemberFilter {
	return Department(directory.MemberDepartmentFilter{
		DepartmentIDs: deptIDs, Scope: directory.DepartmentScopeSubtree,
	})
}

// InDepartmentDirect 仅直接命中该部门。
func InDepartmentDirect(deptIDs ...string) *directory.MemberFilter {
	return Department(directory.MemberDepartmentFilter{
		DepartmentIDs: deptIDs, Scope: directory.DepartmentScopeDirect,
	})
}

// Role 角色谓词（roleIDs 或 appID + codes，互斥）。
func Role(f directory.MemberRoleFilter) *directory.MemberFilter {
	ff := f
	return &directory.MemberFilter{Role: &ff}
}

// HasRole 拥有某个直接角色绑定。
func HasRole(roleID string) *directory.MemberFilter {
	return Role(directory.MemberRoleFilter{RoleIDs: []string{roleID}})
}

// HasRoleInApp 拥有 appID 下的角色（可选 codes 收窄）。
func HasRoleInApp(appID string, codes ...string) *directory.MemberFilter {
	return Role(directory.MemberRoleFilter{AppID: appID, Codes: codes})
}
