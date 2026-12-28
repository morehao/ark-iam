// Package membershipfilter 是部门关系搜索过滤树的构造器（仅依赖 contract/directory）。
package membershipfilter

import "github.com/morehao/ark-iam/contract/directory"

// And 组合部门关系条件（单个条件直返节点；零个条件为空节点，服务端 400 invalid_filter）。
func And(children ...*directory.DepartmentMembershipFilterNode) *directory.DepartmentMembershipFilterNode {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.DepartmentMembershipFilterNode{}
	}
	vals := make([]directory.DepartmentMembershipFilterNode, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.DepartmentMembershipFilterNode{And: vals}
}

// Or 组合部门关系条件。
func Or(children ...*directory.DepartmentMembershipFilterNode) *directory.DepartmentMembershipFilterNode {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.DepartmentMembershipFilterNode{}
	}
	vals := make([]directory.DepartmentMembershipFilterNode, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.DepartmentMembershipFilterNode{Or: vals}
}

// Not 取反。
func Not(child *directory.DepartmentMembershipFilterNode) *directory.DepartmentMembershipFilterNode {
	if child == nil {
		return &directory.DepartmentMembershipFilterNode{}
	}
	return &directory.DepartmentMembershipFilterNode{Not: child}
}

func compact(children []*directory.DepartmentMembershipFilterNode) []*directory.DepartmentMembershipFilterNode {
	out := make([]*directory.DepartmentMembershipFilterNode, 0, len(children))
	for _, ch := range children {
		if ch == nil {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// UserIDs 成员主键 in 集合。
func UserIDs(ids ...string) *directory.DepartmentMembershipFilterNode {
	return &directory.DepartmentMembershipFilterNode{UserID: &directory.InFilter[string]{In: ids}}
}

// DepartmentIDs 部门主键 in 集合。
func DepartmentIDs(ids ...string) *directory.DepartmentMembershipFilterNode {
	return &directory.DepartmentMembershipFilterNode{DepartmentID: &directory.InFilter[string]{In: ids}}
}

// SubtreeOf 部门子树。
func SubtreeOf(deptIDs ...string) *directory.DepartmentMembershipFilterNode {
	return &directory.DepartmentMembershipFilterNode{SubtreeOf: &directory.InFilter[string]{In: deptIDs}}
}

// RelationTypes 关系类型 in 集合。
func RelationTypes(types ...directory.DepartmentRelationType) *directory.DepartmentMembershipFilterNode {
	return &directory.DepartmentMembershipFilterNode{RelationType: &directory.InFilter[directory.DepartmentRelationType]{In: types}}
}
