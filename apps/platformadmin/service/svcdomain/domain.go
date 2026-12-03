package svcdomain

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/platformadmin/dto/dtodomain"
	"github.com/morehao/ark-iam/pkg/code"
	tenantcore "github.com/morehao/ark-iam/pkg/core/tenant"
	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/core/tenantdomain"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/hostroutecache"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
)

// DomainSvc 域名管理（平台端）。动作端点（verify/tls-ready/activate/disable/retire/enable/release）
// 编排 pkg/core/tenantdomain 状态机；Create/PageList/Detail/Delete 为平台代租户管理入口。
// 不提供通用 PUT 改 domain/role/usage/status（改名=退役+新登记，状态只走动作端点）。
type DomainSvc interface {
	Create(ctx context.Context, req *dtodomain.DomainCreateReq) (*dtodomain.DomainCreateResp, error)
	PageList(ctx context.Context, req *dtodomain.DomainPageListReq) (*dtodomain.DomainPageListResp, error)
	Detail(ctx context.Context, req *dtodomain.DomainDetailReq) (*dtodomain.DomainDetailResp, error)
	Delete(ctx context.Context, req *dtodomain.DomainDeleteReq) error

	Verify(ctx context.Context, req *dtodomain.DomainVerifyReq) (*dtodomain.DomainActionResp, error)
	TLSReady(ctx context.Context, req *dtodomain.DomainTLSReadyReq) (*dtodomain.DomainActionResp, error)
	Activate(ctx context.Context, req *dtodomain.DomainActivateReq) (*dtodomain.DomainActionResp, error)
	Disable(ctx context.Context, req *dtodomain.DomainDisableReq) (*dtodomain.DomainActionResp, error)
	Enable(ctx context.Context, req *dtodomain.DomainEnableReq) (*dtodomain.DomainActionResp, error)
	Retire(ctx context.Context, req *dtodomain.DomainRetireReq) (*dtodomain.DomainActionResp, error)
	Release(ctx context.Context, req *dtodomain.DomainReleaseReq) (*dtodomain.DomainActionResp, error)
	// SwitchPrimaryDomain 原子切主域（v3 §5.9 S11）：把目标 primary 切成租户当前主域，旧域退出签发。
	SwitchPrimaryDomain(ctx context.Context, req *dtodomain.DomainSwitchPrimaryReq) (*dtodomain.DomainActionResp, error)
}

type domainSvc struct {
	db       gormdao.DBGetter
	basePath string // 部署挂载前缀（空或 /iam），派生 issuer 用；保留字段，当前恒为空串（D issuer 无路径前缀）
	// prober 是就绪实测探针（边缘/数据面产出）；nil 时 TLSReady fail-closed 拒绝推进（B6 门禁）。
	// 真实实现在边缘/部署侧，测试注入 fake。
	prober domainauto.Prober
	// maxTokenTTL 是 token 最大生命周期安全上界（S11 旧 issuer 只读窗口 Emax 用）。
	maxTokenTTL time.Duration
}

var _ DomainSvc = (*domainSvc)(nil)

func NewDomainSvc(db gormdao.DBGetter) DomainSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &domainSvc{db: db, maxTokenTTL: 24 * time.Hour}
}

// SetReadinessProber 注入就绪实测探针（真实实现在边缘/部署侧；未注入则 TLSReady fail-closed）。
func (svc *domainSvc) SetReadinessProber(p domainauto.Prober) { svc.prober = p }

// newTx 构造 tenantdomain.Tx（在调用方事务内）。
func (svc *domainSvc) tx(db *gorm.DB, targetTenantID, operator string) *tenantdomain.Tx {
	return &tenantdomain.Tx{DB: db, TenantID: targetTenantID, Operator: operator, BasePath: svc.basePath, MaxTokenTTL: svc.maxTokenTTL}
}

