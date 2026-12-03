package tenantdomain

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// SwitchResult 是一次原子切主域的结果（供应用层提交后失效缓存/审计/旧验签窗口使用）。
type SwitchResult struct {
	OldPrimaryID  string
	OldHost       string
	OldIssuer     string
	NewPrimaryID  string
	NewHost       string
	NewIssuer     string
	AffectedHosts []string // 需提交后清缓存的所有 host（新旧 primary + 重指向的 alias）
}

// ErrSwitchTargetNotReady 目标域不满足切主域前置（须 active/tls_ready 且非旧自身）。
var ErrSwitchTargetNotReady = errors.New("tenantdomain: switch target not ready")

// ErrSwitchNoCurrentPrimary 当前无 active primary（异常态，拒绝切换）。
var ErrSwitchNoCurrentPrimary = errors.New("tenantdomain: no current active primary")

// SwitchPrimaryDomain 原子切换租户主域（v3 §5.9 S11，闸门③）。**不提供 demotePrimary**。
//
// 持租户写锁，锁内复核：当前 primary、目标域、C3 归属、B6 就绪回执（目标须 tls_ready）、
// 新旧不一致。**同事务**：先降旧（active→disabled，退出可签发、进入旧 issuer 只读验签态）→
// 后升新（tls_ready→active）→ 重指向全部受影响登录 alias（target 改指向新 primary）→
// 切 iam_tenant.issuer=新 → 旧 Host binding 置 disable、新 Host binding 置 enable（若存在）→
// 写新域 C3 归属 → 登录代次/domain_epoch +1。
//
// 提交态恰一个 active primary：DB 部分唯一索引保「至多一个」，事务内显式降旧升新保「至少一个」。
func (t *Tx) SwitchPrimaryDomain(ctx context.Context, newDomainID string) (*SwitchResult, error) {
	if _, err := t.lockTenantRow(ctx); err != nil {
		return nil, err
	}
	target, err := t.loadDomain(ctx, newDomainID)
	if err != nil {
		return nil, err
	}
	// 当前 active primary。
	cur, err := t.domainDao().WithTx(t.DB).GetListByCond(t.scope(ctx), &dao.DomainCond{
		TenantID: t.TenantID, DomainRole: model.DomainRolePrimary, Status: model.DomainStatusActive,
	})
	if err != nil {
		return nil, err
	}
	if len(cur) == 0 {
		return nil, ErrSwitchNoCurrentPrimary
	}
	old := cur[0]
	if old.ID == target.ID {
		return nil, ErrInvalidTransition // 目标已是当前主域
	}
	// 目标前置：必须 primary 角色、tls_ready、且未软删。
	if target.DomainRole != model.DomainRolePrimary || target.Status != model.DomainStatusTLSReady {
		return nil, ErrSwitchTargetNotReady
	}
	// B6：目标须有 5 分钟内、当前代次、全入口可认证的就绪回执（就绪实测门禁，不靠边缘自报）。
	epoch, err := t.CurrentEpoch(ctx)
	if err != nil {
		return nil, err
	}
	if err := assertFreshReadyReceipt(target, epoch, time.Now()); err != nil {
		return nil, err
	}
	newIssuer := DeriveIssuer(target.Domain, t.BasePath)
	// C3：新 host/issuer 归属必须允许本租户（曾发布给他人→拒）。
	if err := t.AssertOwnership(ctx, model.DomainOwnershipScopeHost, target.Domain); err != nil {
		return nil, err
	}
	if err := t.AssertOwnership(ctx, model.DomainOwnershipScopeIssuer, newIssuer); err != nil {
		return nil, err
	}

	// 先降旧（active→disabled）；旧 issuer 进入只读验签态（停签、保留公钥/域名至 Tend，由应用层维持）。
	if ok, err := t.domainDao().CompareAndSetStatusWithTx(t.scope(ctx), t.DB, old.ID, model.DomainStatusActive, model.DomainStatusDisabled,
		map[string]any{"updated_by": t.Operator}); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrConflict
	}
	// 后升新（tls_ready→active）。
	ok, err := t.domainDao().CompareAndSetStatusWithTx(t.scope(ctx), t.DB, target.ID, model.DomainStatusTLSReady, model.DomainStatusActive,
		map[string]any{"updated_by": t.Operator})
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrConflict
	}
	// 重指向全部受影响登录 alias（target → 新 primary）。
	repointed, err := t.repointAliases(ctx, old.ID, target.ID)
	if err != nil {
		return nil, err
	}
	// 切 iam_tenant.issuer=新 + 登录代次/domain_epoch +1（updateTenantIssuer 已 +1 epoch）。
	if err := t.updateTenantIssuer(ctx, newIssuer, model.TenantStatusActive); err != nil {
		return nil, err
	}
	// 旧 issuer 只读验签窗口：Emax = max(now + 最大 token TTL, 已记录 exp 高水位)，Tend = Emax + 30s。
	oldIssuer := DeriveIssuer(old.Domain, t.BasePath)
	if err := t.recordIssuerRetirement(ctx, old.Domain, oldIssuer, time.Now()); err != nil {
		return nil, err
	}
	// 新旧 Host binding：旧 disable、新 enable（存在才改；binding 启停在应用层同事务，见 svcdomain）。
	affected, err := t.swapHostBindings(ctx, old.Domain, target.Domain)
	if err != nil {
		return nil, err
	}
	// 写新域 C3 归属（host + issuer → 本租户），不可变、与「变可路由」原子。
	if err := t.recordPublishOwnership(ctx, target.Domain, newIssuer, time.Now()); err != nil {
		return nil, err
	}

	hosts := []string{old.Domain, target.Domain}
	hosts = append(hosts, repointed...)
	hosts = append(hosts, affected...)
	return &SwitchResult{
		OldPrimaryID: old.ID, OldHost: old.Domain, OldIssuer: DeriveIssuer(old.Domain, t.BasePath),
		NewPrimaryID: target.ID, NewHost: target.Domain, NewIssuer: newIssuer,
		AffectedHosts: hosts,
	}, nil
}

