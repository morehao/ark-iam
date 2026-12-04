// SPDX-License-Identifier: AGPL-3.0-only

package svcauth

import (
	"context"

	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"gorm.io/gorm"
)

// ExternalIdentityResolveInput 是「外部主体 → 统一 Person」的编排入参。
//
// 只暴露原始字段（issuer/subject/tenant/allowAutoCreate + 可选 profile），
// 内部再组装成包内未导出的 identityResolveInput 复用 identityMapper.Resolve，
// 跨包调用方因此不必接触 identityMapper / ConnectorRuntime 等包内符号。
type ExternalIdentityResolveInput struct {
	// ConnectorID 命中的 connector 主键（用于把 user_identity 绑定到该 connector）。
	ConnectorID string
	// DefaultTenantID 是自动开户的目标租户；非空是自动开户的硬前提。
	DefaultTenantID string
	// AllowAutoCreateUser 是否允许在未命中已有身份时自动建 Person + 租户成员行。
	AllowAutoCreateUser bool
	// Issuer 落 user_identity.issuer（外部身份源标识，如 wechat_miniapp）。
	Issuer string
	// ExternalSubject 落 user_identity.external_subject（微信 openid）。
	ExternalSubject string
	// Email/Username/DisplayName/AvatarURL 为可选建档资料。
	Email       string
	Username    string
	DisplayName string
	AvatarURL   string
	// Claims 透传给身份 detail 的额外 claim（非白名单字段不落库）。
	Claims map[string]any
}

// ExternalIdentitySvc 是外部主体身份联邦的导出编排入口。
//
// 它把 svcauth 包内未导出的 identityMapper（Resolve 方法体已导出，但类型/构造器/入参
// 均包内私有）包一层，供 svcoidc（external/exchange 编排）等跨包调用方复用。
type ExternalIdentitySvc interface {
	// ResolveExternalPerson 依据 (issuer, externalSubject) 命中或自动开户，返回统一 Person。
	// 未命中且不允许自动开户 → UserNotExistError；自动开户需 DefaultTenantID 非空。
	ResolveExternalPerson(ctx context.Context, input ExternalIdentityResolveInput) (*model.PersonEntity, error)
}

type externalIdentitySvc struct {
	db     gormdao.DBGetter
	mapper *identityMapper
}

var _ ExternalIdentitySvc = (*externalIdentitySvc)(nil)

// NewExternalIdentitySvc 构造外部身份编排服务。
//
// 注入的 db 必须透传给 identityMapper 的 DBProvider（WithIdentityMapperDBProvider），
// 否则 newIdentityMapper(nil,nil) 会退回到全局 svcdb.DB —— 那是一条隐式的进程级单例
// 依赖：任何未先 svcdb.Set 的装配路径都会拿到 nil/串库。构造器注入的 db 才是唯一事实源。
func NewExternalIdentitySvc(db gormdao.DBGetter) ExternalIdentitySvc {
	return &externalIdentitySvc{db: db}
}

func (svc *externalIdentitySvc) getMapper() *identityMapper {
	if svc.mapper == nil {
		svc.mapper = newIdentityMapper(nil, nil,
			WithIdentityMapperDBProvider(func(ctx context.Context) *gorm.DB {
				return svc.db(ctx)
			}),
		)
	}
	return svc.mapper
}

// ResolveExternalPerson 复用 identityMapper.Resolve：先按 (issuer, external_subject)
// 命中已有身份→返回其 Person；未命中且允许自动开户→在同一事务内建 Person + 目标租户
// 成员行(UserEntity) + 绑定 user_identity（这样后续签发的 token 才会带 tenant_id/user_id）。
func (svc *externalIdentitySvc) ResolveExternalPerson(ctx context.Context, input ExternalIdentityResolveInput) (*model.PersonEntity, error) {
	resolved, err := svc.getMapper().Resolve(runtimeContext(ctx), identityResolveInput{
		Connector: ConnectorRuntime{
			ID:                  input.ConnectorID,
			DefaultTenantID:     input.DefaultTenantID,
			AllowAutoCreateUser: input.AllowAutoCreateUser,
		},
		Identity: StandardIdentity{
			Issuer:      input.Issuer,
			Subject:     input.ExternalSubject,
			Email:       input.Email,
			Username:    input.Username,
			DisplayName: input.DisplayName,
			AvatarURL:   input.AvatarURL,
			Claims:      input.Claims,
		},
	})
	if err != nil {
		return nil, err
	}
	if resolved == nil || resolved.Person == nil || resolved.Person.ID == "" {
		return nil, code.GetError(code.UserNotExistError)
	}
	return resolved.Person, nil
}
