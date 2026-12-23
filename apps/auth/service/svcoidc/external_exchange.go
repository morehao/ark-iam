// SPDX-License-Identifier: AGPL-3.0-only

package svcoidc

import (
	"context"
	"errors"
	"strings"

	"github.com/morehao/ark-iam/apps/auth/config"
	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/dto/dtoexternal"
	"github.com/morehao/ark-iam/apps/auth/service/svcauth"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/code"
	pkgconfig "github.com/morehao/ark-iam/pkg/config"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// errProviderNotReady / errExchangeClientMissing 是 exchange 签发的前置配置缺失（系统错误）。
var (
	errProviderNotReady      = errors.New("external exchange: oidc provider not ready")
	errExchangeClientMissing = errors.New("external exchange: exchange clientID not configured or client not found")
)

type externalExchangeTokenTenantKey struct{}

// WithExternalExchangeTokenTenant 把已验签机器令牌的 tenant_id 从 RequireExternalExchange
// 中间件传给服务层（仅该中间件写入，值来自 contract.Identity.TenantID，非客户端输入）。
func WithExternalExchangeTokenTenant(ctx context.Context, tenantID string) context.Context {
	if tenantID == "" {
		return ctx
	}
	return context.WithValue(ctx, externalExchangeTokenTenantKey{}, tenantID)
}

// ExternalExchangeTokenTenant 取已验签机器令牌的 tenant_id；未注入返回空串。
func ExternalExchangeTokenTenant(ctx context.Context) string {
	v, _ := ctx.Value(externalExchangeTokenTenantKey{}).(string)
	return v
}

// ExternalExchangeSvc 是外部主体换取入口(POST /v1/auth/external/exchange)的服务编排：
// 定位 connector → 校验机器主体被授予 external:exchange → 解析/自动开户统一 Person →
// 用 op.CreateAccessToken（内存 AuthRequest）签发可被 sdk/rp 验签的 access token。
type ExternalExchangeSvc interface {
	Exchange(ctx context.Context, req *dtoexternal.ExternalExchangeReq) (*dtoexternal.ExternalExchangeResp, error)
}

type externalExchangeSvc struct {
	db       gormdao.DBGetter
	provider *OIDCProvider
	identity svcauth.ExternalIdentitySvc
}

var _ ExternalExchangeSvc = (*externalExchangeSvc)(nil)

func NewExternalExchangeSvc(db gormdao.DBGetter, provider *OIDCProvider) ExternalExchangeSvc {
	return &externalExchangeSvc{
		db:       db,
		provider: provider,
		identity: svcauth.NewExternalIdentitySvc(db),
	}
}

// Exchange 实现外部主体换取编排。
func (svc *externalExchangeSvc) Exchange(ctx context.Context, req *dtoexternal.ExternalExchangeReq) (*dtoexternal.ExternalExchangeResp, error) {
	issuer := strings.TrimSpace(req.Issuer)
	externalSubject := strings.TrimSpace(req.ExternalSubject)
	if issuer == "" || externalSubject == "" {
		return nil, code.GetError(code.AuthIdentifierRequiredError)
	}

	// 1. 按 (protocol=external, provider=issuer) 定位 connector（全局表，无需租户作用域）。
	connectorEntity, err := dao.NewConnectorDao(dao.WithDBGetter(svc.db)).GetByCond(ctx, &dao.ConnectorCond{
		Protocol: model.ConnectorProtocolExternal,
		Provider: model.ConnectorProvider(issuer),
		Status:   model.ConnectorStatusEnable,
	})
	if err != nil {
		glog.Errorf(ctx, "[svcoidc.ExternalExchange] connector GetByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthLoginFailedError)
	}
	if connectorEntity == nil || connectorEntity.ID == "" {
		return nil, code.GetError(code.ConnectorNotExistError)
	}

	// 2. 目标租户：缺省取 connector.default_tenant_id；显式传入必须与之一致（首版单租户）。
	targetTenantID := strings.TrimSpace(req.TenantID)
	if targetTenantID == "" {
		targetTenantID = connectorEntity.DefaultTenantID
	}
	if targetTenantID == "" {
		// 自动开户必须能确定落哪个租户；为空则拒绝，避免建出悬空 person / token 缺 tenant_id。
		return nil, code.GetError(code.ConnectorDefaultTenantRequiredError)
	}
	if targetTenantID != connectorEntity.DefaultTenantID {
		// 首版仅支持 connector 固定的单一租户；显式指定它租户与配置不符即拒绝。
		glog.Warnf(ctx, "[svcoidc.ExternalExchange] tenant mismatch, req.tenantId:%s, connector.default:%s", targetTenantID, connectorEntity.DefaultTenantID)
		return nil, code.GetError(code.AuthLoginFailedError)
	}
	// 令牌 tenant_id 必须等于目标租户（值由 RequireExternalExchange 从已验签 identity 注入；
	// 直接调 service 的单元测试无该值时不强求，由归属用户租户匹配兜底）。
	if tokenTenantID := ExternalExchangeTokenTenant(ctx); tokenTenantID != "" && tokenTenantID != targetTenantID {
		return nil, code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	allowAutoCreate := connectorEntity.AllowAutoCreateUser == model.ConnectorAutoCreateUserFlagEnable
	if !allowAutoCreate {
		// 未开启自动开户需显式配置能落租户的成员关系；本入口首版要求开启自动开户。
		return nil, code.GetError(code.ConnectorDefaultTenantRequiredError)
	}

	// 3. 机器主体授权判定：调用方机器令牌的归属用户必须是目标租户下的 machine 服务账号。
	//    scope 门禁（identity.IsMachine && identity.HasScope("external:exchange")）由
	//    RequireExternalExchange 中间件完成。
	if err := svc.assertMachineSubjectGranted(ctx, req.Operator.UserID, targetTenantID); err != nil {
		return nil, err
	}

	// 4. 解析/自动开户统一 Person（命中已有身份或建 Person + 目标租户成员行 + 绑定身份）。
	var profile dtoexternal.ExternalProfile
	if req.Profile != nil {
		profile = *req.Profile
	}
	person, err := svc.identity.ResolveExternalPerson(ctx, svcauth.ExternalIdentityResolveInput{
		ConnectorID:         connectorEntity.ID,
		DefaultTenantID:     targetTenantID,
		AllowAutoCreateUser: true,
		Issuer:              issuer,
		ExternalSubject:     externalSubject,
		Email:               profile.Email,
		Username:            profile.Username,
		DisplayName:         profile.DisplayName,
		AvatarURL:           profile.AvatarURL,
		Claims:              buildExchangeClaims(profile),
	})
	if err != nil {
		glog.Errorf(ctx, "[svcoidc.ExternalExchange] ResolveExternalPerson fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthLoginFailedError)
	}
	if person == nil || person.ID == "" {
		return nil, code.GetError(code.AuthLoginFailedError)
	}

	// 5. 签发 access token（复用 op.CreateAccessToken + 内存 AuthRequest）。
	accessToken, expiresIn, err := svc.issueAccessToken(ctx, person.ID, targetTenantID)
	if err != nil {
		glog.Errorf(ctx, "[svcoidc.ExternalExchange] issue access token fail, err:%v, personID:%s, tenantID:%s", err, person.ID, targetTenantID)
		return nil, code.GetError(code.AuthLoginFailedError)
	}

	return &dtoexternal.ExternalExchangeResp{
		AccessToken: accessToken,
		ExpiresIn:   expiresIn,
		TokenType:   "Bearer",
		PersonID:    person.ID,
	}, nil
}

// assertMachineSubjectGranted 校验机器令牌归属的主体确实是对目标租户的 machine 服务账号：
// 归属用户存在、user_type=machine（服务账号）、其归属租户 == 目标租户、状态 active。
// external:exchange scope 的授权判定在 RequireExternalExchange 中间件（identity.HasScope）。
func (svc *externalExchangeSvc) assertMachineSubjectGranted(ctx context.Context, ownerUserID, targetTenantID string) error {
	if ownerUserID == "" {
		return code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	// 跨全部租户按主键反查归属用户（此刻仅知主键，未知租户）。
	owner, err := dao.NewUserDao(dao.WithDBGetter(svc.db)).GetByID(dbclient.CrossTenantContext(ctx), ownerUserID)
	if err != nil {
		glog.Errorf(ctx, "[svcoidc.ExternalExchange] owner user GetByID fail, err:%v, ownerID:%s", err, ownerUserID)
		return code.GetError(code.AuthLoginFailedError)
	}
	if owner == nil || owner.ID == "" {
		return code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	if !owner.IsMachine() {
		// 自然人（member）不具 external:exchange 授权。
		return code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	if owner.TenantID != targetTenantID {
		// 机器主体必须归属目标租户，才能代表该租户兑换外部身份。
		return code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	if owner.Status == model.UserStatusSuspended {
		return code.GetError(code.AuthExternalExchangeForbiddenError)
	}
	return nil
}

// issueAccessToken 用 op.CreateAccessToken 签发 access token：
//   - ctx 注入本 OP issuer（与 sdk/rp 验签器 WithIssuer 一致）；
//   - 必须传内存 *oidcop.AuthRequest（Subject=person:<id>, TenantID, ClientID, Scopes, Audience,
//     ResponseType 留空），才会产出 person_id/user_id/tenant_id 私有 claim；自造裸 request 会缺 claim。
func (svc *externalExchangeSvc) issueAccessToken(ctx context.Context, personID, tenantID string) (string, int64, error) {
	if svc.provider == nil || svc.provider.Provider == nil || svc.provider.Storage == nil {
		return "", 0, errProviderNotReady
	}
	exchangeCfg := exchangeConfig()
	clientID := exchangeCfg.ClientID
	if clientID == "" {
		// op.CreateAccessToken/CreateJWT 需要非 nil client（内部读 client.GetID()）。
		return "", 0, errExchangeClientMissing
	}
	// issuer 与 sdk/rp 验签器一致：先注入本 OP issuer，再按 (issuer, code) 定位 client
	// （GetClientByClientID 以 ctx 的 issuer 过滤）。
	issuer := svc.provider.issuer
	ctx = op.ContextWithIssuer(ctx, issuer)

	client, err := svc.provider.Storage.GetClientByClientID(ctx, clientID)
	if err != nil {
		return "", 0, err
	}
	if client == nil {
		return "", 0, errExchangeClientMissing
	}

	authReq := &oidcop.AuthRequest{
		ClientID:     clientID,
		Subject:      contract.BuildPersonSubject(personID),
		TenantID:     tenantID,
		Scopes:       exchangeCfg.Scopes,
		Audience:     exchangeCfg.Audiences,
		ResponseType: "", // 留空 → 走纯 access-token 分支（不进 refresh 分支）
		// 系统级静默签发：豁免应用准入门禁（exchange 的 client 不对应成员登录的业务应用，
		// 不开内网 idp 桥接的 application 准入；否则开 enforceAppAccess 后全量签发失败）。
		SystemIssued: true,
	}

	accessToken, _, validity, err := op.CreateAccessToken(ctx, authReq, op.AccessTokenTypeJWT, svc.provider.Provider, client, "")
	if err != nil {
		return "", 0, err
	}
	return accessToken, int64(validity.Seconds()), nil
}

// buildExchangeClaims 组装透传给身份 detail 的额外 claim（非白名单字段不落库，仅作驱动输出）。
func buildExchangeClaims(profile dtoexternal.ExternalProfile) map[string]any {
	claims := map[string]any{}
	if profile.UnionID != "" {
		claims["unionid"] = profile.UnionID
	}
	return claims
}

// exchangeConfig 读取 exchange 签发配置（issuer/audience/client 由运维按 RP 配置写入）。
func exchangeConfig() pkgconfig.ExternalExchangeConfig {
	if config.Conf == nil {
		return pkgconfig.ExternalExchangeConfig{}
	}
	return config.Conf.OIDC.ExternalExchange
}
