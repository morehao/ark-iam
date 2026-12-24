package svcoauthas

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/auth/dto/dtooauthgrant"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
)

const (
	grantDefaultPageSize = 20
	grantMaxPageSize     = 100
	grantOrderField      = "last_granted_at DESC, id DESC"
)

func normalizePage(page, pageSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = grantDefaultPageSize
	}
	if pageSize > grantMaxPageSize {
		pageSize = grantMaxPageSize
	}
	return page, pageSize
}

func validGrantStatus(status model.OAuthGrantStatus) bool {
	switch status {
	case "", model.OAuthGrantStatusActive, model.OAuthGrantStatusRevoked:
		return true
	default:
		return false
	}
}

// grantKeywordOr 构造关键字模糊匹配条件：客户端 id / 客户端名 / 人员姓名或账号 / 租户名 /
// 资源名或 URI 任一命中。子查询使用全局表（iam_api_resource / iam_person / iam_tenant /
// iam_application_client，均为全局表或跨租户按 code 匹配），在 SQLite 与 PG 均可用。
func grantKeywordOr(keyword string) []gormdao.OrCond {
	k := "%" + keyword + "%"
	one := func(query string, args ...any) gormdao.OrCond {
		return gormdao.OrCond{CondGroups: []gormdao.OrCondGroup{{Query: query, Args: args}}}
	}
	return []gormdao.OrCond{
		one("client_id LIKE ?", k),
		one("resource_id IN (SELECT id FROM iam_api_resource WHERE deleted_at IS NULL AND (name LIKE ? OR audience LIKE ?))", k, k),
		one("person_id IN (SELECT id FROM iam_person WHERE deleted_at IS NULL AND (name LIKE ? OR username LIKE ? OR primary_email LIKE ?))", k, k, k),
		one("tenant_id IN (SELECT id FROM iam_tenant WHERE deleted_at IS NULL AND name LIKE ?)", k),
		one("client_id IN (SELECT code FROM iam_application_client WHERE deleted_at IS NULL AND name LIKE ?)", k),
	}
}

// ListMyGrants 个人中心「我的授权」列表：按当前自然人跨租户查看（tenantID 可筛选），
// 永远带 person_id = Operator.PersonID 过滤（不能看到别人的授权）。
func (s *Service) ListMyGrants(ctx context.Context, req *dtooauthgrant.OAuthGrantListReq) (*dtooauthgrant.OAuthGrantListResp, error) {
	if req == nil || req.Operator.PersonID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	if !validGrantStatus(req.Status) {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	page, pageSize := normalizePage(req.Page, req.PageSize)
	crossCtx := dbclient.CrossTenantContext(ctx)
	cond := &dao.OAuthGrantCond{
		BaseCond: &gormdao.BaseCond{
			Page:       page,
			PageSize:   pageSize,
			OrderField: grantOrderField,
		},
		TenantID:   strings.TrimSpace(req.TenantID),
		ResourceID: strings.TrimSpace(req.ResourceID),
		PersonID:   req.Operator.PersonID,
		Status:     req.Status,
	}
	if kw := strings.TrimSpace(req.Keyword); kw != "" {
		cond.OrConditions = grantKeywordOr(kw)
	}
	list, total, err := s.grantDao(s.daoOpts()...).GetPageListByCond(crossCtx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.ListMyGrants] dao GetPageListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.OAuthGrantGetPageListError)
	}
	items, err := s.enrichGrants(ctx, list)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.ListMyGrants] enrich fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetPageListError)
	}
	return &dtooauthgrant.OAuthGrantListResp{List: items, Total: total}, nil
}

// GetMyGrant 个人授权详情（仅本人；他人/不存在统一 NotExist，不泄露存在性）。
func (s *Service) GetMyGrant(ctx context.Context, req *dtooauthgrant.OAuthGrantDetailReq) (*dtooauthgrant.OAuthGrantDetailResp, error) {
	if req == nil || req.GrantID == "" || req.Operator.PersonID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	grant, err := s.grantDao(s.daoOpts()...).GetByCond(crossCtx, &dao.OAuthGrantCond{
		BaseCond: &gormdao.BaseCond{ID: req.GrantID},
		PersonID: req.Operator.PersonID,
	})
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.GetMyGrant] dao GetByCond fail, err:%v, grantID:%s", err, req.GrantID)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	if grant == nil {
		return nil, code.GetError(code.OAuthGrantNotExistError)
	}
	items, err := s.enrichGrants(ctx, model.OAuthGrantEntityList{*grant})
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.GetMyGrant] enrich fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	requestIDs, err := s.grantRequestIDs(ctx, grant.ID)
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.GetMyGrant] load requestIDs fail, err:%v", err)
		return nil, code.GetError(code.OAuthGrantGetDetailError)
	}
	return &dtooauthgrant.OAuthGrantDetailResp{OAuthGrantItem: items[0], RequestIDs: requestIDs}, nil
}

