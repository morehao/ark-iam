package svcoidc

import (
	"context"
	"errors"
	"github.com/morehao/golib/dbaccess/gormdao"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/auth/core/oidcop"
	"github.com/morehao/ark-iam/apps/auth/dto/dtooidc"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/core/application"
	"github.com/morehao/ark-iam/pkg/core/person"
	"github.com/morehao/ark-iam/pkg/core/tenant"
	"github.com/morehao/ark-iam/pkg/core/user"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"

	"github.com/morehao/golib/gcrypto"
	"github.com/morehao/golib/gerror"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"

	"gorm.io/gorm"
)

// RegisterPerson 在 OIDC 认证流程内注册 person（应用需允许自主注册）。
// person find-or-create（不存在建、存在复用，绝不覆盖既有密码）；随后前端按需
// 进入 selectTenant（有租户）或 createTenant（零租户且应用允许）。
// 本方法仅绑定 person 到 authRequest（done=false），不发 code，认证收尾交 selectTenant。
func (svc *oidcAuthSvc) RegisterPerson(ctx context.Context, req *dtooidc.RegisterPersonReq) (*dtooidc.RegisterPersonResp, error) {
	if err := credential.ValidateStrength(req.Password); err != nil {
		return nil, code.GetError(code.PasswordValidationError)
	}
	if req.Username == "" && req.PrimaryEmail == "" && req.PrimaryPhone == "" {
		return nil, code.GetError(code.AuthIdentifierRequiredError)
	}

	authReq, err := svc.provider.Storage.AuthRequestByID(ctx, req.AuthRequestID)
	if err != nil {
		return nil, mapAuthRequestError(err)
	}
	if authReq.Done() {
		return nil, code.GetError(code.OIDCSessionNotFound)
	}
	clientID := clientIDFromAuthRequest(authReq)
	if !svc.appAllowsPersonCreateTenant(ctx, clientID) {
		glog.Warnf(ctx, "[oidcAuthSvc.RegisterPerson] app disallows person register, clientID:%s, req:%s", clientID, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthTenantRegisterNotAllowedError)
	}

	passwordHash, err := gcrypto.GeneratePasswordHash(req.Password)
	if err != nil {
		glog.Errorf(ctx, "[oidcAuthSvc.RegisterPerson] hash password fail, err:%v", err)
		return nil, code.GetError(code.PasswordHashError)
	}

	var personEntity *model.PersonEntity
	personCreated := false
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		p, created, fErr := person.FindOrCreate(ctx, tx, &person.FindOrCreateReq{
			Username:          req.Username,
			PrimaryEmail:      req.PrimaryEmail,
			PrimaryPhone:      req.PrimaryPhone,
			PasswordEncrypted: passwordHash,
			PasswordMethod:    model.PasswordMethodBcrypt,
			Name:              req.Name,
			CreatedBy:         "",
		})
		if fErr != nil {
			return fErr
		}
		personEntity = p
		personCreated = created
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, gorm.ErrDuplicatedKey) {
			return nil, svcResolvePersonConflict(svc.db, ctx, req)
		}
		glog.Errorf(ctx, "[oidcAuthSvc.RegisterPerson] person find-or-create fail, err:%v, req:%s", txErr, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthRegisterFailedError)
	}

	// C1：已存在的 person 不通过注册免密绑定——要求走密码登录（/oidc/login）。
	// 否则攻击者以任意密码复用他人 person 即可冒用其身份。已存在时不得
	// 返回既有租户、不得绑定 authRequest、不得进入选租户/建租户。
	if !personCreated {
		return &dtooidc.RegisterPersonResp{
			PersonID:              personEntity.ID,
			RequiresPasswordLogin: true,
		}, nil
	}

	tenants, tErr := svc.authSvc.TenantsForPerson(ctx, personEntity.ID)
	// 零租户 person（无任何租户成员）查询返回 UserNotExistError：注册语境下视为空租户列表，
	// 走 AllowPersonCreateTenant 建租户流程，而非注册失败。兼容既有 listPersonTenants 契约。
	if tErr != nil && !gerror.IsCode(tErr, code.UserNotExistError) {
		glog.Errorf(ctx, "[oidcAuthSvc.RegisterPerson] TenantsForPerson fail, err:%v, personID:%s", tErr, personEntity.ID)
		return nil, code.GetError(code.AuthRegisterFailedError)
	}
	if cErr := svc.provider.Storage.CompleteAuthRequest(ctx, req.AuthRequestID,
		oidcop.BuildSubject(personEntity.ID), time.Now(), []string{"pwd"}, "", "", false); cErr != nil {
		return nil, mapAuthRequestError(cErr)
	}

	allowCreate := svc.appAllowsPersonCreateTenant(ctx, clientID) && len(tenants) == 0
	return &dtooidc.RegisterPersonResp{
		PersonID:                personEntity.ID,
		RequiresTenantSelection: len(tenants) > 0,
		Tenants:                 tenants,
		AllowPersonCreateTenant: allowCreate,
	}, nil
}

