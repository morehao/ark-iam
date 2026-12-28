// Package rolefilter 是角色搜索过滤树的构造器（仅依赖 contract/directory）。
package rolefilter

import "github.com/morehao/ark-iam/contract/directory"

// And 组合角色条件（单个条件直返节点；零个条件为空节点，服务端 400 invalid_filter）。
func And(children ...*directory.RoleFilter) *directory.RoleFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.RoleFilter{}
	}
	vals := make([]directory.RoleFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.RoleFilter{And: vals}
}

// Or 组合角色条件。
func Or(children ...*directory.RoleFilter) *directory.RoleFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.RoleFilter{}
	}
	vals := make([]directory.RoleFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.RoleFilter{Or: vals}
}

// Not 取反。
func Not(child *directory.RoleFilter) *directory.RoleFilter {
	if child == nil {
		return &directory.RoleFilter{}
	}
	return &directory.RoleFilter{Not: child}
}

func compact(children []*directory.RoleFilter) []*directory.RoleFilter {
	out := make([]*directory.RoleFilter, 0, len(children))
	for _, ch := range children {
		if ch == nil {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// RoleIDs 角色主键 in 集合。
func RoleIDs(ids ...string) *directory.RoleFilter {
	return &directory.RoleFilter{RoleID: &directory.InFilter[string]{In: ids}}
}

// AppIDs 所属应用 in 集合。
func AppIDs(ids ...string) *directory.RoleFilter {
	return &directory.RoleFilter{AppID: &directory.InFilter[string]{In: ids}}
}

// Codes 角色编码 in 集合（必须同时用 AppIDs 绑定 appID）。
func Codes(codes ...string) *directory.RoleFilter {
	return &directory.RoleFilter{Code: &directory.InFilter[string]{In: codes}}
}

// NamePrefix 名称前缀匹配。
func NamePrefix(value string) *directory.RoleFilter {
	return &directory.RoleFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: value}}
}
