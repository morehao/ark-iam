// Package tenant 承载租户聚合根的跨表领域能力，
// 供 auth（自助开通租户）/ platformadmin（平台建租户）复用。
package tenant

import (
	"context"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/sso"
	"github.com/morehao/golib/glog"
	"gorm.io/gorm"
)

// RevokeMemberSessions 撤销某租户全部成员的会话凭证（refresh token + SSO 会话），
// 并向其已登录的各应用（含第三方 RP）投递 back-channel logout 通知，
// 用于租户被挂起时立即切断该租户成员的既有登录态（access token 依赖其短 TTL 自然过期）。
// 单个成员撤销失败仅记录日志并继续，不阻断调用方主流程：租户状态本身的准入拦截已独立生效。
func RevokeMemberSessions(ctx context.Context, tenantID string) error {
	if tenantID == "" {
		return nil
	}
	// 目标租户由参数指定，可能不是调用方当前租户（平台侧停用/重置他人租户）：
	// 显式声明「指定租户」作用域，禁止依赖调用方 ctx 里恰好是同一个租户。
	memberCtx := dbclient.ExplicitTenantContext(ctx, tenantID)
	users, err := dao.NewUserDao().GetListByCond(memberCtx, &dao.UserCond{TenantID: tenantID})
	if err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(users))
	for i := range users {
		personID := users[i].PersonID
		if personID == "" {
			continue
		}
		if _, ok := seen[personID]; ok {
			continue
		}
		seen[personID] = struct{}{}
		RevokePersonSessions(ctx, personID)
	}
	return nil
}

// RevokeMemberSessionsByIssuer 撤销某租户成员在指定 issuer 下的会话凭证（refresh + SSO）。
// 供 D 租户 offboard 使用：只撤该 (tenant, issuer) 范围，不波及其他 issuer（DG-SESSION-2）。
// issuer 为空时退化为 person 级全撤（极少见，回退）。
func RevokeMemberSessionsByIssuer(ctx context.Context, tenantID, issuer string) error {
	if tenantID == "" {
		return nil
	}
	if issuer == "" {
		return RevokeMemberSessions(ctx, tenantID)
	}
	memberCtx := dbclient.ExplicitTenantContext(ctx, tenantID)
	users, err := dao.NewUserDao().GetListByCond(memberCtx, &dao.UserCond{TenantID: tenantID})
	if err != nil {
		return err
	}
	ssoStore := sso.NewSSOSessionStore()
	seen := make(map[string]struct{}, len(users))
	for i := range users {
		personID := users[i].PersonID
		if personID == "" {
			continue
		}
		if _, ok := seen[personID]; ok {
			continue
		}
		seen[personID] = struct{}{}
		crossCtx := dbclient.CrossTenantContext(ctx)
		// 先入队 back-channel（依赖 sso 索引），再按 issuer 撤 SSO 会话。
		if _, bErr := sso.EnqueueLogoutsByPersonID(crossCtx, personID); bErr != nil {
			glog.Warnf(ctx, "[tenant.RevokeMemberSessionsByIssuer] enqueue back-channel fail, personID:%s, err:%v", personID, bErr)
		}
		if rErr := dao.NewRefreshTokenDao().RevokeByCond(crossCtx, &dao.RefreshTokenCond{PersonID: personID, Issuer: issuer}); rErr != nil {
			glog.Errorf(ctx, "[tenant.RevokeMemberSessionsByIssuer] revoke refresh fail, personID:%s, issuer:%s, err:%v", personID, issuer, rErr)
		}
		if sErr := ssoStore.RevokeSessionsByPersonAndIssuer(crossCtx, personID, issuer); sErr != nil {
			glog.Errorf(ctx, "[tenant.RevokeMemberSessionsByIssuer] revoke sso fail, personID:%s, issuer:%s, err:%v", personID, issuer, sErr)
		}
	}
	return nil
}