// mapDomainErr 把领域哨兵映射为功能级错误码（101207–101213 / 通用域错误）。
func mapDomainErr(err error, fallback int) error {
	switch {
	case err == nil:
		return nil
	case err == tenantdomain.ErrDomainNotExist:
		return code.GetError(code.DomainNotExistError)
	case err == tenantdomain.ErrTenantNotExist, err == tenantdomain.ErrTenantStatusInvalid:
		return code.GetError(code.DomainTenantSuspendedError)
	case err == tenantdomain.ErrInvalidTransition:
		return code.GetError(code.DomainStatusInvalidError)
	case err == tenantdomain.ErrPrimaryUsageInvalid:
		return code.GetError(code.DomainStatusInvalidError)
	case err == tenantdomain.ErrAlreadyActivePrimary, err == tenantdomain.ErrConflict:
		return code.GetError(code.DomainStatusInvalidError)
	case err == tenantdomain.ErrTargetMismatch:
		return code.GetError(code.DomainIssuerTierMismatchError)
	case err == tenantdomain.ErrTargetNotActive:
		return code.GetError(code.DomainStatusInvalidError)
	case err == tenantdomain.ErrReferencedByAlias:
		return code.GetError(code.DomainReservedError)
	case err == tenantdomain.ErrReleaseNotDue:
		return code.GetError(code.DomainStatusInvalidError)
	case err == tenantdomain.ErrHostOwnedByOther:
		return code.GetError(code.DomainHostOwnedByOtherError)
	case err == tenantdomain.ErrHostFrozen:
		return code.GetError(code.DomainHostFrozenError)
	case err == tenantdomain.ErrSwitchTargetNotReady, err == tenantdomain.ErrSwitchNoCurrentPrimary,
		errors.Is(err, tenantdomain.ErrReceiptRejected):
		return code.GetError(code.DomainStatusInvalidError)
	case errors.Is(err, tenantdomain.ErrReceiptRejected),
		errors.Is(err, domainauto.ErrReceiptStale),
		errors.Is(err, domainauto.ErrReceiptMismatch),
		errors.Is(err, domainauto.ErrReceiptNoEntry),
		errors.Is(err, domainauto.ErrReceiptEntryBad):
		return code.GetError(code.DomainVerifyError)
	default:
		return code.GetError(fallback)
	}
}

// runAction 在事务内执行一个域名动作，提交后清 host 缓存（返回的 hosts）。
func (svc *domainSvc) runAction(ctx context.Context, targetTenantID, operator string,
	fn func(tx *tenantdomain.Tx) ([]string, error)) error {
	var hosts []string
	txErr := svc.db(ctx).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		h, err := fn(svc.tx(tx, targetTenantID, operator))
		if err != nil {
			return err
		}
		hosts = h
		return nil
	})
	if txErr != nil {
		if mapped := mapDomainErr(txErr, code.DomainUpdateError); mapped != nil {
			// 已知领域错误按映射返回；未知系统错误记日志并返回 fallback
			if isDomainSentinel(txErr) {
				return mapped
			}
		}
		glog.Errorf(ctx, "[svcdomain] action tx fail, err:%v", txErr)
		return mapDomainErr(txErr, code.DomainUpdateError)
	}
	invalidateHosts(ctx, hosts)
	return nil
}

func isDomainSentinel(err error) bool {
	switch err {
	case tenantdomain.ErrDomainNotExist, tenantdomain.ErrTenantNotExist, tenantdomain.ErrTenantStatusInvalid,
		tenantdomain.ErrInvalidTransition, tenantdomain.ErrPrimaryUsageInvalid, tenantdomain.ErrAlreadyActivePrimary,
		tenantdomain.ErrConflict, tenantdomain.ErrTargetMismatch, tenantdomain.ErrTargetNotActive,
		tenantdomain.ErrReferencedByAlias, tenantdomain.ErrReleaseNotDue:
		return true
	}
	return false
}

// invalidateHosts 提交后使 host 路由缓存失效（v3 §5.2）。
// 生效点由主库权威 domain_epoch 保证：写动作已与 epoch 同事务 +1，读侧按 epoch 拒旧决策，
// 因此本失效只是「尽快让缓存失效」的加速，通知失败不改生效点。钩子由组合根注入。
func invalidateHosts(ctx context.Context, hosts []string) {
	for _, h := range hosts {
		hostroutecache.Invalidate(h)
	}
}

// tenantFromCtx 取本请求作用域的租户（平台代租户操作时用 req.TenantID）。
func targetTenant(ctx context.Context, tenantID string) string {
	if tenantID != "" {
		return tenantID
	}
	return dbclient.TenantIDFromContext(ctx)
}

func normalizeHost(h string) string {
	return tenantdomain.NormalizeHost(h)
}