// RevokeMyGrant 用户本人撤销（仅本人；不存在/他人返回 NotExist）。幂等。
func (s *Service) RevokeMyGrant(ctx context.Context, req *dtooauthgrant.OAuthGrantRevokeReq) (*dtooauthgrant.OAuthGrantRevokeResp, error) {
	if req == nil || req.GrantID == "" || req.Operator.PersonID == "" {
		return nil, code.GetError(code.OAuthGrantParamInvalidError)
	}
	// 先按 (id, person_id) 在跨租户作用域确认归属：他人的/不存在 → NotExist（IDOR 不泄露存在性）。
	// 归属确认后再撤销；已撤销的 grant 命中 0 行仍视为幂等成功。
	crossCtx := dbclient.CrossTenantContext(ctx)
	owned, err := s.grantDao(s.daoOpts()...).GetByCond(crossCtx, &dao.OAuthGrantCond{
		BaseCond: &gormdao.BaseCond{ID: req.GrantID},
		PersonID: req.Operator.PersonID,
	})
	if err != nil {
		glog.Errorf(ctx, "[svcoauthas.RevokeMyGrant] load own grant fail, err:%v, grantID:%s", err, req.GrantID)
		return nil, code.GetError(code.OAuthGrantRevokeError)
	}
	if owned == nil {
		return nil, code.GetError(code.OAuthGrantNotExistError)
	}
	res, err := s.RevokeGrantsByFilter(ctx, RevokeFilter{
		GrantID:  req.GrantID,
		PersonID: req.Operator.PersonID,
	}, model.OAuthGrantRevokedByUser, req.Operator, map[string]any{"source": "personal_center"})
	if err != nil {
		if errors.Is(err, ErrGrantNotFound) {
			return nil, code.GetError(code.OAuthGrantNotExistError)
		}
		glog.Errorf(ctx, "[svcoauthas.RevokeMyGrant] revoke fail, err:%v, grantID:%s", err, req.GrantID)
		return nil, code.GetError(code.OAuthGrantRevokeError)
	}
	return &dtooauthgrant.OAuthGrantRevokeResp{
		RevokedGrants:        res.RevokedGrants,
		RevokedRefreshTokens: res.RevokedRefreshTokens,
	}, nil
}

// grantRequestIDs 读取某授权关联的全部协议 requestID（跨租户显式作用域；grant_id 唯一归属一个租户）。
func (s *Service) grantRequestIDs(ctx context.Context, grantID string) ([]string, error) {
	list, err := s.grantRequestDao(s.daoOpts()...).GetListByCond(dbclient.CrossTenantContext(ctx), &dao.OAuthGrantRequestCond{GrantID: grantID})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		out = append(out, v.RequestID)
	}
	sort.Strings(out)
	return out, nil
}