// assertFreshReadyReceipt 校验目标域有「5 分钟内 + 当前代次 + 全入口可认证」就绪回执（B6）。
func assertFreshReadyReceipt(d *model.DomainEntity, epoch int64, now time.Time) error {
	if d.ReadyReceiptAt == nil {
		return ErrReceiptRejected
	}
	if now.Sub(*d.ReadyReceiptAt) > domainauto.ReadinessMaxAge {
		return ErrReceiptRejected
	}
	if d.ReadyReceipt.ConfigEpoch != epoch {
		return ErrReceiptRejected
	}
	if len(d.ReadyReceipt.Entries) == 0 {
		return ErrReceiptRejected
	}
	return nil
}

// repointAliases 把指向 oldPrimaryID 的 active/disabled 登录 alias 重指向 newPrimaryID，返回其 host。
func (t *Tx) repointAliases(ctx context.Context, oldPrimaryID, newPrimaryID string) ([]string, error) {
	aliases, err := t.domainDao().WithTx(t.DB).GetListByCond(t.scope(ctx), &dao.DomainCond{
		TenantID: t.TenantID, TargetDomainID: oldPrimaryID,
	})
	if err != nil {
		return nil, err
	}
	var hosts []string
	for i := range aliases {
		a := aliases[i]
		if a.Status != model.DomainStatusActive && a.Status != model.DomainStatusDisabled {
			continue
		}
		if _, err := t.domainDao().UpdateFieldsWithTx(t.scope(ctx), t.DB, a.ID, map[string]any{
			"target_domain_id": newPrimaryID, "updated_by": t.Operator,
		}); err != nil {
			return nil, err
		}
		hosts = append(hosts, a.Domain)
	}
	return hosts, nil
}

// swapHostBindings 切新旧 primary 的 Host binding：旧 disable、新 enable（存在才改）。
func (t *Tx) swapHostBindings(ctx context.Context, oldHost, newHost string) ([]string, error) {
	bdaoC := dao.NewConsoleBindingDao()
	oldB, err := bdaoC.WithTxDB(t.DB).GetByHostAndKind(t.scope(ctx), oldHost, model.ConsoleBindingKindTenant)
	if err != nil {
		return nil, err
	}
	if oldB != nil && oldB.Status == model.ConsoleBindingStatusEnable {
		if err := bdaoC.WithTxDB(t.DB).UpdateStatus(t.scope(ctx), t.DB, oldB.ID, oldB.TenantID, model.ConsoleBindingStatusDisable, t.Operator); err != nil {
			return nil, err
		}
	}
	newB, err := bdaoC.WithTxDB(t.DB).GetByHostAndKind(t.scope(ctx), newHost, model.ConsoleBindingKindTenant)
	if err != nil {
		return nil, err
	}
	if newB != nil && newB.Status != model.ConsoleBindingStatusEnable {
		if err := bdaoC.WithTxDB(t.DB).UpdateStatus(t.scope(ctx), t.DB, newB.ID, newB.TenantID, model.ConsoleBindingStatusEnable, t.Operator); err != nil {
			return nil, err
		}
	}
	return []string{oldHost, newHost}, nil
}

// defaultMaxTokenTTL 是 token 生命周期缺省安全上界（无配置注入时的保守取值）。
const defaultMaxTokenTTL = 24 * time.Hour

// retirementClockTolerance 是 RP 验签时钟容差（Tend = Emax + 30s）。
const retirementClockTolerance = 30 * time.Second

// recordIssuerRetirement 在切换事务内写旧 issuer 只读验签窗口：
// Emax = max(切换时刻 + 最大tokenTTL, 已记录 exp 高水位)，Tend = Emax + 30s。
// 同时把 tenant 的 max_issued_exp 高水位抬到 Emax（供下次切换参考）。
func (t *Tx) recordIssuerRetirement(ctx context.Context, oldHost, oldIssuer string, now time.Time) error {
	// 读当前高水位（跨租户）。
	var high int64
	if err := t.DB.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.TenantEntity{}).
		Select("max_issued_exp").Where("id = ?", t.TenantID).Scan(&high).Error; err != nil {
		return err
	}
	ttl := t.MaxTokenTTL
	if ttl <= 0 {
		ttl = defaultMaxTokenTTL
	}
	emax := now.Add(ttl).Unix()
	if high > emax {
		emax = high
	}
	tend := time.Unix(emax, 0).Add(retirementClockTolerance)
	row := &model.DomainIssuerRetirementEntity{
		TenantID: t.TenantID, OldIssuer: oldIssuer, OldHost: oldHost,
		T0: now, Tend: tend, EmaxExp: emax,
	}
	if err := dao.NewDomainIssuerRetirementDao().InsertWithTx(ctx, t.DB, t.TenantID, row); err != nil {
		return err
	}
	// 抬高 max_issued_exp 高水位。
	return t.DB.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.TenantEntity{}).
		Where("id = ?", t.TenantID).
		Update("max_issued_exp", gorm.Expr("CASE WHEN max_issued_exp < ? THEN ? ELSE max_issued_exp END", emax, emax)).Error
}
