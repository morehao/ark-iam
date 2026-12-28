package dao

import (
	"context"
	"fmt"
	"strings"

	contractdirectory "github.com/morehao/ark-iam/contract/directory"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 本文件是目录在线搜索的条件编译层：把 contract/directory 的强类型过滤树编译为
// gorm clause.Expression，全部 SQL 片段只在 DAO 内构建与消费（设计 §5.2）。
//
// 三条硬约束：
//  1. 强制约束（租户、软删、可见范围）与调用方条件分处不同层级：调用方 OR 永远被括起来，
//     不能对带强制约束的根查询直接链式 Or；
//  2. 所有子查询里出现的租户表都显式带 tenant_id 与 deleted_at（不假设插件覆盖手写 JOIN）；
//  3. 空授权集合（allowedAppIDs 为空）必须匹配零行，绝不能用「空列表=不过滤」表达。
//
// 可见性：
//   - 成员根：iam_user 租户内未删行（挂起成员照常可见）；
//   - 部门：iam_department status=enable 且未删（停用部门不参与匹配/展开）；
//   - 角色：iam_role 未删且 app_id 属于服务端授权应用集合。

// DirectoryVisibleScopeVersion 是目录查询可见范围版本（参与游标绑定，也为将来可见性
// 规则变化留出版本位）。
const DirectoryVisibleScopeVersion = "v1"

// directoryFilterCompiler 持有一次目录查询的编译上下文。
type directoryFilterCompiler struct {
	db            *gorm.DB
	ctx           context.Context
	tenantID      string
	allowedAppIDs []string
}

func newDirectoryFilterCompiler(ctx context.Context, db *gorm.DB, tenantID string, allowedAppIDs []string) *directoryFilterCompiler {
	return &directoryFilterCompiler{db: db, ctx: ctx, tenantID: tenantID, allowedAppIDs: allowedAppIDs}
}

// freshDB 返回一个不带任何既有 Statement 的 DB（避免与主查询的 Statement 相互污染）。
func (c *directoryFilterCompiler) freshDB() *gorm.DB {
	return c.db.Session(&gorm.Session{NewDB: true}).WithContext(c.ctx)
}

func (c *directoryFilterCompiler) q(col string) string {
	return quoteIdent(c.db, col)
}

// qc 引用「表.列」。
func (c *directoryFilterCompiler) qc(table, column string) string {
	return quoteIdent(c.db, table) + "." + quoteIdent(c.db, column)
}

func (c *directoryFilterCompiler) isSQLite() bool {
	return c.db != nil && c.db.Dialector != nil && c.db.Dialector.Name() == "sqlite"
}

// falseExpr 返回恒假条件（空授权/根不存在，禁止移除条件）。
func falseExpr() clause.Expression {
	return clause.Expr{SQL: "1 = 0"}
}

// ---------------------------------------------------------------------------
// sqlBuilder：简单累计 SQL 片段与绑定变量（按出现顺序）
// ---------------------------------------------------------------------------

type directorySQLBuilder struct {
	b    strings.Builder
	vars []any
}

func (s *directorySQLBuilder) w(str string) { s.b.WriteString(str) }

func (s *directorySQLBuilder) v(val any) {
	s.b.WriteString("?")
	s.vars = append(s.vars, val)
}

func (s *directorySQLBuilder) expr() clause.Expression {
	return clause.Expr{SQL: s.b.String(), Vars: s.vars}
}

// ---------------------------------------------------------------------------
// 部门子树路径（dept_path 前缀）
// ---------------------------------------------------------------------------

// departmentPathPredicate 返回「dept_path 属于给定启用水子树」的 SQL 片段与绑定变量。
//
// 输入是子树根部门 ID；DAO 内按当前租户可见（enable + 未删）根节点取 dept_path，
// 匹配路径相等或完整路径加斜杠前缀。根不存在（或停用）时该根无命中；
// 全部根都不存在时返回恒假条件（禁止移除条件）。不向 Service 暴露/接收通配符。
//
// 返回 sql 片段内含 ? 占位符，变量按顺序追加到 vars。
func (c *directoryFilterCompiler) departmentPathPredicate(deptPathCol string, rootIDs []string) (string, []any, error) {
	if len(rootIDs) == 0 {
		return "1 = 0", nil, nil
	}
	var roots model.DepartmentEntityList
	err := c.freshDB().Model(&model.DepartmentEntity{}).
		Where("id IN ? AND status = ?", toAnySlice(rootIDs), model.DeptNodeStatusEnable).
		Find(&roots).Error
	if err != nil {
		return "", nil, err
	}
	if len(roots) == 0 {
		return "1 = 0", nil, nil
	}
	col := deptPathCol
	parts := make([]string, 0, len(roots)*2)
	var vars []any
	for i := range roots {
		p := roots[i].DeptPath
		if p == "" {
			continue
		}
		if c.isSQLite() {
			parts = append(parts, col+" GLOB ?")
			vars = append(vars, globEscape(p)+"*")
		} else {
			parts = append(parts, col+" LIKE ? ESCAPE '\\'")
			vars = append(vars, escapeLike(p)+"/%")
		}
		parts = append(parts, col+" = ?")
		vars = append(vars, p)
	}
	if len(parts) == 0 {
		return "1 = 0", nil, nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", vars, nil
}

// ---------------------------------------------------------------------------
// name 字面匹配（区分大小写 + 通配符转义）
// ---------------------------------------------------------------------------

// nameMatchExpr 编译 name 谓词。
//
//   - exact: 等值，天然字面 + 区分大小写；
//   - prefix / contains: 用「区分大小写的子串比较」跨方言实现：
//     sqlite 用 GLOB（默认区分大小写），Postgres 用 LIKE + ESCAPE '\'（默认区分大小写）。
//
// 不依赖数据库默认的 LIKE 大小写行为（SQLite 的 LIKE 对 ASCII 大小写不敏感）。
func (c *directoryFilterCompiler) nameMatchExpr(column clause.Column, f *contractdirectory.NameFilter) (clause.Expression, error) {
	if f == nil {
		return falseExpr(), nil
	}
	switch f.Method {
	case contractdirectory.NameMatchExact:
		return clause.Eq{Column: column, Value: f.Value}, nil
	case contractdirectory.NameMatchPrefix:
		if c.isSQLite() {
			return clause.Expr{SQL: c.colToSQL(column) + " GLOB ?", Vars: []any{globEscape(f.Value) + "*"}}, nil
		}
		return clause.Expr{SQL: c.colToSQL(column) + ` LIKE ? ESCAPE '\'`, Vars: []any{escapeLike(f.Value) + "%"}}, nil
	case contractdirectory.NameMatchContains:
		if c.isSQLite() {
			return clause.Expr{SQL: c.colToSQL(column) + " GLOB ?", Vars: []any{"*" + globEscape(f.Value) + "*"}}, nil
		}
		return clause.Expr{SQL: c.colToSQL(column) + ` LIKE ? ESCAPE '\'`, Vars: []any{"%" + escapeLike(f.Value) + "%"}}, nil
	default:
		return nil, fmt.Errorf("directory: unknown name match method %q", f.Method)
	}
}

// colToSQL 把 clause.Column 渲染成按方言引用的 SQL 片段（仅用于自建 clause.Expr）。
func (c *directoryFilterCompiler) colToSQL(col clause.Column) string {
	if col.Table == "" {
		return quoteIdent(c.db, col.Name)
	}
	return quoteIdent(c.db, col.Table) + "." + quoteIdent(c.db, col.Name)
}

// escapeLike 转义 LIKE 通配符（配合 ESCAPE '\'）。
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// globEscape 把 GLOB 的通配元字符包进字符类使其字面化（SQLite GLOB 大小写敏感）。
func globEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '*', '?', '[':
			b.WriteString("[" + string(r) + "]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// contract 枚举 → 内部存储枚举（边界显式 switch 映射）
// ---------------------------------------------------------------------------

func memberStatusParams(in []contractdirectory.MemberStatus) ([]any, error) {
	out := make([]any, 0, len(in))
	for _, s := range in {
		switch s {
		case contractdirectory.MemberStatusActive:
			out = append(out, model.UserStatusActive)
		case contractdirectory.MemberStatusSuspended:
			out = append(out, model.UserStatusSuspended)
		default:
			return nil, fmt.Errorf("directory: unknown member status %q", s)
		}
	}
	return out, nil
}

func memberUserTypeParams(in []contractdirectory.MemberUserType) ([]any, error) {
	out := make([]any, 0, len(in))
	for _, s := range in {
		switch s {
		case contractdirectory.MemberUserTypeMember:
			out = append(out, model.UserTypeMember)
		case contractdirectory.MemberUserTypeMachine:
			out = append(out, model.UserTypeMachine)
		default:
			return nil, fmt.Errorf("directory: unknown member user type %q", s)
		}
	}
	return out, nil
}

func departmentRelationParams(in []contractdirectory.DepartmentRelationType) ([]any, error) {
	out := make([]any, 0, len(in))
	for _, s := range in {
		switch s {
		case contractdirectory.DepartmentRelationPrimary:
			out = append(out, model.DeptUserRelationPrimary)
		case contractdirectory.DepartmentRelationSecondary:
			out = append(out, model.DeptUserRelationSecondary)
		case contractdirectory.DepartmentRelationLeader:
			out = append(out, model.DeptUserRelationLeader)
		default:
			return nil, fmt.Errorf("directory: unknown department relation %q", s)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// 成员搜索：过滤树编译
// ---------------------------------------------------------------------------

func (c *directoryFilterCompiler) compileMemberFilter(f *contractdirectory.MemberFilter) (clause.Expression, error) {
	if f == nil {
		return nil, nil
	}
	if len(f.And) > 0 {
		exprs := make([]clause.Expression, 0, len(f.And))
		for i := range f.And {
			e, err := c.compileMemberFilter(&f.And[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.And(exprs...), nil
	}
	if len(f.Or) > 0 {
		exprs := make([]clause.Expression, 0, len(f.Or))
		for i := range f.Or {
			e, err := c.compileMemberFilter(&f.Or[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.Or(exprs...), nil
	}
	if f.Not != nil {
		e, err := c.compileMemberFilter(f.Not)
		if err != nil {
			return nil, err
		}
		return clause.Not(e), nil
	}
	switch {
	case f.UserID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameUser, Name: "id"}, Values: toAnySlice(f.UserID.In)}, nil
	case f.Name != nil:
		return c.nameMatchExpr(clause.Column{Table: model.TableNameUser, Name: "name"}, f.Name)
	case f.Status != nil:
		vals, err := memberStatusParams(f.Status.In)
		if err != nil {
			return nil, err
		}
		return clause.IN{Column: clause.Column{Table: model.TableNameUser, Name: "status"}, Values: vals}, nil
	case f.UserType != nil:
		vals, err := memberUserTypeParams(f.UserType.In)
		if err != nil {
			return nil, err
		}
		return clause.IN{Column: clause.Column{Table: model.TableNameUser, Name: "user_type"}, Values: vals}, nil
	case f.Email != nil:
		return c.memberContactExists("primary_email", f.Email.Eq), nil
	case f.Phone != nil:
		return c.memberContactExists("primary_phone", f.Phone.Eq), nil
	case f.Department != nil:
		return c.memberDepartmentExists(f.Department)
	case f.Role != nil:
		return c.memberRoleExists(f.Role)
	default:
		return nil, fmt.Errorf("directory: empty member filter node")
	}
}

// memberContactExists 编译 email/phone 叶子：关联未删 Person 的参数化 EXISTS。
//
// 机器账号（person_id 为空串）与未登记该字段的成员均不匹配；仅在正向叶子内生效，
// 不在根查询全局 JOIN（否则 OR 的另一分支或 NOT 会丢行）。
func (c *directoryFilterCompiler) memberContactExists(column, value string) clause.Expression {
	s := &directorySQLBuilder{}
	s.w("EXISTS (SELECT 1 FROM " + quoteIdent(c.db, model.TableNamePerson) + " p WHERE p." + c.q("id") + " = " + c.qc(model.TableNameUser, "person_id"))
	s.w(" AND p." + c.q("deleted_at") + " IS NULL")
	s.w(" AND p." + c.q(column) + " = ")
	s.v(value)
	s.w(")")
	return s.expr()
}

// memberDepartmentExists 编译 department 叶子：同一关联行满足全部条件。
func (c *directoryFilterCompiler) memberDepartmentExists(f *contractdirectory.MemberDepartmentFilter) (clause.Expression, error) {
	if len(f.DepartmentIDs) == 0 {
		return falseExpr(), nil
	}
	s := &directorySQLBuilder{}
	s.w("EXISTS (SELECT 1 FROM " + quoteIdent(c.db, model.TableNameDepartmentUser) + " du JOIN " + quoteIdent(c.db, model.TableNameDepartment) + " d")
	s.w(" ON d." + c.q("id") + " = du." + c.q("department_id") + " AND d." + c.q("tenant_id") + " = du." + c.q("tenant_id") + " AND d." + c.q("deleted_at") + " IS NULL")
	s.w(" WHERE du." + c.q("tenant_id") + " = ")
	s.v(c.tenantID)
	s.w(" AND du." + c.q("user_id") + " = " + c.qc(model.TableNameUser, "id") + " AND du." + c.q("deleted_at") + " IS NULL")
	s.w(" AND d." + c.q("status") + " = ")
	s.v(model.DeptNodeStatusEnable)

	switch f.Scope {
	case "", contractdirectory.DepartmentScopeDirect:
		s.w(" AND du." + c.q("department_id") + " IN ")
		s.v(toAnySlice(f.DepartmentIDs))
	case contractdirectory.DepartmentScopeSubtree:
		pred, vars, err := c.departmentPathPredicate("d."+c.q("dept_path"), f.DepartmentIDs)
		if err != nil {
			return nil, err
		}
		s.w(" AND " + pred)
		s.vars = append(s.vars, vars...)
	default:
		return nil, fmt.Errorf("directory: unknown department scope %q", f.Scope)
	}
	if len(f.RelationTypes) > 0 {
		vals, err := departmentRelationParams(f.RelationTypes)
		if err != nil {
			return nil, err
		}
		s.w(" AND du." + c.q("relation_type") + " IN ")
		s.v(vals)
	}
	s.w(")")
	return s.expr(), nil
}

// memberRoleExists 编译 role 叶子：角色绑定 EXISTS + 应用授权范围（同一子查询内校验）。
func (c *directoryFilterCompiler) memberRoleExists(f *contractdirectory.MemberRoleFilter) (clause.Expression, error) {
	if len(c.allowedAppIDs) == 0 {
		// 空授权集合 → 匹配零行（不能用空列表代表全部）。
		return falseExpr(), nil
	}
	s := &directorySQLBuilder{}
	s.w("EXISTS (SELECT 1 FROM " + quoteIdent(c.db, model.TableNameUserRole) + " ur JOIN " + quoteIdent(c.db, model.TableNameRole) + " r")
	s.w(" ON r." + c.q("id") + " = ur." + c.q("role_id") + " AND r." + c.q("tenant_id") + " = ur." + c.q("tenant_id") + " AND r." + c.q("deleted_at") + " IS NULL")
	s.w(" WHERE ur." + c.q("tenant_id") + " = ")
	s.v(c.tenantID)
	s.w(" AND ur." + c.q("user_id") + " = " + c.qc(model.TableNameUser, "id") + " AND ur." + c.q("deleted_at") + " IS NULL")
	// 授权应用集合（角色可见范围）始终在用户条件树之外强制。
	s.w(" AND r." + c.q("app_id") + " IN ")
	s.v(toAnySlice(c.allowedAppIDs))

	if len(f.RoleIDs) > 0 {
		s.w(" AND ur." + c.q("role_id") + " IN ")
		s.v(toAnySlice(f.RoleIDs))
	} else {
		s.w(" AND r." + c.q("app_id") + " = ")
		s.v(f.AppID)
		if len(f.Codes) > 0 {
			s.w(" AND r." + c.q("code") + " IN ")
			s.v(toAnySlice(f.Codes))
		}
	}
	s.w(")")
	return s.expr(), nil
}

// ---------------------------------------------------------------------------
// 部门搜索：过滤树编译
// ---------------------------------------------------------------------------

func (c *directoryFilterCompiler) compileDepartmentFilter(f *contractdirectory.DepartmentFilter) (clause.Expression, error) {
	if f == nil {
		return nil, nil
	}
	if len(f.And) > 0 {
		exprs := make([]clause.Expression, 0, len(f.And))
		for i := range f.And {
			e, err := c.compileDepartmentFilter(&f.And[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.And(exprs...), nil
	}
	if len(f.Or) > 0 {
		exprs := make([]clause.Expression, 0, len(f.Or))
		for i := range f.Or {
			e, err := c.compileDepartmentFilter(&f.Or[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.Or(exprs...), nil
	}
	if f.Not != nil {
		e, err := c.compileDepartmentFilter(f.Not)
		if err != nil {
			return nil, err
		}
		return clause.Not(e), nil
	}
	switch {
	case f.DepartmentID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameDepartment, Name: "id"}, Values: toAnySlice(f.DepartmentID.In)}, nil
	case f.ParentID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameDepartment, Name: "parent_id"}, Values: toAnySlice(f.ParentID.In)}, nil
	case f.Name != nil:
		return c.nameMatchExpr(clause.Column{Table: model.TableNameDepartment, Name: "name"}, f.Name)
	case f.SubtreeOf != nil:
		pred, vars, err := c.departmentPathPredicate(c.qc(model.TableNameDepartment, "dept_path"), f.SubtreeOf.In)
		if err != nil {
			return nil, err
		}
		return clause.Expr{SQL: pred, Vars: vars}, nil
	default:
		return nil, fmt.Errorf("directory: empty department filter node")
	}
}

// ---------------------------------------------------------------------------
// 角色搜索：过滤树编译
// ---------------------------------------------------------------------------

func (c *directoryFilterCompiler) compileRoleFilter(f *contractdirectory.RoleFilter) (clause.Expression, error) {
	if f == nil {
		return nil, nil
	}
	if len(f.And) > 0 {
		exprs := make([]clause.Expression, 0, len(f.And))
		for i := range f.And {
			e, err := c.compileRoleFilter(&f.And[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.And(exprs...), nil
	}
	if len(f.Or) > 0 {
		exprs := make([]clause.Expression, 0, len(f.Or))
		for i := range f.Or {
			e, err := c.compileRoleFilter(&f.Or[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.Or(exprs...), nil
	}
	if f.Not != nil {
		e, err := c.compileRoleFilter(f.Not)
		if err != nil {
			return nil, err
		}
		return clause.Not(e), nil
	}
	switch {
	case f.RoleID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameRole, Name: "id"}, Values: toAnySlice(f.RoleID.In)}, nil
	case f.AppID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameRole, Name: "app_id"}, Values: toAnySlice(f.AppID.In)}, nil
	case f.Code != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameRole, Name: "code"}, Values: toAnySlice(f.Code.In)}, nil
	case f.Name != nil:
		return c.nameMatchExpr(clause.Column{Table: model.TableNameRole, Name: "name"}, f.Name)
	default:
		return nil, fmt.Errorf("directory: empty role filter node")
	}
}

// ---------------------------------------------------------------------------
// 部门关系搜索：过滤树编译（根为 iam_department_user du）
// ---------------------------------------------------------------------------

func (c *directoryFilterCompiler) compileDepartmentMembershipFilter(f *contractdirectory.DepartmentMembershipFilterNode) (clause.Expression, error) {
	if f == nil {
		return nil, nil
	}
	if len(f.And) > 0 {
		exprs := make([]clause.Expression, 0, len(f.And))
		for i := range f.And {
			e, err := c.compileDepartmentMembershipFilter(&f.And[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.And(exprs...), nil
	}
	if len(f.Or) > 0 {
		exprs := make([]clause.Expression, 0, len(f.Or))
		for i := range f.Or {
			e, err := c.compileDepartmentMembershipFilter(&f.Or[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.Or(exprs...), nil
	}
	if f.Not != nil {
		e, err := c.compileDepartmentMembershipFilter(f.Not)
		if err != nil {
			return nil, err
		}
		return clause.Not(e), nil
	}
	switch {
	case f.UserID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameDepartmentUser, Name: "user_id"}, Values: toAnySlice(f.UserID.In)}, nil
	case f.DepartmentID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameDepartmentUser, Name: "department_id"}, Values: toAnySlice(f.DepartmentID.In)}, nil
	case f.SubtreeOf != nil:
		pred, vars, err := c.departmentPathPredicate(c.qc(model.TableNameDepartment, "dept_path"), f.SubtreeOf.In)
		if err != nil {
			return nil, err
		}
		return clause.Expr{SQL: pred, Vars: vars}, nil
	case f.RelationType != nil:
		vals, err := departmentRelationParams(f.RelationType.In)
		if err != nil {
			return nil, err
		}
		return clause.IN{Column: clause.Column{Table: model.TableNameDepartmentUser, Name: "relation_type"}, Values: vals}, nil
	default:
		return nil, fmt.Errorf("directory: empty department-membership filter node")
	}
}

// ---------------------------------------------------------------------------
// 角色绑定搜索：过滤树编译（根为 iam_user_role ur）
// ---------------------------------------------------------------------------

func (c *directoryFilterCompiler) compileRoleAssignmentFilter(f *contractdirectory.RoleAssignmentFilterNode) (clause.Expression, error) {
	if f == nil {
		return nil, nil
	}
	if len(f.And) > 0 {
		exprs := make([]clause.Expression, 0, len(f.And))
		for i := range f.And {
			e, err := c.compileRoleAssignmentFilter(&f.And[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.And(exprs...), nil
	}
	if len(f.Or) > 0 {
		exprs := make([]clause.Expression, 0, len(f.Or))
		for i := range f.Or {
			e, err := c.compileRoleAssignmentFilter(&f.Or[i])
			if err != nil {
				return nil, err
			}
			exprs = append(exprs, e)
		}
		return clause.Or(exprs...), nil
	}
	if f.Not != nil {
		e, err := c.compileRoleAssignmentFilter(f.Not)
		if err != nil {
			return nil, err
		}
		return clause.Not(e), nil
	}
	switch {
	case f.UserID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameUserRole, Name: "user_id"}, Values: toAnySlice(f.UserID.In)}, nil
	case f.RoleID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameUserRole, Name: "role_id"}, Values: toAnySlice(f.RoleID.In)}, nil
	case f.AppID != nil:
		return clause.IN{Column: clause.Column{Table: model.TableNameRole, Name: "app_id"}, Values: toAnySlice(f.AppID.In)}, nil
	default:
		return nil, fmt.Errorf("directory: empty role-assignment filter node")
	}
}