// Create 创建 draft 域名（平台代租户）。校验角色/用途；D alias/email 必须带 target（解析为同租户 primary）。
func (svc *domainSvc) Create(ctx context.Context, req *dtodomain.DomainCreateReq) (*dtodomain.DomainCreateResp, error) {
	tenantID := normalizeTenant(req.TenantID)
	if tenantID == "" {
		return nil, code.GetError(code.DomainTenantSuspendedError)
	}
	domain := normalizeHost(req.Domain)
	if domain == "" || len(domain) > 256 {
		return nil, code.GetError(code.DomainFormatInvalidError)
	}
	if req.DomainRole != model.DomainRolePrimary && req.DomainRole != model.DomainRoleAlias && req.DomainRole != model.DomainRoleDiscovery {
		return nil, code.GetError(code.DomainRoleInvalidError)
	}
	if !validUsage(req.DomainUsage) {
		return nil, code.GetError(code.DomainStatusInvalidError)
	}
	// v3 §5.8：discovery（纯邮箱发现）与 usage 的约束——email 只允许 discovery；
	// discovery 必须是 email、禁设 TargetDomainID、禁发 binding、不派生 issuer。
	if req.DomainRole == model.DomainRoleDiscovery && req.DomainUsage != model.DomainUsageEmail {
		return nil, code.GetError(code.DomainStatusInvalidError)
	}
	if req.DomainUsage == model.DomainUsageEmail && req.DomainRole != model.DomainRoleDiscovery {
		return nil, code.GetError(code.DomainStatusInvalidError) // 纯 email 只做 discovery
	}
	if req.DomainRole == model.DomainRolePrimary && req.DomainUsage == model.DomainUsageEmail {
		return nil, code.GetError(code.DomainStatusInvalidError) // primary 必须 login/both
	}
	if req.DomainRole == model.DomainRoleDiscovery && req.TargetDomain != "" {
		return nil, code.GetError(code.DomainStatusInvalidError) // discovery 禁设跳转目标
	}

	// 目标租户必须存在且未删除（iam_tenant 是 skip 表，CrossTenant 查）。
	var tn model.TenantEntity
	if err := svc.db(ctx).WithContext(dbclient.CrossTenantContext(ctx)).
		Where("id = ? AND deleted_at IS NULL", tenantID).First(&tn).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, code.GetError(code.DomainTenantSuspendedError)
		}
		glog.Errorf(ctx, "[svcdomain.Create] load tenant fail, err:%v", err)
		return nil, code.GetError(code.DomainCreateError)
	}

	tenantCtx := dbclient.ExplicitTenantContext(ctx, tenantID)
	repo := dao.NewDomainDao(dao.WithDBGetter(svc.db))

	// 解析 target（alias/email 必填）：targetDomain 是 host，服务端解析为同租户 primary 行 id。
	targetDomainID := ""
	if req.DomainRole == model.DomainRoleAlias {
		if req.TargetDomain == "" {
			return nil, code.GetError(code.DomainIssuerTierMismatchError)
		}
		primary, err := repo.GetByTenantAndDomain(tenantCtx, tenantID, normalizeHost(req.TargetDomain))
		if err != nil {
			glog.Errorf(ctx, "[svcdomain.Create] resolve target fail, err:%v", err)
			return nil, code.GetError(code.DomainCreateError)
		}
		if primary == nil || primary.DomainRole != model.DomainRolePrimary {
			return nil, code.GetError(code.DomainIssuerTierMismatchError)
		}
		targetDomainID = primary.ID
	}

	method := req.VerificationMethod
	if method == "" {
		method = model.DomainVerificationManual
	}
	// C3：建域即占用 host，按历史归属判定——曾发布给其他租户的 host 拒绝重登记（跨租户复用）。
	// 归属冻结（历史不明/冲突）同样 fail-closed；从未发布则允许首次登记。
	verdict, _, oerr := dao.NewDomainOwnershipDao(dao.WithDBGetter(svc.db)).
		AssertOwnedBy(ctx, model.DomainOwnershipScopeHost, domain, tenantID)
	if oerr != nil {
		glog.Errorf(ctx, "[svcdomain.Create] ownership check fail, domain:%s, err:%v", domain, oerr)
		return nil, code.GetError(code.DomainCreateError)
	}
	switch verdict {
	case dao.OwnershipRejectedOtherTenant:
		return nil, code.GetError(code.DomainHostOwnedByOtherError)
	case dao.OwnershipRejectedFrozen:
		return nil, code.GetError(code.DomainHostFrozenError)
	}
	entity := &model.DomainEntity{
		TenantID:           tenantID,
		Domain:             domain,
		DomainRole:         req.DomainRole,
		DomainUsage:        req.DomainUsage,
		TargetDomainID:     targetDomainID,
		Status:             model.DomainStatusDraft,
		VerificationMethod: method,
		CreatedBy:          req.Operator.UserID,
		UpdatedBy:          req.Operator.UserID,
	}
	if err := repo.Insert(tenantCtx, entity); err != nil {
		glog.Errorf(ctx, "[svcdomain.Create] insert fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.DomainCreateError)
	}
	return &dtodomain.DomainCreateResp{ID: entity.ID}, nil
}

