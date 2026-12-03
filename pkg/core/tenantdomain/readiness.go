package tenantdomain

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/model"
)

// ErrReceiptRejected 就绪回执未通过门禁（新鲜度/代次/域租户/入口一致性任一不符）。
var ErrReceiptRejected = errors.New("tenantdomain: readiness receipt rejected")

// ConsumeReadinessReceipt 消费「实测就绪回执」推进 verified→tls_ready（v3 §5.1 / B6）。
//
// 门禁（人工端点不是旁路）：回执必须满足 5 分钟内 + 当前配置代次 + 域/租户/入口一致，
// 由 domainauto.ValidateReceipt 判定；通过后同事务：verified→tls_ready、落 ready_receipt/
// ready_receipt_at、cert_status=ready、cert_not_after=回执内最早到期、tls_ready_at=now。
//
// currentEpoch 是本次请求从主库读到的权威 iam_tenant.domain_epoch（调用方保证是主库直读）。
func (t *Tx) ConsumeReadinessReceipt(ctx context.Context, domainID string, receipt model.DomainReadyReceipt, currentEpoch int64, now time.Time) ([]string, error) {
	if _, err := t.lockTenantRow(ctx); err != nil {
		return nil, err
	}
	d, err := t.loadDomain(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if err := assertTLSReady(d); err != nil {
		return nil, err
	}
	// discovery 角色不适用证书态，拒绝消费回执。
	if d.DomainRole == model.DomainRoleDiscovery {
		return nil, ErrInvalidTransition
	}
	req := domainauto.ReadyRequest{
		DomainRecordID: d.ID,
		NormalizedHost: NormalizeHost(d.Domain),
		TenantID:       t.TenantID,
		CurrentEpoch:   currentEpoch,
	}
	if err := domainauto.ValidateReceipt(receipt, req, now); err != nil {
		return nil, errors.Join(ErrReceiptRejected, err)
	}
	// 证书到期取回执内最早到期（保守）。
	var notAfter *time.Time
	for i := range receipt.Entries {
		e := receipt.Entries[i]
		if e.NotAfter <= 0 {
			continue
		}
		tm := time.Unix(e.NotAfter, 0)
		if notAfter == nil || tm.Before(*notAfter) {
			na := tm
			notAfter = &na
		}
	}
	// 走结构化 Updates(entity) 路径写 JSON 列（ready_receipt），使 serializer:json 生效；
	// 条件 status=verified 保 CAS 语义（0 行=并发冲突）。
	entity := &model.DomainEntity{
		Status:         model.DomainStatusTLSReady,
		TLSReadyAt:     &now,
		CertStatus:     model.DomainCertStatusReady,
		CertNotAfter:   notAfter,
		CertLastError:  "",
		ReadyReceipt:   receipt,
		ReadyReceiptAt: &now,
	}
	fields := []string{"status", "tls_ready_at", "cert_status", "cert_not_after", "cert_last_error", "ready_receipt", "ready_receipt_at"}
	if notAfter == nil {
		fields = []string{"status", "tls_ready_at", "cert_status", "cert_last_error", "ready_receipt", "ready_receipt_at"}
	}
	ok, err := t.domainDao().CASWriteEntityWithTx(t.scope(ctx), t.DB, d.ID, model.DomainStatusVerified, entity, fields)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrConflict
	}
	return []string{d.Domain}, nil
}

// ReconcileResult 是一次存量就绪对账的结果。
type ReconcileResult struct {
	OK      int      // 已具备可核验回执的域
	Missing int      // 仍缺有效回执（未就绪，需修复或摘流）的登录域
	Fixed   int      // 本次回填成功的域
	Hosts   []string // 仍缺回执的 host（未就绪）
}

// ReconcileExistingReadiness 对**本租户**存量 active/tls_ready 登录域逐个实测回填 ready_receipt（闸门①）。
//
// 对每个非 discovery 的 active/tls_ready 域：调 Prober 实测并校验回执，通过则回填
// ready_receipt/cert_status（不改状态机、不改 issuer）；无法产出有效回执的域计入 Missing。
// discovery 角色不进对账失败队列（纯邮箱域无证书态）。
//
// 幂等：已具 5 分钟内当前代次回执的域视为 OK。
func (t *Tx) ReconcileExistingReadiness(ctx context.Context, prober domainauto.Prober, currentEpoch int64, now time.Time) (*ReconcileResult, error) {
	res := &ReconcileResult{}
	list, err := t.domainDao().WithTx(t.DB).GetListByCond(t.scope(ctx), &dao.DomainCond{TenantID: t.TenantID})
	if err != nil {
		return nil, err
	}
	for i := range list {
		d := list[i]
		if d.DomainRole == model.DomainRoleDiscovery {
			continue // 纯邮箱域不进对账失败队列
		}
		if d.Status != model.DomainStatusActive && d.Status != model.DomainStatusTLSReady {
			continue
		}
		host := NormalizeHost(d.Domain)
		probes, perr := prober.Probe(ctx, host)
		if perr != nil {
			res.Missing++
			res.Hosts = append(res.Hosts, d.Domain)
			continue
		}
		receipt, berr := domainauto.BuildReceipt(domainauto.ReadyRequest{
			DomainRecordID: d.ID, NormalizedHost: host, TenantID: t.TenantID, CurrentEpoch: currentEpoch,
		}, probes, now)
		if berr != nil {
			res.Missing++
			res.Hosts = append(res.Hosts, d.Domain)
			continue
		}
		var notAfter *time.Time
		for j := range receipt.Entries {
			if receipt.Entries[j].NotAfter <= 0 {
				continue
			}
			tm := time.Unix(receipt.Entries[j].NotAfter, 0)
			if notAfter == nil || tm.Before(*notAfter) {
				na := tm
				notAfter = &na
			}
		}
		// 走结构化 Updates(entity) 写 JSON 列（ready_receipt），使 serializer:json 生效。
		entity := &model.DomainEntity{
			CertStatus:     model.DomainCertStatusReady,
			CertNotAfter:   notAfter,
			CertLastError:  "",
			ReadyReceipt:   *receipt,
			ReadyReceiptAt: &now,
		}
		fields := []string{"cert_status", "cert_not_after", "cert_last_error", "ready_receipt", "ready_receipt_at"}
		if notAfter == nil {
			fields = []string{"cert_status", "cert_last_error", "ready_receipt", "ready_receipt_at"}
		}
		ok, uerr := t.domainDao().CASWriteEntityWithTx(t.scope(ctx), t.DB, d.ID, d.Status, entity, fields)
		if uerr != nil {
			return nil, uerr
		}
		if !ok {
			res.Missing++
			res.Hosts = append(res.Hosts, d.Domain)
			continue
		}
		res.OK++
		res.Fixed++
	}
	return res, nil
}
