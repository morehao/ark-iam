// Package roleassignmentfilter 是角色绑定搜索过滤树的构造器（仅依赖 contract/directory）。
package roleassignmentfilter

import "github.com/morehao/ark-iam/contract/directory"

// And 组合角色绑定条件（单个条件直返节点；零个条件为空节点，服务端 400 invalid_filter）。
func And(children ...*directory.RoleAssignmentFilterNode) *directory.RoleAssignmentFilterNode {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.RoleAssignmentFilterNode{}
	}
	vals := make([]directory.RoleAssignmentFilterNode, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.RoleAssignmentFilterNode{And: vals}
}

// Or 组合角色绑定条件。
func Or(children ...*directory.RoleAssignmentFilterNode) *directory.RoleAssignmentFilterNode {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.RoleAssignmentFilterNode{}
	}
	vals := make([]directory.RoleAssignmentFilterNode, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.RoleAssignmentFilterNode{Or: vals}
}

// Not 取反。
func Not(child *directory.RoleAssignmentFilterNode) *directory.RoleAssignmentFilterNode {
	if child == nil {
		return &directory.RoleAssignmentFilterNode{}
	}
	return &directory.RoleAssignmentFilterNode{Not: child}
}

func compact(children []*directory.RoleAssignmentFilterNode) []*directory.RoleAssignmentFilterNode {
	out := make([]*directory.RoleAssignmentFilterNode, 0, len(children))
	for _, ch := range children {
		if ch == nil {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// UserIDs 成员主键 in 集合。
func UserIDs(ids ...string) *directory.RoleAssignmentFilterNode {
	return &directory.RoleAssignmentFilterNode{UserID: &directory.InFilter[string]{In: ids}}
}

// RoleIDs 角色主键 in 集合。
func RoleIDs(ids ...string) *directory.RoleAssignmentFilterNode {
	return &directory.RoleAssignmentFilterNode{RoleID: &directory.InFilter[string]{In: ids}}
}

// AppIDs 所属应用 in 集合。
func AppIDs(ids ...string) *directory.RoleAssignmentFilterNode {
	return &directory.RoleAssignmentFilterNode{AppID: &directory.InFilter[string]{In: ids}}
}