func validUsage(u model.DomainUsage) bool {
	return u == model.DomainUsageLogin || u == model.DomainUsageEmail || u == model.DomainUsageBoth
}

func normalizeTenant(t string) string { return strings.TrimSpace(t) }

func (svc *domainSvc) PageList(ctx context.Context, req *dtodomain.DomainPageListReq) (*dtodomain.DomainPageListResp, error) {
	tenantID := dbclient.TenantIDFromContext(ctx)
	if req.TenantID != "" {
		tenantID = req.TenantID
	}
	cond := &dao.DomainCond{
		BaseCond:    &gormdao.BaseCond{Page: req.Page, PageSize: req.PageSize},
		TenantID:    tenantID,
		Domain:      req.Domain,
		Status:      req.Status,
		DomainRole:  req.DomainRole,
		DomainUsage: req.DomainUsage,
	}
	repo := dao.NewDomainDao(dao.WithDBGetter(svc.db))
	scopeCtx := ctx
	if req.TenantID != "" {
		scopeCtx = dbclient.ExplicitTenantContext(ctx, req.TenantID)
	}
	list, total, err := repo.GetPageListByCond(scopeCtx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svcdomain.PageList] GetPageListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.DomainGetPageListError)
	}
	items := make([]dtodomain.DomainPageListItem, 0, len(list))
	for _, v := range list {
		items = append(items, dtodomain.DomainPageListItem{
			ID: v.ID, TenantID: v.TenantID, Domain: v.Domain, DomainRole: v.DomainRole,
			DomainUsage: v.DomainUsage, Status: v.Status,
			CreatedAt: v.CreatedAt.Unix(), UpdatedAt: v.UpdatedAt.Unix(),
		})
	}
	return &dtodomain.DomainPageListResp{List: items, Total: total}, nil
}

func (svc *domainSvc) Detail(ctx context.Context, req *dtodomain.DomainDetailReq) (*dtodomain.DomainDetailResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	_ = scopeCtx
	resp := &dtodomain.DomainDetailResp{
		ID: entity.ID, TenantID: entity.TenantID, Domain: entity.Domain, DomainRole: entity.DomainRole,
		DomainUsage: entity.DomainUsage, TargetDomainID: entity.TargetDomainID, Status: entity.Status,
		VerificationMethod: entity.VerificationMethod, RetireReason: entity.RetireReason,
		ReleaseApproval: entity.ReleaseApproval,
		CreatedAt:       entity.CreatedAt.Unix(), UpdatedAt: entity.UpdatedAt.Unix(),
	}
	if entity.VerifiedAt != nil {
		resp.VerifiedAt = ptr(entity.VerifiedAt.Unix())
	}
	if entity.TLSReadyAt != nil {
		resp.TLSReadyAt = ptr(entity.TLSReadyAt.Unix())
	}
	if entity.RetiredAt != nil {
		resp.RetiredAt = ptr(entity.RetiredAt.Unix())
	}
	if entity.ReleasedAt != nil {
		resp.ReleasedAt = ptr(entity.ReleasedAt.Unix())
	}
	return resp, nil
}

func ptr(v int64) *int64 { return &v }

