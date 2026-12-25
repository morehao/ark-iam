package oidcop

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/glog"
)

// ServiceAccountAccessTokenTTL 是服务账号 client_credentials 令牌的固定有效期（设计：900s）。
const ServiceAccountAccessTokenTTL = 900 * time.Second

// ServiceAccountTokenRequest 是服务账号 client_credentials 令牌请求（实现 op.TokenRequest）。
//
// 服务账号 token 的 claim 契约（设计 §1.2 resource_client_credentials 令牌）：
//   - token_profile = resource_client_credentials（header typ=at+jwt，RFC 9068）
//   - sub = sa:<iam_user.id>（contract.BuildServiceAccountSubject）
//   - client_id = sa_<iam_user.id>（本次认证的 OAuth client 标识）
//   - tenant_id / user_id = 服务账号租户 / iam_user.id
//   - aud = api_resource.audience 原值（唯一值）
//   - scope = 请求的 scope 集合（空格分隔，去重后）
//   - groups = 该服务账号在 resource.app_id 下的角色 code 去重集合（仅 app-bound）
//
// **不写 token_usage**（新契约删掉该判据）、**不写 person_id**（机器没有自然人主体）；
// 不携带 sid / act。
type ServiceAccountTokenRequest struct {
	TenantID string
	UserID   string
	ClientID string
	Scopes   []string
	Audience []string
	Groups   []string
}

func (r *ServiceAccountTokenRequest) GetSubject() string {
	return contract.BuildServiceAccountSubject(r.UserID)
}
func (r *ServiceAccountTokenRequest) GetAudience() []string { return r.Audience }
func (r *ServiceAccountTokenRequest) GetScopes() []string   { return r.Scopes }
func (r *ServiceAccountTokenRequest) GetClientID() string   { return r.ClientID }
func (r *ServiceAccountTokenRequest) GetTenantID() string   { return r.TenantID }

// privateClaims 产出服务账号 token 的私有 claim（签发侧 OIDCPrivateClaims 的同一份契约）。
//
// token_profile=resource_client_credentials 是机器身份的判据（TokenClaims.IsMachine 由它
// 推导）；不再写 token_usage（旧 legacy 判据退场，设计 D8）；不写 person_id。
func (r *ServiceAccountTokenRequest) privateClaims() map[string]any {
	return contract.TokenClaims{
		TokenProfile: contract.TokenProfileResourceClientCredentials,
		TenantID:     r.TenantID,
		UserID:       r.UserID,
		ClientID:     r.ClientID,
		Scope:        strings.Join(r.Scopes, " "),
		Groups:       r.Groups,
	}.OIDCPrivateClaims()
}

// ---------------------------------------------------------------------------
// 服务账号 token 签发所需的读模型（全部在调用方已确定的租户作用域内）。
// ---------------------------------------------------------------------------

// FindServiceAccountByID 按 iam_user.id 跨租户读取服务账号。
// 这是「client 尚未确定租户」阶段唯一一次跨全部租户的读（设计 §签发算法 第 1 步）。
func (s *OIDCStorage) FindServiceAccountByID(ctx context.Context, serviceAccountID string) (*model.UserEntity, error) {
	return s.persistentStore.userDao().GetByID(dbclient.CrossTenantContext(ctx), serviceAccountID)
}

// FindTenantByID 按租户 ID 读取租户行（iam_tenant 是全局表，无 tenant_id 列）。
func (s *OIDCStorage) FindTenantByID(ctx context.Context, tenantID string) (*model.TenantEntity, error) {
	return s.persistentStore.tenantDao().GetByID(dbclient.CrossTenantContext(ctx), tenantID)
}

// ListServiceAccountCredentials 列出该服务账号的全部凭据（含已撤销/过期行，由调用方按
// IsUsableAt 判定并记录失败原因）。
func (s *OIDCStorage) ListServiceAccountCredentials(ctx context.Context, tenantID, serviceAccountID string) (model.ServiceAccountCredentialEntityList, error) {
	tctx := dbclient.ExplicitTenantContext(ctx, tenantID)
	return s.persistentStore.serviceAccountCredentialDao().GetListByCond(tctx, &dao.ServiceAccountCredentialCond{
		TenantID:         tenantID,
		ServiceAccountID: serviceAccountID,
	})
}