// svcResolvePersonConflict 并发唯一冲突时回查哪个标识已存在，返回对应错误码。
func svcResolvePersonConflict(db gormdao.DBGetter, ctx context.Context, req *dtooidc.RegisterPersonReq) error {
	personDao := dao.NewPersonDao(dao.WithDBGetter(db))
	if req.Username != "" {
		if p, qErr := personDao.GetByCond(ctx, &dao.PersonCond{Username: req.Username}); qErr == nil && p != nil && p.ID != "" {
			return code.GetError(code.UsernameAlreadyExistsError)
		}
	}
	if req.PrimaryEmail != "" {
		if p, qErr := personDao.GetByCond(ctx, &dao.PersonCond{PrimaryEmail: req.PrimaryEmail}); qErr == nil && p != nil && p.ID != "" {
			return code.GetError(code.EmailAlreadyExistsError)
		}
	}
	if req.PrimaryPhone != "" {
		if p, qErr := personDao.GetByCond(ctx, &dao.PersonCond{PrimaryPhone: req.PrimaryPhone}); qErr == nil && p != nil && p.ID != "" {
			return code.GetError(code.PhoneAlreadyExistsError)
		}
	}
	return code.GetError(code.AuthRegisterFailedError)
}

// CreateTenant 为 OIDC 流程内已注册、零租户且应用允许的 person 开通租户并自任 owner。
// 仅建 person+tenant+owner 成员；认证收尾（complete + 发 code + SSO 会话）由前端调 selectTenant 完成。
// I1：createTenant 无幂等、不置 done，同一 authRequest 可被重复调用批量建多个租户，但这是
// 新建 person 的自建动作（C1 修复后仅新建 person 可达此），非跨用户/冒用风险，判定可接受。
func (svc *oidcAuthSvc) CreateTenant(ctx context.Context, req *dtooidc.CreateTenantReq) (*dtooidc.CreateTenantResp, error) {
	authReq, err := svc.provider.Storage.AuthRequestByID(ctx, req.AuthRequestID)
	if err != nil {
		return nil, mapAuthRequestError(err)
	}
	if authReq.Done() {
		return nil, code.GetError(code.OIDCSessionNotFound)
	}
	personID, perr := oidcop.ParseSubject(authReq.GetSubject())
	if perr != nil {
		return nil, code.GetError(code.OIDCSessionNotFound)
	}
	clientID := clientIDFromAuthRequest(authReq)
	if !svc.appAllowsPersonCreateTenant(ctx, clientID) {
		glog.Warnf(ctx, "[oidcAuthSvc.CreateTenant] app disallows tenant create, clientID:%s, req:%s", clientID, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthTenantRegisterNotAllowedError)
	}
	tenants, tErr := svc.authSvc.TenantsForPerson(ctx, personID)
	// 零租户 person（无任何租户成员）查询返回 UserNotExistError：建租户语境下视为
	// 尚未加入任何租户（len(tenants)==0），放行继续建租户，而非注册失败。
	if tErr != nil && !gerror.IsCode(tErr, code.UserNotExistError) {
		glog.Errorf(ctx, "[oidcAuthSvc.CreateTenant] TenantsForPerson fail, err:%v", tErr)
		return nil, code.GetError(code.AuthRegisterFailedError)
	}
	if len(tenants) > 0 {
		return nil, code.GetError(code.AlreadyJoinedError)
	}

	tenantCode := strings.TrimSpace(req.TenantCode)
	if tenantCode == "" {
		// 与平台建租户共用同一编码规则（pkg/core/tenant.GenerateCode）：t_<12 位随机 hex>
		generatedCode, cErr := tenant.GenerateCode()
		if cErr != nil {
			glog.Errorf(ctx, "[oidcAuthSvc.CreateTenant] generate tenant code fail, err:%v, req:%s", cErr, gutil.ToJsonString(req))
			return nil, code.GetError(code.AuthRegisterFailedError)
		}
		tenantCode = generatedCode
	}

	var tenantEntity *model.TenantEntity
	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		// 建租户 + 内置管理员（即当前登录自然人，沿用其既有密码）+ 租户自服务权限开通：
		// 与平台侧建租户共用同一实现（pkg/core/tenant.CreateTenantWithBuiltinAdmin），
		// owner 同样打 builtin 来源标记，使"平台重置内置管理员密码"的兜底路径对自助租户同样可用（D5）。
		result, cErr := tenant.CreateTenantWithBuiltinAdmin(ctx, tx, &tenant.CreateTenantWithBuiltinAdminReq{
			Tenant: &tenant.CreateWithRootDeptReq{
				Code:      tenantCode,
				Name:      req.TenantName,
				Type:      model.TenantTypeCustomer,
				CreatedBy: personID,
			},
			AdminUser: &user.CreateReq{
				PersonID:  personID,
				CreatedBy: personID,
			},
		})
		if cErr != nil {
			return cErr
		}
		tenantEntity = result.Tenant
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, gorm.ErrDuplicatedKey) {
			glog.Warnf(ctx, "[oidcAuthSvc.CreateTenant] tenant code duplicate, req:%s", gutil.ToJsonString(req))
			return nil, code.GetError(code.AuthRegisterFailedError)
		}
		glog.Errorf(ctx, "[oidcAuthSvc.CreateTenant] transaction fail, err:%v, req:%s", txErr, gutil.ToJsonString(req))
		return nil, code.GetError(code.AuthRegisterFailedError)
	}

	return &dtooidc.CreateTenantResp{
		TenantID: tenantEntity.ID,
		PersonID: personID,
	}, nil
}

