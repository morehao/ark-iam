package mcp

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
)

// APIResourceAudienceSource 是默认的 AudienceSource：从 iam_api_resource（resource_kind=mcp）
// 读取「audience 的 URL path 与请求 resource path 精确相等」的候选 audience。
//
// 为什么不能从请求 Host 推导 audience（lead 裁决 2026-12-24）：audience 的 host 是归属租户
// 已验的 iam_domain（设计 D-11），公共 gateway 的 Host 不是它，而 D Host 对 /mcp/ fail-closed
// 404。iam_api_resource.audience 才是资源身份的唯一事实源（全局唯一、创建后不可改）。
//
// 只做「候选 audience 列表」解析；**不**按 status / verification_status 过滤——不在每请求
// 重做准入（access token 到 exp 前有效，与既有 token 语义一致）。
type APIResourceAudienceSource struct {
	dbGetter gormdao.DBGetter
}

// NewAPIResourceAudienceSource 构造基于 iam_api_resource 的候选 audience 来源。
func NewAPIResourceAudienceSource(dbGetter gormdao.DBGetter) *APIResourceAudienceSource {
	return &APIResourceAudienceSource{dbGetter: dbGetter}
}

// ProtectedResourceInfo 是 PRM 所需的目录事实：候选 audience + 该资源启用的 scope 目录。
type ProtectedResourceInfo struct {
	Audience string
	Scopes   []string
}

// ProtectedResourceSource 是 AudienceSource 的可选扩展：返回 path 匹配的候选资源及启用 scopes。
// 运行时在不实现该接口时仍可返回只含 resource/authorization_servers 的最小 PRM。
type ProtectedResourceSource interface {
	ProtectedResources(ctx context.Context, path string) ([]ProtectedResourceInfo, error)
}

// listMCPResources 列出全部 mcp 资源（跨租户读；audience 全局唯一）。
func (s *APIResourceAudienceSource) listMCPResources(ctx context.Context) (model.APIResourceEntityList, error) {
	if s == nil || s.dbGetter == nil {
		return nil, errors.New("mcp: audience source has no db getter")
	}
	return dao.NewAPIResourceDao(dao.WithDBGetter(s.dbGetter)).
		GetListByCond(dbclient.CrossTenantContext(ctx), &dao.APIResourceCond{
			ResourceKind: model.APIResourceKindMCP,
		})
}

// Audiences 返回 path 对应的候选 audience（iam_api_resource 的 audience 原值）。
func (s *APIResourceAudienceSource) Audiences(ctx context.Context, path string) ([]string, error) {
	list, err := s.listMCPResources(ctx)
	if err != nil {
		return nil, err
	}
	want := strings.TrimRight(path, "/")
	out := make([]string, 0, len(list))
	for i := range list {
		if audienceMatchesPath(list[i].Audience, want) {
			out = append(out, list[i].Audience)
		}
	}
	return out, nil
}

// ProtectedResources 返回 path 匹配的候选资源（audience + 启用 scope 目录），供 RFC 9728 PRM 使用。
func (s *APIResourceAudienceSource) ProtectedResources(ctx context.Context, path string) ([]ProtectedResourceInfo, error) {
	list, err := s.listMCPResources(ctx)
	if err != nil {
		return nil, err
	}
	want := strings.TrimRight(path, "/")
	out := make([]ProtectedResourceInfo, 0, len(list))
	for i := range list {
		if !audienceMatchesPath(list[i].Audience, want) {
			continue
		}
		scopes, serr := s.enabledScopes(ctx, list[i].ID)
		if serr != nil {
			return nil, serr
		}
		out = append(out, ProtectedResourceInfo{Audience: list[i].Audience, Scopes: scopes})
	}
	return out, nil
}

// enabledScopes 返回某资源当前启用的 scope code（排序、去空）。
func (s *APIResourceAudienceSource) enabledScopes(ctx context.Context, resourceID string) ([]string, error) {
	list, err := dao.NewAPIResourceScopeDao(dao.WithDBGetter(s.dbGetter)).
		ListByResourceID(dbclient.CrossTenantContext(ctx), resourceID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(list))
	for i := range list {
		if list[i].Status == model.APIResourceScopeStatusEnable && strings.TrimSpace(list[i].Code) != "" {
			out = append(out, list[i].Code)
		}
	}
	sort.Strings(out)
	return out, nil
}

// audienceMatchesPath 判定 audience 是否为 https 绝对 URL 且其 URL path 与 resource path 精确相等。
// 不做前缀模糊匹配；仅对两侧尾斜杠做一致性 trim。
func audienceMatchesPath(audience, path string) bool {
	want := strings.TrimRight(path, "/")
	if want == "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(audience))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.TrimRight(u.Path, "/") == want
}