// enrichGrants 为 grant 行批量回填展示字段（clientName/clientSource/personName/personAccount/
// tenantName/resourceName/resourceURI）。跨表查询使用显式跨租户作用域（grant 列表本身是
// 跨租户自然人视图或已由租户插件过滤后的结果）。
func (s *Service) enrichGrants(ctx context.Context, list model.OAuthGrantEntityList) ([]dtooauthgrant.OAuthGrantItem, error) {
	out := make([]dtooauthgrant.OAuthGrantItem, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	crossCtx := dbclient.CrossTenantContext(ctx)
	opts := s.daoOpts()

	resIDs := make([]string, 0, len(list))
	personIDs := make([]string, 0, len(list))
	tenantIDs := make([]string, 0, len(list))
	seenRes, seenPerson, seenTenant := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, g := range list {
		if g.ResourceID != "" && !seenRes[g.ResourceID] {
			seenRes[g.ResourceID] = true
			resIDs = append(resIDs, g.ResourceID)
		}
		if g.PersonID != "" && !seenPerson[g.PersonID] {
			seenPerson[g.PersonID] = true
			personIDs = append(personIDs, g.PersonID)
		}
		if g.TenantID != "" && !seenTenant[g.TenantID] {
			seenTenant[g.TenantID] = true
			tenantIDs = append(tenantIDs, g.TenantID)
		}
	}

	resources := map[string]model.APIResourceEntity{}
	if len(resIDs) > 0 {
		rows, err := s.resourceDao(opts...).GetListByCond(crossCtx, &dao.APIResourceCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, ResourceIDs: resIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load resources: %w", err)
		}
		for _, row := range rows {
			resources[row.ID] = row
		}
	}
	persons := map[string]model.PersonEntity{}
	if len(personIDs) > 0 {
		rows, err := dao.NewPersonDao(opts...).GetListByCond(crossCtx, &dao.PersonCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: personIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load persons: %w", err)
		}
		for _, row := range rows {
			persons[row.ID] = row
		}
	}
	tenants := map[string]model.TenantEntity{}
	if len(tenantIDs) > 0 {
		rows, err := dao.NewTenantDao(opts...).GetListByCond(crossCtx, &dao.TenantCond{
			BaseCond: &gormdao.BaseCond{IsDelete: true}, IDs: tenantIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("load tenants: %w", err)
		}
		for _, row := range rows {
			tenants[row.ID] = row
		}
	}

	clientName := func(g model.OAuthGrantEntity) string {
		switch g.ClientKind {
		case model.OAuthClientKindRegistered:
			client, err := dao.NewApplicationClientDao(opts...).GetByCond(crossCtx, &dao.ApplicationClientCond{
				Code: g.ClientID, Issuer: g.Issuer,
			})
			if err == nil && client != nil && client.Name != "" {
				return client.Name
			}
			return g.ClientID
		case model.OAuthClientKindCIMD:
			if cimd, err := dao.NewOAuthCIMDClientDao(opts...).GetByCond(crossCtx, &dao.OAuthCIMDClientCond{ClientID: g.ClientID}); err == nil && cimd != nil {
				if cimd.Metadata.ClientName != "" {
					return cimd.Metadata.ClientName
				}
			}
			return g.ClientID
		default:
			return g.ClientID
		}
	}
	clientSource := func(g model.OAuthGrantEntity) string {
		u, err := url.Parse(g.ClientID)
		if err != nil {
			return ""
		}
		return u.Host
	}

	for _, g := range list {
		item := dtooauthgrant.OAuthGrantItem{
			GrantID:        g.ID,
			Issuer:         g.Issuer,
			ClientID:       g.ClientID,
			ClientKind:     g.ClientKind,
			ClientName:     clientName(g),
			ClientSource:   clientSource(g),
			PersonID:       g.PersonID,
			TenantID:       g.TenantID,
			TenantMemberID: g.TenantMemberID,
			ResourceID:     g.ResourceID,
			Scopes:         append([]string{}, g.Scopes...),
			Status:         g.Status,
			Version:        g.Version,
			GrantedAt:      unixOrZero(g.GrantedAt),
			LastGrantedAt:  unixOrZero(g.LastGrantedAt),
			RevokedAt:      unixPtr(g.RevokedAt),
			RevokedBy:      g.RevokedBy,
			LastUsedAt:     unixPtr(g.LastUsedAt),
			CreatedAt:      unixOrZero(g.CreatedAt),
		}
		if p, ok := persons[g.PersonID]; ok {
			item.PersonName = p.Name
			switch {
			case p.Username != nil && *p.Username != "":
				item.PersonAccount = *p.Username
			case p.PrimaryEmail != nil && *p.PrimaryEmail != "":
				item.PersonAccount = *p.PrimaryEmail
			case p.PrimaryPhone != nil:
				item.PersonAccount = *p.PrimaryPhone
			}
		}
		if tn, ok := tenants[g.TenantID]; ok {
			item.TenantName = tn.Name
		}
		if r, ok := resources[g.ResourceID]; ok {
			item.ResourceName = r.Name
			item.ResourceURI = r.Audience
		}
		out = append(out, item)
	}
	return out, nil
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func unixPtr(t *time.Time) *int64 {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.Unix()
	return &v
}