// RevokePersonSessions 撤销某自然人的全部会话凭证（refresh token + SSO 会话），
// 并向其已登录的各应用（含第三方 RP）投递 back-channel logout 通知。
//
// 租户挂起时尽力撤销，租户准入门禁独立生效。
func RevokePersonSessions(ctx context.Context, personID string) {
	if personID == "" {
		return
	}
	// 语义是"该自然人的全部会话凭证"，跨其所属的全部租户：显式声明「全租户」作用域。
	crossCtx := dbclient.CrossTenantContext(ctx)
	if err := dao.NewRefreshTokenDao().RevokeByPersonID(crossCtx, personID); err != nil {
		glog.Errorf(ctx, "[tenant.RevokePersonSessions] revoke refresh token fail, personID:%s, err:%v", personID, err)
	}
	// 顺序要求：先入队 back-channel 通知，再撤销 SSO 会话——登记查询依赖 sso_user_sessions 索引，
	// 会话撤销后索引即清除，通知将无法投递（与 svcauth.Logout 的处置一致）。
	if count, bErr := sso.EnqueueLogoutsByPersonID(crossCtx, personID); bErr != nil {
		glog.Warnf(ctx, "[tenant.RevokePersonSessions] enqueue back-channel logout fail, personID:%s, err:%v", personID, bErr)
	} else if count > 0 {
		glog.Infof(ctx, "[tenant.RevokePersonSessions] back-channel logout enqueued, personID:%s, count:%d", personID, count)
	}
	if err := sso.RevokeSSOSessionsByPersonID(crossCtx, personID); err != nil {
		glog.Errorf(ctx, "[tenant.RevokePersonSessions] revoke sso session fail, personID:%s, err:%v", personID, err)
	}
}

// CreateWithRootDeptReq 构造 CreateWithRootDept 入参。
type CreateWithRootDeptReq struct {
	Code          string // 租户编码（可空，由调用方生成后传入）
	Name          string // 租户名
	Type          model.TenantType
	DbUser        string
	Status        model.TenantStatus        // 租户状态（可空，空值按 active 处理）
	IsolationMode model.TenantIsolationMode // 隔离模式（可空，空值按 shared 处理）
	Tag           string
	CreatedBy     string
	// LoginMethods 登录方式配置（组合方式 username_password/email_password/phone_password；当前仅密码登录）；
	// nil 表示按默认「全部允许」写入。
	LoginMethods model.LoginMethodList
}

// normalizeIsolationMode 空值按 shared（既有行为），其余原样（dedicated/shared）。
func normalizeIsolationMode(m model.TenantIsolationMode) model.TenantIsolationMode {
	if m == "" {
		return model.TenantIsolationShared
	}
	return m
}

// CreateWithRootDept 在 tx 事务内创建租户 + 同名根部门节点（部门树容器根）。
// 必须在调用方的事务 tx 内执行（空 tx 会 panic）。返回新建租户实体与根部门实体（均含 ID）：
// 根部门需要被调用方用作首位成员（内置管理员 / 自助建租户 owner）的行政主部门。
func CreateWithRootDept(ctx context.Context, tx *gorm.DB, req *CreateWithRootDeptReq) (*model.TenantEntity, *model.DepartmentEntity, error) {
	tenantEntity := &model.TenantEntity{
		Code:          req.Code,
		Name:          req.Name,
		Type:          req.Type,
		DbUser:        req.DbUser,
		Status:        model.NormalizeTenantStatus(req.Status),
		IsolationMode: normalizeIsolationMode(req.IsolationMode),
		Tag:           req.Tag,
		CreatedBy:     req.CreatedBy,
	}
	loginMethods := req.LoginMethods
	if loginMethods == nil {
		loginMethods = model.AllLoginMethods()
	}
	tenantEntity.SetLoginMethods(loginMethods)
	if err := dao.NewTenantDao().WithTx(tx).Insert(ctx, tenantEntity); err != nil {
		return nil, nil, err
	}
	// 新建租户的根部门属于该租户：显式声明「指定租户」作用域（此 ctx 尚未携带任何租户）。
	newTenantCtx := dbclient.ExplicitTenantContext(ctx, tenantEntity.ID)
	// 每个租户创建时自动创建同名的根部门节点（部门树容器根）
	rootDept := &model.DepartmentEntity{
		TenantID:  tenantEntity.ID,
		ParentID:  "",
		Name:      req.Name,
		Status:    model.DeptNodeStatusEnable,
		CreatedBy: req.CreatedBy,
	}
	if err := dao.NewDepartmentDao().WithTx(tx).Insert(newTenantCtx, rootDept); err != nil {
		return nil, nil, err
	}
	// 根节点路径："/"+id，深度 1（ID 由 BeforeCreate 生成，需创建后补写）
	if err := dao.NewDepartmentDao().WithTx(tx).UpdateMap(newTenantCtx, rootDept.ID, map[string]any{
		"dept_path":  "/" + rootDept.ID,
		"dept_depth": 1,
	}); err != nil {
		return nil, nil, err
	}
	return tenantEntity, rootDept, nil
}