// load 加载域名行：始终以 domainID（path 唯一 ID 源）跨租户反查，再用该行自身 tenant_id 重建
// 目标租户作用域，供后续动作写入。
//
// 为什么不能按请求作用域直接查：域名动作端点仅由平台管理员经 platformadmin 触发（tenantadmin
// 不暴露域名端点），而平台 admin 的 access token 携带的是「平台租户」作用域（见
// pkg/middleware/oidc_auth.go setOIDCContext）。若按 TenantIDFromContext 作用域 GetByID，就会
// 在「平台租户」里找客户租户的域名 → 永远查不到（运行态复现：101203 域名不存在；单测因夹具用
// AllScope 未覆盖真实作用域故为绿）。域名的归属租户只能由 domainID 这一全局主键反查得出，
// 与 svcapplicationclient.resolveWriteTenantScope 由 app_id 反查 owner_tenant 同源。
func (svc *domainSvc) load(ctx context.Context, domainID string) (context.Context, *model.DomainEntity, error) {
	crossCtx := dbclient.CrossTenantContext(ctx)
	entity, err := dao.NewDomainDao(dao.WithDBGetter(svc.db)).GetByID(crossCtx, domainID)
	if err != nil {
		glog.Errorf(ctx, "[svcdomain.load] cross GetByID fail, err:%v", err)
		return nil, nil, code.GetError(code.DomainDetailError)
	}
	if entity == nil {
		return nil, nil, code.GetError(code.DomainNotExistError)
	}
	return dbclient.ExplicitTenantContext(ctx, entity.TenantID), entity, nil
}

func (svc *domainSvc) Delete(ctx context.Context, req *dtodomain.DomainDeleteReq) error {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return err
	}
	// 取消/删除未上线域名，交 tenantdomain.CancelDelete（校验未 active + 无未 released alias 引用）。
	return svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.CancelDelete(ctx, entity.ID, time.Now())
	}, code.DomainDeleteError)
}

// runActionOnLoaded 在已解析出 tenant 作用域后跑动作。
func (svc *domainSvc) runActionOnLoaded(ctx context.Context, scopeCtx context.Context, entity *model.DomainEntity,
	operator string, fn func(tx *tenantdomain.Tx) ([]string, error), fallback int) error {
	var hosts []string
	txErr := svc.db(ctx).WithContext(scopeCtx).Transaction(func(tx *gorm.DB) error {
		h, e := fn(svc.tx(tx, entity.TenantID, operator))
		if e != nil {
			return e
		}
		hosts = h
		return nil
	})
	if txErr != nil {
		if !isDomainSentinel(txErr) {
			glog.Errorf(ctx, "[svcdomain] action tx fail, err:%v", txErr)
		}
		return mapDomainErr(txErr, fallback)
	}
	invalidateHosts(ctx, hosts)
	return nil
}

func actionResp(domainID string) (*dtodomain.DomainActionResp, error) {
	return &dtodomain.DomainActionResp{DomainID: domainID}, nil
}