// LoginConfig 登录页前置查询应用策略（是否允许自助注册/创建租户、生效登录方式）。
// 供登录页在渲染前决定是否展示"注册账号"入口；仅读 OIDC 协议态与应用策略，
// 不改变任何状态。登录方式与 /oidc/login 同源（loginmethod.Resolve：应用级 ∩ D 租户级），
// 自助注册/建租户判定链与 RegisterPerson/CreateTenant 同源，保证 UI 判断与门禁一致。
func (svc *oidcAuthSvc) LoginConfig(ctx context.Context, authRequestID string) (*dtooidc.OIDCLoginConfigResp, error) {
	authReq, err := svc.provider.Storage.AuthRequestByID(ctx, authRequestID)
	if err != nil {
		return nil, mapAuthRequestError(err)
	}
	if authReq.Done() {
		return nil, code.GetError(code.OIDCSessionNotFound)
	}
	// 与 CompleteLogin 同款票据 issuer 绑定：防止跨 Host/issuer 查询策略拿到错误（或过宽）的
	// loginMethods / 品牌 / 自助注册策略。
	if !svc.authRequestIssuerBound(ctx, authReq) {
		glog.Warnf(ctx, "[oidcAuthSvc.LoginConfig] auth request issuer mismatch, authRequestID:%s", authRequestID)
		return nil, code.GetError(code.OIDCSessionNotFound)
	}
	clientID := clientIDFromAuthRequest(authReq)
	resp := &dtooidc.OIDCLoginConfigResp{}
	loginPolicy, policyErr := svc.resolveLoginPolicy(ctx, clientID)
	if policyErr != nil {
		// 登录方式无法求值时必须 fail-closed（不能把未解析误当成"全部允许"下发登录页）。
		glog.Errorf(ctx, "[oidcAuthSvc.LoginConfig] resolve login method policy fail, clientID:%s, err:%v", clientID, policyErr)
		return nil, code.GetError(code.OIDCServerError)
	}
	resp.LoginMethods = loginPolicy.Allowed
	if appEntity := loginPolicy.Application; appEntity != nil {
		resp.AppName = appEntity.Name
		resp.AppLogoURL = appEntity.LogoURL
		resp.AppHomepageURL = appEntity.HomepageURL
		resp.AllowPersonCreateTenant = application.AllowsPersonCreateTenant(appEntity)
	}
	return resp, nil
}