// FindEnabledAPIResourceByAudience 按 audience 精确查找启用、未删的 API 资源。
// audience 大小写敏感，按字节精确相等（DAO 的 Eq 条件），不做任何规范化。
func (s *OIDCStorage) FindEnabledAPIResourceByAudience(ctx context.Context, audience string) (*model.APIResourceEntity, error) {
	return s.persistentStore.apiResourceDao().GetByCond(dbclient.CrossTenantContext(ctx), &dao.APIResourceCond{
		Audience: audience,
		Status:   model.APIResourceStatusEnable,
	})
}

// ListServiceAccountScopeValues 用**单条 SELECT** 取该服务账号对该 resource 的全部已授 scope。
//
// 读一致性（设计 §关键逻辑 3）：固定 (tenant_id, service_account_id, resource_id) 过滤，
// 由一条语句的一次快照拿到完整集合，禁止逐 scope 循环查询或分页。
func (s *OIDCStorage) ListServiceAccountScopeValues(ctx context.Context, tenantID, serviceAccountID, resourceID string) ([]string, error) {
	tctx := dbclient.ExplicitTenantContext(ctx, tenantID)
	rows, err := s.persistentStore.serviceAccountScopeDao().GetListByCond(tctx, &dao.ServiceAccountScopeCond{
		TenantID:         tenantID,
		ServiceAccountID: serviceAccountID,
		ResourceID:       resourceID,
	})
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(rows))
	for _, row := range rows {
		values = append(values, row.Scope)
	}
	return values, nil
}

// ListServiceAccountGroupCodes 取该服务账号在 appID 下的角色 code 去重集合（字典序）。
//
// 语义与 appendRoleGroupClaims（人 token 的 groups）同口径：只取该 app 的角色（应用命名空间
// 裁剪）、code 为空的 custom role 不输出、去重并排序。
func (s *OIDCStorage) ListServiceAccountGroupCodes(ctx context.Context, tenantID, serviceAccountID, appID string) ([]string, error) {
	tctx := dbclient.ExplicitTenantContext(ctx, tenantID)
	userRoles, err := s.persistentStore.userRoleDao().GetListByCond(tctx, &dao.UserRoleCond{
		TenantID: tenantID,
		UserID:   serviceAccountID,
	})
	if err != nil {
		return nil, err
	}
	roleIDs := make([]string, 0, len(userRoles))
	seenRoleID := make(map[string]struct{}, len(userRoles))
	for _, ur := range userRoles {
		if _, ok := seenRoleID[ur.RoleID]; ok {
			continue
		}
		seenRoleID[ur.RoleID] = struct{}{}
		roleIDs = append(roleIDs, ur.RoleID)
	}
	if len(roleIDs) == 0 {
		return nil, nil
	}
	roles, err := s.persistentStore.roleDao().GetListByCond(tctx, &dao.RoleCond{
		TenantID: tenantID,
		IDs:      roleIDs,
		AppID:    appID,
	})
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(roles))
	seen := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		code := string(role.Code)
		if code == "" {
			continue
		}
		if _, ok := seen[code]; ok {
			continue
		}
		seen[code] = struct{}{}
		codes = append(codes, code)
	}
	if len(codes) == 0 {
		return nil, nil
	}
	sort.Strings(codes)
	return codes, nil
}

// TouchServiceAccountCredentialLastUsed 写回凭据的 last_used_at（由调用方按 1 分钟节流）。
func (s *OIDCStorage) TouchServiceAccountCredentialLastUsed(ctx context.Context, tenantID, credentialID string, at time.Time) error {
	tctx := dbclient.ExplicitTenantContext(ctx, tenantID)
	credDao := s.persistentStore.serviceAccountCredentialDao()
	if err := dao.UpdateFields(tctx, credDao.Dao, credentialID,
		&model.ServiceAccountCredentialEntity{LastUsedAt: &at}, "last_used_at"); err != nil {
		glog.Warnf(ctx, "[oidcop.TouchServiceAccountCredentialLastUsed] update last_used_at fail, credentialID:%s, err:%v", credentialID, err)
		return err
	}
	return nil
}
