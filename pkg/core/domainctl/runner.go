// Package domainctl 承载域名自动化后台编排（v3 §5.1）：调度 `domainauto` 的
// ① DNS 归属校验（draft→verified）；② 只读就绪实测回执消费（verified→tls_ready 的自动触发）。
//
// 它是 IAM 侧「自动化调度」的载体；真实 DNS 查询经注入的 TXTResolver（直查权威 NS）、
// 就绪实测经注入的 Prober（边缘/数据面）。审计 actor 固定 `system:domainctl`。
//
// 边界：不含任何证书签发逻辑、不持有证书私钥（证书归边缘/部署侧）。
package domainctl

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/core/tenantdomain"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// SystemActor 是域控自动化推进的审计 actor（v3 §5.1）。
const SystemActor = "system:domainctl"

// Runner 执行一轮域名自动化推进。
type Runner struct {
	DB       *gorm.DB
	Resolver domainauto.TXTResolver
	// Prober 是就绪实测探针（边缘/数据面产出）。非 nil 时 RunReadinessOnce 会推进 verified→tls_ready。
	Prober domainauto.Prober
	// BasePath 部署挂载前缀（派生 issuer 用）。
	BasePath string
}

// VerifyResult 汇总一轮归属校验推进结果。
type VerifyResult struct {
	Scanned   int
	Advanced  int
	NoMatch   int
	GenErrors int
}

// ReadinessResult 汇总一轮就绪实测推进结果。
type ReadinessResult struct {
	Scanned  int
	Advanced int // verified→tls_ready
	NotReady int // 无有效回执/探测失败
}

// RunVerifyOnce 遍历全部 draft 登录域，逐个发挑战并轮询 `_iam-verify.<host>` TXT，
// 命中即推进 draft→verified。返回汇总。
//
// 每域在独立事务内：EnsureVerificationChallenge（写 token/挑战记录）→ 提交后轮询 → 另一事务 VerifyOwnership。
// 为简化与幂等：先跨租户扫 draft 行；对每行开事务，域作用域用其 tenant_id。
func (r *Runner) RunVerifyOnce(ctx context.Context) (*VerifyResult, error) {
	res := &VerifyResult{}
	var drafts []model.DomainEntity
	if err := r.DB.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.DomainEntity{}).
		Where("deleted_at IS NULL AND status = ? AND domain_role <> ?", model.DomainStatusDraft, model.DomainRoleDiscovery).
		Find(&drafts).Error; err != nil {
		return nil, err
	}
	res.Scanned = len(drafts)
	for i := range drafts {
		d := drafts[i]
		if err := r.verifyOne(ctx, d, res); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (r *Runner) verifyOne(ctx context.Context, d model.DomainEntity, res *VerifyResult) error {
	// 事务 1：确保挑战值（写 token + challenge_record）。
	var exp *domainauto.VerifyExpectation
	txErr := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		t := &tenantdomain.Tx{DB: tx, TenantID: d.TenantID, Operator: SystemActor, BasePath: r.BasePath}
		e, err := t.EnsureVerificationChallenge(ctx, d.ID, 1)
		if err != nil {
			return err
		}
		exp = e
		return nil
	})
	if txErr != nil {
		return txErr
	}
	// 事务 2：轮询 TXT 并推进（不命中不报错，计入统计）。
	advErr := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		t := &tenantdomain.Tx{DB: tx, TenantID: d.TenantID, Operator: SystemActor, BasePath: r.BasePath}
		advanced, err := t.VerifyOwnership(ctx, d.ID, *exp, r.Resolver, dNow())
		if err != nil {
			// 未命中/代次不符属可预期，不中断整轮；回滚本事务（无写入）。
			return err
		}
		if advanced {
			res.Advanced++
		}
		return nil
	})
	if advErr != nil {
		switch {
		case isSentinel(advErr, domainauto.ErrVerifyNoMatch):
			res.NoMatch++
		case isSentinel(advErr, domainauto.ErrVerifyGeneration):
			res.GenErrors++
		default:
			return advErr
		}
	}
	return nil
}

// dNow 返回当前时间（可替换点，便于单测）。
var dNow = time.Now

// isSentinel 判定 err 链中是否含 target 哨兵。
func isSentinel(err, target error) bool {
	return errors.Is(err, target)
}

// RunReadinessOnce 遍历全部 verified 登录域，逐个实测就绪并推进 verified→tls_ready（v3 §5.1 B6）。
// 无 Prober 时直接返回（不推进）。每域独立事务：读主库当前代次→ProbeReadiness→ConsumeReadinessReceipt。
// discovery 角色跳过（不适用证书态）。未就绪计入 NotReady，不中断整轮。
func (r *Runner) RunReadinessOnce(ctx context.Context) (*ReadinessResult, error) {
	res := &ReadinessResult{}
	if r.Prober == nil {
		return res, nil
	}
	var verified []model.DomainEntity
	if err := r.DB.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.DomainEntity{}).
		Where("deleted_at IS NULL AND status = ? AND domain_role <> ?", model.DomainStatusVerified, model.DomainRoleDiscovery).
		Find(&verified).Error; err != nil {
		return nil, err
	}
	res.Scanned = len(verified)
	now := time.Now()
	for i := range verified {
		d := verified[i]
		// 当前权威代次（主库直读）。
		var epoch int64
		if err := r.DB.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.TenantEntity{}).
			Select("domain_epoch").Where("id = ?", d.TenantID).Scan(&epoch).Error; err != nil {
			return nil, err
		}
		receipt, perr := domainauto.ProbeReadiness(ctx, r.Prober, domainauto.ReadyRequest{
			DomainRecordID: d.ID, NormalizedHost: d.Domain, TenantID: d.TenantID, CurrentEpoch: epoch,
		}, now)
		if perr != nil {
			res.NotReady++
			continue
		}
		advErr := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			t := &tenantdomain.Tx{DB: tx, TenantID: d.TenantID, Operator: SystemActor, BasePath: r.BasePath}
			_, e := t.ConsumeReadinessReceipt(ctx, d.ID, *receipt, epoch, now)
			return e
		})
		if advErr != nil {
			res.NotReady++
			continue
		}
		res.Advanced++
	}
	return res, nil
}