func (svc *domainSvc) Verify(ctx context.Context, req *dtodomain.DomainVerifyReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	method := req.Method
	if method == "" {
		method = model.DomainVerificationManual
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.Verify(ctx, entity.ID, method, req.Token, time.Now())
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

func (svc *domainSvc) TLSReady(ctx context.Context, req *dtodomain.DomainTLSReadyReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	// B6 门禁：人工端点不绕过实测回执——无探针则 fail-closed 拒绝推进。
	if svc.prober == nil {
		glog.Errorf(ctx, "[svcdomain.TLSReady] readiness prober not configured, refuse to advance, domain:%s", req.DomainID)
		return nil, code.GetError(code.DomainVerifyError)
	}
	// 当前权威配置代次：主库直读 iam_tenant.domain_epoch（不读缓存/不反推）。
	epochTx := &tenantdomain.Tx{DB: svc.db(ctx), TenantID: entity.TenantID, Operator: req.Operator.UserID}
	epoch, err := epochTx.CurrentEpoch(ctx)
	if err != nil {
		glog.Errorf(ctx, "[svcdomain.TLSReady] load current epoch fail, err:%v, domain:%s", err, req.DomainID)
		return nil, code.GetError(code.DomainUpdateError)
	}
	now := time.Now()
	receipt, err := domainauto.ProbeReadiness(ctx, svc.prober, domainauto.ReadyRequest{
		DomainRecordID: entity.ID,
		NormalizedHost: tenantdomain.NormalizeHost(entity.Domain),
		TenantID:       entity.TenantID,
		CurrentEpoch:   epoch,
	}, now)
	if err != nil {
		glog.Errorf(ctx, "[svcdomain.TLSReady] probe readiness fail, err:%v, domain:%s", err, req.DomainID)
		return nil, mapDomainErr(err, code.DomainVerifyError)
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.ConsumeReadinessReceipt(ctx, entity.ID, *receipt, epoch, now)
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

func (svc *domainSvc) Activate(ctx context.Context, req *dtodomain.DomainActivateReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		hosts, e := tx.Activate(ctx, entity.ID)
		if e != nil {
			return nil, e
		}
		// primary 激活成功即命中 D 租户上线：同事务创建 D console client 并回填 binding
		// （见 docs/design/system-design.md §5.9）。仅 primary 需此收尾。
		if entity.DomainRole == model.DomainRolePrimary {
			if e := svc.activateDedicatedConsole(ctx, tx, tx.TenantID, entity.Domain, req.Operator.UserID); e != nil {
				return nil, e
			}
		}
		return hosts, nil
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

// SwitchPrimaryDomain 原子切主域（v3 §5.9 S11）：持租户写锁、同事务降旧升新+重指向 alias+
// 切 issuer+binding+C3 归属+epoch（核心逻辑在 tenantdomain.SwitchPrimaryDomain）。
// 提交后失效所有受影响 host 的缓存。**不提供 demotePrimary**。
func (svc *domainSvc) SwitchPrimaryDomain(ctx context.Context, req *dtodomain.DomainSwitchPrimaryReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	var result *tenantdomain.SwitchResult
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		r, e := tx.SwitchPrimaryDomain(ctx, entity.ID)
		if e != nil {
			return nil, e
		}
		result = r
		return r.AffectedHosts, nil
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	glog.Infof(ctx, "[svcdomain.SwitchPrimaryDomain] switched tenant:%s old:%s(%s) -> new:%s(%s)",
		entity.TenantID, result.OldPrimaryID, result.OldHost, result.NewPrimaryID, result.NewHost)
	return actionResp(entity.ID)
}


//   - 创建 D console client（code=tenant_console，app=tenant_admin 内置应用，issuer=D issuer，
//     tenant_id=D 租户；写作用域显式 ExplicitTenantContext(targetTenantID)——这是对
//     “client.tenant_id==app.owner_tenant_id” 的显式例外，见 docs/design/system-design.md §5.9）；
//   - 回填该租户 tenant-kind binding 的 client_id/issuer/audience/redirect_uri。
//
// 之后 binding 才满足 enable 前置（issuer/client 齐全），由独立动作 POST /console-bindings/{id}/enable 启用。
// audience 取 D client_id(tenant_console)：D 控制台令牌默认 aud=client_id（无 RFC 8707 resource），
// 与 tenant 组中间件按 binding.audience 校验保持一致。
func (svc *domainSvc) activateDedicatedConsole(ctx context.Context, tx *tenantdomain.Tx, tenantID, primaryHost, operator string) error {
	clientCode := model.SeedDedicatedConsoleClientCode // tenant_console
	issuer := tenantdomain.DeriveIssuer(primaryHost, tx.BasePath)

	// 1) 定位内置 tenant_admin 应用（应用表是 skip 表，跨租户按 seed_key 读）。
	app, aerr := dao.NewApplicationDao(dao.WithDBGetter(svc.db)).GetByCond(
		dbclient.CrossTenantContext(ctx), &dao.ApplicationCond{SeedKey: tenantcore.ProvisionAppSeedKey})
	if aerr != nil {
		glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] load tenant_admin app fail, err:%v, tenantID:%s", aerr, tenantID)
		return code.GetError(code.DomainUpdateError)
	}
	if app == nil || app.ID == "" {
		glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] tenant_admin app not found, tenantID:%s", tenantID)
		return code.GetError(code.DomainUpdateError)
	}

	// 2) 幂等创建 D console client（同 Host 重登记/重复调用不重复建）。
	tenantCtx := dbclient.ExplicitTenantContext(ctx, tenantID)
	clientDao := dao.NewApplicationClientDao(dao.WithDBGetter(svc.db))
	existing, cerr := clientDao.GetByCond(tenantCtx, &dao.ApplicationClientCond{TenantID: tenantID, Code: clientCode, Issuer: issuer})
	if cerr != nil {
		glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] query client fail, err:%v, tenantID:%s", cerr, tenantID)
		return code.GetError(code.DomainUpdateError)
	}
	if existing == nil || existing.ID == "" {
		// D 控制台前端复用租户台 SPA：授权回调走 /auth/callback（前端默认），兼容保留 /admin/callback；
		// 登出回跳走该域 /login（否则 end_session 带 post_logout_redirect_uri 会被 OP 判 invalid）。
		redirectURI := "https://" + primaryHost + "/auth/callback"
		adminRedirectURI := "https://" + primaryHost + "/admin/callback"
		logoutRedirectURI := "https://" + primaryHost + "/login"
		clientEntity := &model.ApplicationClientEntity{
			TenantID:                tenantID,
			AppID:                   app.ID,
			Code:                    clientCode,
			Issuer:                  issuer,
			Name:                    "租户管理控制台",
			RedirectURIs:            model.RedirectURIList{redirectURI, adminRedirectURI},
			PostLogoutRedirectURIs:  model.PostLogoutRedirectURIList{logoutRedirectURI},
			GrantTypes:              model.GrantTypeList{model.GrantTypeAuthorizationCode},
			ResponseTypes:           model.ResponseTypeList{model.ResponseTypeCode},
			TokenEndpointAuthMethod: model.TokenEndpointAuthMethodNone,
			RequirePKCE:             model.ClientPKCEPolicyEnable,
			DefaultScopes:           model.DefaultScopeList{model.ScopeOpenID, model.ScopeProfile, model.ScopeEmail},
			Source:                  model.ApplicationClientSourceBuiltin,
			Status:                  model.ApplicationClientStatusEnable,
			CreatedBy:               operator,
			UpdatedBy:               operator,
		}
		if ierr := clientDao.WithTx(tx.DB).Insert(tenantCtx, clientEntity); ierr != nil {
			glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] insert client fail, err:%v, tenantID:%s", ierr, tenantID)
			return code.GetError(code.DomainUpdateError)
		}
	}

	// 3) 回填该租户 tenant-kind binding（Host=primary）。
	bindings, berr := dao.NewConsoleBindingDao(dao.WithDBGetter(svc.db)).ListByTenant(ctx, tenantID)
	if berr != nil {
		glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] list bindings fail, err:%v, tenantID:%s", berr, tenantID)
		return code.GetError(code.DomainUpdateError)
	}
	redirectURI := "https://" + primaryHost + "/admin/callback"
	for i := range bindings {
		b := bindings[i]
		if b.Kind != model.ConsoleBindingKindTenant {
			continue
		}
		if _, uerr := dao.NewConsoleBindingDao(dao.WithDBGetter(svc.db)).BindClient(
			ctx, tx.DB, b.ID, tenantID, clientCode, issuer, clientCode, redirectURI, operator); uerr != nil {
			glog.Errorf(ctx, "[svcdomain.activateDedicatedConsole] bind client fail, err:%v, bindingID:%s", uerr, b.ID)
			return code.GetError(code.DomainUpdateError)
		}
	}
	return nil
}

func (svc *domainSvc) Disable(ctx context.Context, req *dtodomain.DomainDisableReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.Disable(ctx, entity.ID)
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

func (svc *domainSvc) Enable(ctx context.Context, req *dtodomain.DomainEnableReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.Enable(ctx, entity.ID)
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

func (svc *domainSvc) Retire(ctx context.Context, req *dtodomain.DomainRetireReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.Retire(ctx, entity.ID, req.Reason, time.Now())
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}

func (svc *domainSvc) Release(ctx context.Context, req *dtodomain.DomainReleaseReq) (*dtodomain.DomainActionResp, error) {
	scopeCtx, entity, err := svc.load(ctx, req.DomainID)
	if err != nil {
		return nil, err
	}
	err = svc.runActionOnLoaded(ctx, scopeCtx, entity, req.Operator.UserID, func(tx *tenantdomain.Tx) ([]string, error) {
		return tx.Release(ctx, entity.ID, req.ApprovalTicket, time.Now())
	}, code.DomainUpdateError)
	if err != nil {
		return nil, err
	}
	return actionResp(entity.ID)
}
