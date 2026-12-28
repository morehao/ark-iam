// Package departmentfilter 是部门搜索过滤树的构造器（仅依赖 contract/directory）。
package departmentfilter

import "github.com/morehao/ark-iam/contract/directory"

// And 组合部门条件（单个条件直返节点；零个条件为空节点，服务端 400 invalid_filter）。
func And(children ...*directory.DepartmentFilter) *directory.DepartmentFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.DepartmentFilter{}
	}
	vals := make([]directory.DepartmentFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.DepartmentFilter{And: vals}
}

// Or 组合部门条件。
func Or(children ...*directory.DepartmentFilter) *directory.DepartmentFilter {
	c := compact(children)
	if len(c) == 1 {
		return c[0]
	}
	if len(c) == 0 {
		return &directory.DepartmentFilter{}
	}
	vals := make([]directory.DepartmentFilter, 0, len(c))
	for _, ch := range c {
		vals = append(vals, *ch)
	}
	return &directory.DepartmentFilter{Or: vals}
}

// Not 取反。
func Not(child *directory.DepartmentFilter) *directory.DepartmentFilter {
	if child == nil {
		return &directory.DepartmentFilter{}
	}
	return &directory.DepartmentFilter{Not: child}
}

func compact(children []*directory.DepartmentFilter) []*directory.DepartmentFilter {
	out := make([]*directory.DepartmentFilter, 0, len(children))
	for _, ch := range children {
		if ch == nil {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// DepartmentIDs 部门主键 in 集合。
func DepartmentIDs(ids ...string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{DepartmentID: &directory.InFilter[string]{In: ids}}
}

// ParentIDs 父部门 in 集合。
func ParentIDs(ids ...string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{ParentID: &directory.InFilter[string]{In: ids}}
}

// SubtreeOf 位于某些部门子树内。
func SubtreeOf(deptIDs ...string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{SubtreeOf: &directory.InFilter[string]{In: deptIDs}}
}

// NameEquals 名称精确匹配。
func NameEquals(value string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{Name: &directory.NameFilter{Method: directory.NameMatchExact, Value: value}}
}

// NamePrefix 名称前缀匹配。
func NamePrefix(value string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{Name: &directory.NameFilter{Method: directory.NameMatchPrefix, Value: value}}
}

// NameContains 名称包含匹配。
func NameContains(value string) *directory.DepartmentFilter {
	return &directory.DepartmentFilter{Name: &directory.NameFilter{Method: directory.NameMatchContains, Value: value}}
}
