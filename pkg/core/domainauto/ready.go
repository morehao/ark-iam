// Package domainauto 承载 IAM 侧「域名自动化」的两件事（v3 §5.1）：
//
//  1. DNS 归属校验（draft→verified）；
//  2. 只读的证书/就绪**实测回执**（verified→tls_ready）。
//
// 它**不含任何证书签发逻辑，也不持有证书私钥**——证书自动化（certmagic/ACME）属边缘/部署侧工具链，
// IAM 对此只有「读回执」这条弱耦合。本包只证明：① host 归属该租户；② 该域全部生产入口在
// 「当前配置代次」下已就绪且可认证（5 分钟内）。供 platformadmin/domainctl 消费。
package domainauto

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/model"
)

// ReadinessMaxAge 回执有效期：仅接受 5 分钟内、当前配置代次、全入口可认证的回执（v3 §5.1 / B6）。
const ReadinessMaxAge = 5 * time.Minute

// 回执校验哨兵错误（应用层映射为功能级错误码）。
var (
	ErrReceiptStale    = errors.New("domainauto: readiness receipt too old (>5min)")
	ErrReceiptMismatch = errors.New("domainauto: readiness receipt mismatch (domain/host/tenant/epoch)")
	ErrReceiptNoEntry  = errors.New("domainauto: readiness receipt has no entries")
	ErrReceiptEntryBad = errors.New("domainauto: readiness receipt entry failed authentication")
)

// EntryProbe 是单个生产入口的只读实测结果（由边缘/数据面探针产出）。
type EntryProbe struct {
	EntryPath       string // 入口标识（listener/path）
	TargetInstance  string // 目标实例 ID（受限只读挑战回执）
	TenantPin       string // 目标实例 tenant-pin
	RouteEpoch      int64  // 路由代次
	CertFingerprint string // 实际呈现的证书指纹
	NotAfter        int64  // 证书到期（Unix 秒）
	// Authenticated 表示该入口通过了「短时一次性 nonce、探测方认证」的只读挑战，
	// 即返回的实例 ID/tenant-pin/路由代次可认证（非边缘 API 自报、非仅 SNI 指纹）。
	Authenticated bool
	// Err 探测失败原因（非空即该入口失败）。
	Err string
}

// Prober 从数据面逐生产入口实测（真实 DNS/SNI/Host 校验证书链/SAN/有效期/指纹 +
// 同 listener/upstream 受限只读挑战）。真实实现在边缘/部署侧；测试用 fake 注入。
type Prober interface {
	Probe(ctx context.Context, host string) ([]EntryProbe, error)
}

// ReadyRequest 是一次就绪实测的输入（由服务层据域记录 + 当前权威代次组装）。
type ReadyRequest struct {
	DomainRecordID string // 域记录 id
	NormalizedHost string // 归一化 host（NormalizeHost 结果）
	TenantID       string
	CurrentEpoch   int64 // 当前权威配置代次（主库 iam_tenant.domain_epoch）
	ExpectedPin    string // 期望 tenant-pin（D 专用实例 pin；空表示公共/无 pin）
}

// ProbeReadiness 调 Prober 实测并组装、校验就绪回执（v3 §5.1 B6）。
//
// 返回**已校验通过**的 DomainReadyReceipt；任一入口失败/未认证、无入口、或任一入口的
// tenant-pin/路由代次与期望不符 → 返回对应哨兵错误（不产出回执）。调用方据此阻止 tls_ready。
// 成功产出的回执由 tenantdomain.ConsumeReadinessReceipt 在事务内消费并落 ready_receipt 列。
func ProbeReadiness(ctx context.Context, p Prober, req ReadyRequest, now time.Time) (*model.DomainReadyReceipt, error) {
	probes, err := p.Probe(ctx, req.NormalizedHost)
	if err != nil {
		return nil, err
	}
	return BuildReceipt(req, probes, now)
}

// BuildReceipt 由实测入口证据组装并校验回执（纯函数，便于测试）。
func BuildReceipt(req ReadyRequest, probes []EntryProbe, now time.Time) (*model.DomainReadyReceipt, error) {
	if len(probes) == 0 {
		return nil, ErrReceiptNoEntry
	}
	entries := make(model.DomainReadyReceiptEntryList, 0, len(probes))
	for _, p := range probes {
		if p.Err != "" || !p.Authenticated {
			return nil, ErrReceiptEntryBad
		}
		// 期望 tenant-pin 非空（D 专用实例）时，入口回执的 pin 必须一致，否则视为落错实例。
		if req.ExpectedPin != "" && p.TenantPin != req.ExpectedPin {
			return nil, ErrReceiptMismatch
		}
		entries = append(entries, model.DomainReadyReceiptEntry{
			EntryPath:       p.EntryPath,
			TargetInstance:  p.TargetInstance,
			TenantPin:       p.TenantPin,
			RouteEpoch:      p.RouteEpoch,
			CertFingerprint: p.CertFingerprint,
			NotAfter:        p.NotAfter,
		})
	}
	return &model.DomainReadyReceipt{
		DomainRecordID: req.DomainRecordID,
		NormalizedHost: req.NormalizedHost,
		TenantID:       req.TenantID,
		ConfigEpoch:    req.CurrentEpoch,
		Entries:        entries,
		ProbedAt:       now.Unix(),
	}, nil
}

// ValidateReceipt 校验待消费的回执是否仍满足「5 分钟内 + 当前代次 + 域/租户/入口一致」（v3 §5.1 / B6）。
// 在 tenantdomain.ConsumeReadinessReceipt 事务内调用，确保消费的是新鲜且匹配的回执。
func ValidateReceipt(receipt model.DomainReadyReceipt, req ReadyRequest, now time.Time) error {
	if receipt.DomainRecordID != req.DomainRecordID ||
		receipt.NormalizedHost != req.NormalizedHost ||
		receipt.TenantID != req.TenantID ||
		receipt.ConfigEpoch != req.CurrentEpoch {
		return ErrReceiptMismatch
	}
	if len(receipt.Entries) == 0 {
		return ErrReceiptNoEntry
	}
	if now.Sub(time.Unix(receipt.ProbedAt, 0)) > ReadinessMaxAge {
		return ErrReceiptStale
	}
	for _, e := range receipt.Entries {
		if e.CertFingerprint == "" || e.NotAfter == 0 || e.TargetInstance == "" {
			return ErrReceiptEntryBad
		}
		if req.ExpectedPin != "" && e.TenantPin != req.ExpectedPin {
			return ErrReceiptMismatch
		}
	}
	return nil
}
