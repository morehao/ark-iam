package directory

import (
	"context"
	"errors"

	"github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"gorm.io/gorm"
)

// 本文件是 5 个目录搜索端点的服务编排：
//  1. 递归权限校验（在 DAO 之前，目录数据 SQL 为零）；
//  2. 联系方式检索限流；
//  3. 游标解码/绑定校验；
//  4. 一次只读一致性事务内的「根搜索 + 一级展开批量读取」；
//  5. 结果组装与下一页游标签发。

// ---------------------------------------------------------------------------
// SearchMembers
// ---------------------------------------------------------------------------

func (s *directorySvc) SearchMembers(ctx context.Context, op SearchOperator, req *directory.MemberSearchReq) (*directory.MemberSearchResp, error) {
	if req == nil {
		return nil, searchBadRequest(directory.SearchErrorInvalidFilter, "missing request")
	}
	if err := collectMemberScopes(req).check(op.Scopes); err != nil {
		return nil, err
	}
	if err := s.checkContactRate(ctx, op, req); err != nil {
		return nil, err
	}
	limit, err := pageSizeOrErr(req.Page.Limit)
	if err != nil {
		return nil, err
	}
	sortField, sortDesc := memberSortOf(req)
	tenantID := dbclient.TenantIDFromContext(ctx)
	bind := searchBinding("members", tenantID, cursorSubject(op), req.Filter, req.Sort, req.Expand)

	var cur *searchCursor
	if req.Page.Cursor != "" {
		c, derr := decodeSearchCursor(s.search.CursorSecret, req.Page.Cursor)
		if derr != nil || c.Bind != bind {
			return nil, searchBadRequest(directory.SearchErrorInvalidCursor, "invalid cursor")
		}
		cur = c
	}

	cond := dao.DirectoryMemberCond{
		Filter:        req.Filter,
		AllowedAppIDs: s.search.AllowedAppIDs,
		SortField:     sortField,
		SortDesc:      sortDesc,
		Limit:         limit + 1,
	}
	if cur != nil {
		cond.CursorID = cur.ID
		cond.CursorName = cur.Name
	}

	wantDepts := containsExpand(req.Expand, directory.MemberExpandDepartments)
	wantRoles := containsExpand(req.Expand, directory.MemberExpandRoles)

	var (
		raw      []dao.DirectoryMemberRow
		deptRows []dao.DirectoryMemberDepartmentRow
		roleRows []dao.DirectoryMemberRoleRow
	)
	txErr := dbclient.IamDB(ctx).Transaction(func(tx *gorm.DB) error {
		dg := txDBGetter(tx)
		rows, e := dao.NewUserDao(dao.WithDBGetter(dg)).SearchDirectoryMembers(ctx, cond)
		if e != nil {
			return e
		}
		raw = rows
		page := rows
		if len(page) > limit {
			page = page[:limit]
		}
		if len(page) == 0 {
			return nil
		}
		ids := make([]string, 0, len(page))
		for i := range page {
			ids = append(ids, page[i].ID)
		}
		if wantDepts {
			deptRows, e = dao.NewDepartmentUserDao(dao.WithDBGetter(dg)).
				ListDirectoryMemberDepartments(ctx, ids, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(deptRows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "department expand exceeds limit")
			}
		}
		if wantRoles {
			roleRows, e = dao.NewUserRoleDao(dao.WithDBGetter(dg)).
				ListDirectoryMemberRoles(ctx, ids, s.search.AllowedAppIDs, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(roleRows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "role expand exceeds limit")
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	page := raw
	hasMore := len(raw) > limit
	if hasMore {
		page = raw[:limit]
	}

	deptByUser := map[string][]directory.MemberDepartmentSummary{}
	for i := range deptRows {
		r := deptRows[i]
		deptByUser[r.UserID] = append(deptByUser[r.UserID], directory.MemberDepartmentSummary{
			DepartmentID: r.DepartmentID,
			Name:         r.Name,
			RelationType: asDepartmentRelation(r.RelationType),
		})
	}
	roleByUser := map[string][]directory.RoleSummary{}
	for i := range roleRows {
		r := roleRows[i]
		roleByUser[r.UserID] = append(roleByUser[r.UserID], directory.RoleSummary{
			RoleID: r.RoleID, AppID: r.AppID, Code: r.Code, Name: r.Name,
		})
	}

	resp := &directory.MemberSearchResp{List: make([]directory.MemberSummary, 0, len(page))}
	for i := range page {
		ms := memberSummaryOfRow(page[i])
		if wantDepts {
			arr := deptByUser[page[i].ID]
			if arr == nil {
				arr = []directory.MemberDepartmentSummary{}
			}
			ms.Departments = &arr
		}
		if wantRoles {
			arr := roleByUser[page[i].ID]
			if arr == nil {
				arr = []directory.RoleSummary{}
			}
			ms.Roles = &arr
		}
		resp.List = append(resp.List, ms)
	}
	resp.Page.HasMore = hasMore
	if hasMore && len(page) > 0 {
		last := page[len(page)-1]
		name := ""
		if sortField == directory.MemberSortFieldName {
			name = last.Name
		}
		next, e := newNextCursor(s.search.CursorSecret, bind, last.ID, name)
		if e != nil {
			return nil, e
		}
		resp.Page.NextCursor = next
	}
	return resp, nil
}

// memberSortOf 从 Sort 取成员排序字段与方向（缺省/未给 id 升序）。
func memberSortOf(req *directory.MemberSearchReq) (directory.MemberSortField, bool) {
	for _, sp := range req.Sort {
		switch sp.Field {
		case string(directory.MemberSortFieldName):
			return directory.MemberSortFieldName, sp.Direction == directory.SortDirectionDesc
		case string(directory.MemberSortFieldID):
			return directory.MemberSortFieldID, sp.Direction == directory.SortDirectionDesc
		}
	}
	return directory.MemberSortFieldID, false
}

func txDBGetter(tx *gorm.DB) func(context.Context) *gorm.DB {
	return func(c context.Context) *gorm.DB { return tx.WithContext(c) }
}

// ---------------------------------------------------------------------------
// SearchDepartments
// ---------------------------------------------------------------------------

func (s *directorySvc) SearchDepartments(ctx context.Context, op SearchOperator, req *directory.DepartmentSearchReq) (*directory.DepartmentSearchResp, error) {
	if req == nil {
		return nil, searchBadRequest(directory.SearchErrorInvalidFilter, "missing request")
	}
	if err := collectDepartmentScopes(req).check(op.Scopes); err != nil {
		return nil, err
	}
	limit, err := pageSizeOrErr(req.Page.Limit)
	if err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	bind := searchBinding("departments", tenantID, cursorSubject(op), req.Filter, req.Sort, req.Expand)

	var cur *searchCursor
	if req.Page.Cursor != "" {
		c, derr := decodeSearchCursor(s.search.CursorSecret, req.Page.Cursor)
		if derr != nil || c.Bind != bind {
			return nil, searchBadRequest(directory.SearchErrorInvalidCursor, "invalid cursor")
		}
		cur = c
	}
	cond := dao.DirectoryDepartmentCond{Filter: req.Filter, Limit: limit + 1}
	if cur != nil {
		cond.CursorID = cur.ID
	}

	wantParent := containsExpand(req.Expand, directory.DepartmentExpandParent)

	var (
		raw      []dao.DirectoryDepartmentRow
		parentOK map[string]dao.DirectoryDepartmentRow
	)
	txErr := dbclient.IamDB(ctx).Transaction(func(tx *gorm.DB) error {
		dg := txDBGetter(tx)
		rows, e := dao.NewDepartmentDao(dao.WithDBGetter(dg)).SearchDirectoryDepartments(ctx, cond)
		if e != nil {
			return e
		}
		raw = rows
		page := rows
		if len(page) > limit {
			page = page[:limit]
		}
		if !wantParent || len(page) == 0 {
			return nil
		}
		ids := make([]string, 0, len(page))
		for i := range page {
			ids = append(ids, page[i].ParentID)
		}
		prows, e := dao.NewDepartmentDao(dao.WithDBGetter(dg)).ListDirectoryDepartmentsByIDs(ctx, ids, directory.MaxExpandRowsPerPage+1)
		if e != nil {
			return e
		}
		if len(prows) > directory.MaxExpandRowsPerPage {
			return searchBadRequest(directory.SearchErrorExpandLimit, "parent expand exceeds limit")
		}
		parentOK = make(map[string]dao.DirectoryDepartmentRow, len(prows))
		for i := range prows {
			parentOK[prows[i].ID] = prows[i]
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	page := raw
	hasMore := len(raw) > limit
	if hasMore {
		page = raw[:limit]
	}
	resp := &directory.DepartmentSearchResp{List: make([]directory.DepartmentSummary, 0, len(page))}
	for i := range page {
		ds := directory.DepartmentSummary{DepartmentID: page[i].ID, ParentID: page[i].ParentID, Name: page[i].Name}
		if wantParent && page[i].ParentID != "" {
			if p, ok := parentOK[page[i].ParentID]; ok {
				ds.Parent = &directory.DepartmentSummary{DepartmentID: p.ID, Name: p.Name}
			}
		}
		resp.List = append(resp.List, ds)
	}
	resp.Page.HasMore = hasMore
	if hasMore && len(page) > 0 {
		next, e := newNextCursor(s.search.CursorSecret, bind, page[len(page)-1].ID, "")
		if e != nil {
			return nil, e
		}
		resp.Page.NextCursor = next
	}
	return resp, nil
}

// ---------------------------------------------------------------------------
// SearchRoles
// ---------------------------------------------------------------------------

func (s *directorySvc) SearchRoles(ctx context.Context, op SearchOperator, req *directory.RoleSearchReq) (*directory.RoleSearchResp, error) {
	if req == nil {
		return nil, searchBadRequest(directory.SearchErrorInvalidFilter, "missing request")
	}
	if err := collectRoleScopes(req).check(op.Scopes); err != nil {
		return nil, err
	}
	if err := validateRoleCodeBinding(req.Filter); err != nil {
		return nil, err
	}
	limit, err := pageSizeOrErr(req.Page.Limit)
	if err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	bind := searchBinding("roles", tenantID, cursorSubject(op), req.Filter, req.Sort, nil)

	var cur *searchCursor
	if req.Page.Cursor != "" {
		c, derr := decodeSearchCursor(s.search.CursorSecret, req.Page.Cursor)
		if derr != nil || c.Bind != bind {
			return nil, searchBadRequest(directory.SearchErrorInvalidCursor, "invalid cursor")
		}
		cur = c
	}
	cond := dao.DirectoryRoleCond{Filter: req.Filter, AllowedAppIDs: s.search.AllowedAppIDs, Limit: limit + 1}
	if cur != nil {
		cond.CursorID = cur.ID
	}
	rows, err := dao.NewRoleDao().SearchDirectoryRoles(ctx, cond)
	if err != nil {
		return nil, err
	}
	hasMore := len(rows) > limit
	page := rows
	if hasMore {
		page = rows[:limit]
	}
	resp := &directory.RoleSearchResp{List: make([]directory.RoleSummary, 0, len(page))}
	for i := range page {
		resp.List = append(resp.List, directory.RoleSummary{RoleID: page[i].ID, AppID: page[i].AppID, Code: page[i].Code, Name: page[i].Name})
	}
	resp.Page.HasMore = hasMore
	if hasMore && len(page) > 0 {
		next, e := newNextCursor(s.search.CursorSecret, bind, page[len(page)-1].ID, "")
		if e != nil {
			return nil, e
		}
		resp.Page.NextCursor = next
	}
	return resp, nil
}

// validateRoleCodeBinding 落实「code 必须绑定 appID」：使用 code 叶子的查询必须同时有 appID 叶子。
func validateRoleCodeBinding(f *directory.RoleFilter) error {
	hasCode, hasApp := roleFilterHasCode(f), roleFilterHasAppID(f)
	if hasCode && !hasApp {
		return searchBadRequest(directory.SearchErrorInvalidFilter, "code filter requires appID filter")
	}
	return nil
}

func roleFilterHasCode(f *directory.RoleFilter) bool {
	if f == nil {
		return false
	}
	if f.Code != nil {
		return true
	}
	for i := range f.And {
		if roleFilterHasCode(&f.And[i]) {
			return true
		}
	}
	for i := range f.Or {
		if roleFilterHasCode(&f.Or[i]) {
			return true
		}
	}
	return roleFilterHasCode(f.Not)
}

func roleFilterHasAppID(f *directory.RoleFilter) bool {
	if f == nil {
		return false
	}
	if f.AppID != nil {
		return true
	}
	for i := range f.And {
		if roleFilterHasAppID(&f.And[i]) {
			return true
		}
	}
	for i := range f.Or {
		if roleFilterHasAppID(&f.Or[i]) {
			return true
		}
	}
	return roleFilterHasAppID(f.Not)
}

// ---------------------------------------------------------------------------
// SearchDepartmentMemberships
// ---------------------------------------------------------------------------

func (s *directorySvc) SearchDepartmentMemberships(ctx context.Context, op SearchOperator, req *directory.DepartmentMembershipSearchReq) (*directory.DepartmentMembershipSearchResp, error) {
	if req == nil {
		return nil, searchBadRequest(directory.SearchErrorInvalidFilter, "missing request")
	}
	if err := collectDepartmentMembershipScopes(req).check(op.Scopes); err != nil {
		return nil, err
	}
	limit, err := pageSizeOrErr(req.Page.Limit)
	if err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	bind := searchBinding("department-memberships", tenantID, cursorSubject(op), req.Filter, req.Sort, req.Expand)

	var cur *searchCursor
	if req.Page.Cursor != "" {
		c, derr := decodeSearchCursor(s.search.CursorSecret, req.Page.Cursor)
		if derr != nil || c.Bind != bind {
			return nil, searchBadRequest(directory.SearchErrorInvalidCursor, "invalid cursor")
		}
		cur = c
	}
	cond := dao.DirectoryMembershipCond{Filter: req.Filter, Limit: limit + 1}
	if cur != nil {
		cond.CursorID = cur.ID
	}

	wantMember := containsExpand(req.Expand, directory.DepartmentMembershipExpandMember)
	wantDept := containsExpand(req.Expand, directory.DepartmentMembershipExpandDepartment)

	var (
		raw     []dao.DirectoryMembershipRow
		members map[string]dao.DirectoryMemberRow
		depts   map[string]dao.DirectoryDepartmentRow
	)
	txErr := dbclient.IamDB(ctx).Transaction(func(tx *gorm.DB) error {
		dg := txDBGetter(tx)
		rows, e := dao.NewDepartmentUserDao(dao.WithDBGetter(dg)).SearchDirectoryDepartmentMemberships(ctx, cond)
		if e != nil {
			return e
		}
		raw = rows
		page := rows
		if len(page) > limit {
			page = page[:limit]
		}
		if len(page) == 0 {
			return nil
		}
		if wantMember {
			ids := make([]string, 0, len(page))
			for i := range page {
				ids = append(ids, page[i].UserID)
			}
			mrows, e := dao.NewUserDao(dao.WithDBGetter(dg)).ListDirectoryMembersByIDs(ctx, ids, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(mrows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "member expand exceeds limit")
			}
			members = make(map[string]dao.DirectoryMemberRow, len(mrows))
			for i := range mrows {
				members[mrows[i].ID] = mrows[i]
			}
		}
		if wantDept {
			ids := make([]string, 0, len(page))
			for i := range page {
				ids = append(ids, page[i].DepartmentID)
			}
			drows, e := dao.NewDepartmentDao(dao.WithDBGetter(dg)).ListDirectoryDepartmentsByIDs(ctx, ids, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(drows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "department expand exceeds limit")
			}
			depts = make(map[string]dao.DirectoryDepartmentRow, len(drows))
			for i := range drows {
				depts[drows[i].ID] = drows[i]
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	page := raw
	hasMore := len(raw) > limit
	if hasMore {
		page = raw[:limit]
	}
	resp := &directory.DepartmentMembershipSearchResp{List: make([]directory.DepartmentMembershipSummary, 0, len(page))}
	for i := range page {
		row := page[i]
		sm := directory.DepartmentMembershipSummary{
			UserID: row.UserID, DepartmentID: row.DepartmentID, RelationType: asDepartmentRelation(row.RelationType),
		}
		if wantMember {
			if m, ok := members[row.UserID]; ok {
				sm.Member = memberSummaryFromRow(m)
			}
		}
		if wantDept {
			if d, ok := depts[row.DepartmentID]; ok {
				sm.Department = departmentSummaryFromRow(d)
			}
		}
		resp.List = append(resp.List, sm)
	}
	resp.Page.HasMore = hasMore
	if hasMore && len(page) > 0 {
		next, e := newNextCursor(s.search.CursorSecret, bind, page[len(page)-1].BindingID, "")
		if e != nil {
			return nil, e
		}
		resp.Page.NextCursor = next
	}
	return resp, nil
}

// ---------------------------------------------------------------------------
// SearchRoleAssignments
// ---------------------------------------------------------------------------

func (s *directorySvc) SearchRoleAssignments(ctx context.Context, op SearchOperator, req *directory.RoleAssignmentSearchReq) (*directory.RoleAssignmentSearchResp, error) {
	if req == nil {
		return nil, searchBadRequest(directory.SearchErrorInvalidFilter, "missing request")
	}
	if err := collectRoleAssignmentScopes(req).check(op.Scopes); err != nil {
		return nil, err
	}
	limit, err := pageSizeOrErr(req.Page.Limit)
	if err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	bind := searchBinding("role-assignments", tenantID, cursorSubject(op), req.Filter, req.Sort, req.Expand)

	var cur *searchCursor
	if req.Page.Cursor != "" {
		c, derr := decodeSearchCursor(s.search.CursorSecret, req.Page.Cursor)
		if derr != nil || c.Bind != bind {
			return nil, searchBadRequest(directory.SearchErrorInvalidCursor, "invalid cursor")
		}
		cur = c
	}
	cond := dao.DirectoryRoleAssignmentCond{
		Filter: req.Filter, AllowedAppIDs: s.search.AllowedAppIDs, Limit: limit + 1,
	}
	if cur != nil {
		cond.CursorID = cur.ID
	}

	wantMember := containsExpand(req.Expand, directory.RoleAssignmentExpandMember)
	wantRole := containsExpand(req.Expand, directory.RoleAssignmentExpandRole)

	var (
		raw     []dao.DirectoryRoleAssignmentRow
		members map[string]dao.DirectoryMemberRow
		roles   map[string]dao.DirectoryRoleRow
	)
	txErr := dbclient.IamDB(ctx).Transaction(func(tx *gorm.DB) error {
		dg := txDBGetter(tx)
		rows, e := dao.NewUserRoleDao(dao.WithDBGetter(dg)).SearchDirectoryRoleAssignments(ctx, cond)
		if e != nil {
			return e
		}
		raw = rows
		page := rows
		if len(page) > limit {
			page = page[:limit]
		}
		if len(page) == 0 {
			return nil
		}
		if wantMember {
			ids := make([]string, 0, len(page))
			for i := range page {
				ids = append(ids, page[i].UserID)
			}
			mrows, e := dao.NewUserDao(dao.WithDBGetter(dg)).ListDirectoryMembersByIDs(ctx, ids, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(mrows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "member expand exceeds limit")
			}
			members = make(map[string]dao.DirectoryMemberRow, len(mrows))
			for i := range mrows {
				members[mrows[i].ID] = mrows[i]
			}
		}
		if wantRole {
			ids := make([]string, 0, len(page))
			for i := range page {
				ids = append(ids, page[i].RoleID)
			}
			rrows, e := dao.NewRoleDao(dao.WithDBGetter(dg)).ListDirectoryRolesByIDs(ctx, ids, s.search.AllowedAppIDs, directory.MaxExpandRowsPerPage+1)
			if e != nil {
				return e
			}
			if len(rrows) > directory.MaxExpandRowsPerPage {
				return searchBadRequest(directory.SearchErrorExpandLimit, "role expand exceeds limit")
			}
			roles = make(map[string]dao.DirectoryRoleRow, len(rrows))
			for i := range rrows {
				roles[rrows[i].ID] = rrows[i]
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	page := raw
	hasMore := len(raw) > limit
	if hasMore {
		page = raw[:limit]
	}
	resp := &directory.RoleAssignmentSearchResp{List: make([]directory.RoleAssignmentSummary, 0, len(page))}
	for i := range page {
		row := page[i]
		sm := directory.RoleAssignmentSummary{UserID: row.UserID, RoleID: row.RoleID}
		if wantMember {
			if m, ok := members[row.UserID]; ok {
				sm.Member = memberSummaryFromRow(m)
			}
		}
		if wantRole {
			if r, ok := roles[row.RoleID]; ok {
				sm.Role = roleSummaryFromRow(r)
			}
		}
		resp.List = append(resp.List, sm)
	}
	resp.Page.HasMore = hasMore
	if hasMore && len(page) > 0 {
		next, e := newNextCursor(s.search.CursorSecret, bind, page[len(page)-1].BindingID, "")
		if e != nil {
			return nil, e
		}
		resp.Page.NextCursor = next
	}
	return resp, nil
}

// mapServiceError 把 dao/未知错误保留原样（controller 会映射 503）。
func mapServiceError(err error) error {
	var se *SearchError
	if errors.As(err, &se) {
		return se
	}
	return err
}
