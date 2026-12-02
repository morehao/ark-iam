package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameDomain = "iam_domain"

// DomainStatus 域名生命周期状态（单一状态机）。
// 状态流转见 docs/design/system-design.md §5.10：
//
//	draft → verified → tls_ready → active → disabled → retired → released
//	                                         active/disabled → retired → released
//	任意 draft/verified/tls_ready → released（取消未上线域名）
//
// released 是终态，host 可重新登记；retired 仍占用 host。
type DomainStatus string

const (
	DomainStatusDraft    DomainStatus = "draft"     // 已占 host，未验证；不建 TLS，不解析/不签发
	DomainStatusVerified DomainStatus = "verified"  // 域控证明通过（verified_at）；不解析/不签发
	DomainStatusTLSReady DomainStatus = "tls_ready" // 证书就绪（tls_ready_at）；不解析/不签发
	DomainStatusActive   DomainStatus = "active"    // 唯一可用态；primary 可签发，login/both alias 可 302
	DomainStatusDisabled DomainStatus = "disabled"  // 停止解析/签发，可回 active
	DomainStatusRetired  DomainStatus = "retired"   // 墓碑；host 仍占用；协议请求 400/404
	DomainStatusReleased DomainStatus = "released"  // 隔离期满/审批后软删；host 可重新登记（终态）
)

// DomainRole 域名角色。
type DomainRole string

const (
	DomainRolePrimary DomainRole = "primary" // 主域：每 active D 租户恰一个 active primary；作为 issuer 来源
	DomainRoleAlias   DomainRole = "alias"   // 别名：302 到 primary，不签 token
	// DomainRoleDiscovery 纯邮箱域发现（v3 新增）：只登记邮箱域用于发现归属，不接 HTTP、
	// 不 302、不配证书、不依赖 primary、不派生 issuer；draft→verified→active，active 即启用发现。
	// domain_usage=email 只允许 discovery；discovery 必须禁设 TargetDomainID、禁发布 binding。
	DomainRoleDiscovery DomainRole = "discovery"
	// DomainRoleBranded 预留角色（品牌域），当前无写入路径。
	DomainRoleBranded DomainRole = "branded"
)

// DomainCertStatus 边缘证书状态（只读镜像，非独立状态机）。
// 合法组合受 domain.status 约束（见 v3 §5.1.1）：draft=none；verified=none/pending/failed；
// tls_ready=ready；active=ready/expiring；disabled/retired/released=ready/none；discovery 恒 none。
type DomainCertStatus string

const (
	DomainCertStatusNone     DomainCertStatus = "none"     // 无证书（未验证 / discovery 纯邮箱域）
	DomainCertStatusPending  DomainCertStatus = "pending"  // 边缘签发中
	DomainCertStatusReady    DomainCertStatus = "ready"    // 证书就绪（与 tls_ready_at 同事务写）
	DomainCertStatusFailed   DomainCertStatus = "failed"   // 签发/校验失败，可退避重试
	DomainCertStatusExpiring DomainCertStatus = "expiring" // 到期前 30 天派生展示量（不落库为推进态）
)

// DomainUsage 域名用途。
type DomainUsage string

const (
	DomainUsageLogin DomainUsage = "login" // 登录宿主（可作为 issuer / 302 target）
	DomainUsageEmail DomainUsage = "email" // 邮箱域发现：登记域名行，不参与 issuer 派生；作为 alias 命中时仍按 alias 路由
	DomainUsageBoth  DomainUsage = "both"  // 登录 + 邮箱
)

// DomainVerificationMethod 域控证明方式。
type DomainVerificationMethod string

const (
	DomainVerificationManual DomainVerificationMethod = "manual"  // 人工留证
	DomainVerificationDNSTXT DomainVerificationMethod = "dns_txt" // DNS TXT 挑战
)

// DomainEntity 域名行。iam_domain 的 primary 行是 host 与 issuer 的事实源；
// iam_tenant.issuer 是其同事务派生缓存。
//
// 设计依据：docs/design/system-design.md §4.2/§4.3（表与索引）与 §5.10（状态机与不变量）。
type DomainEntity struct {
	gormdao.BaseEntity
	TenantID string `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:租户id"`
	Domain   string `gorm:"column:domain;type:varchar(256);not null;default:'';comment:归一化host(小写/punycode/无scheme/端口/路径)"`
	// DomainRole 角色：primary / alias（branded 仅 P1/P2 预留）。
	DomainRole DomainRole `gorm:"column:domain_role;type:varchar(16);not null;default:'alias';comment:域名角色: primary-主域, alias-别名, branded-品牌(P1/P2预留)"`
	// DomainUsage 用途：login / email / both。primary 必须是 login/both。
	DomainUsage DomainUsage `gorm:"column:domain_usage;type:varchar(16);not null;default:'login';comment:域名用途: login-登录, email-邮箱, both-两者"`
	// TargetDomainID alias/email 的目标 primary 行 id（同租户）；primary 自身为空；D alias 必填。
	TargetDomainID string `gorm:"column:target_domain_id;type:varchar(36);not null;default:'';comment:alias/email目标primary行id(同租户);primary为空;D alias必填"`
	// Status 单一状态机（替代原 verification_status）。
	Status             DomainStatus             `gorm:"column:status;type:varchar(16);not null;default:'draft';comment:域名状态: draft/verified/tls_ready/active/disabled/retired/released"`
	VerificationMethod DomainVerificationMethod `gorm:"column:verification_method;type:varchar(16);not null;default:'manual';comment:域控证明方式: manual/dns_txt"`
	VerificationToken  string                   `gorm:"column:verification_token;type:varchar(64);not null;default:'';comment:DNS TXT挑战值(可空)"`
	VerifiedAt         *time.Time               `gorm:"column:verified_at;comment:域控证明时间"`
	TLSReadyAt         *time.Time               `gorm:"column:tls_ready_at;comment:证书就绪时间"`
	RetiredAt          *time.Time               `gorm:"column:retired_at;comment:退役时间"`
	ReleasedAt         *time.Time               `gorm:"column:released_at;comment:释放时间(released为终态,host可重新登记)"`
	// ReleaseApproval 释放审批单；仅正式 release（退役后 90 天+审批）填写，取消（未上线）不填。
	ReleaseApproval string `gorm:"column:release_approval;type:varchar(64);not null;default:'';comment:释放审批单(仅正式release填)"`
	RetireReason    string `gorm:"column:retire_reason;type:varchar(256);not null;default:'';comment:退役原因/审批单"`
	// ===== v3：边缘证书状态只读镜像（IAM 不签发、不持私钥）+ 就绪实测回执 + 归属校验 =====
	// CertStatus 边缘证书状态只读镜像（由 domainauto 读边缘回执回写，非独立状态机）。
	CertStatus DomainCertStatus `gorm:"column:cert_status;type:varchar(16);not null;default:'none';comment:边缘证书状态镜像: none/pending/ready/failed/expiring"`
	// CertNotAfter 镜像边缘证书到期（UI + 到期提醒）；登记索引 iam_domain(cert_not_after)。
	CertNotAfter *time.Time `gorm:"column:cert_not_after;comment:边缘证书到期时间(镜像)"`
	// CertLastError 最近一次就绪确认/证书校验失败原因。
	CertLastError string `gorm:"column:cert_last_error;type:varchar(256);not null;default:'';comment:最近一次就绪确认/证书校验失败原因"`
	// ChallengeRecord ACME 委派挑战记录名（_acme-challenge.<host>），与 verification_token 区分：
	// 前者是委派位置、后者是期望值。
	ChallengeRecord string `gorm:"column:challenge_record;type:varchar(256);not null;default:'';comment:ACME委派挑战记录名(_acme-challenge)<host>"`
	// ReadyReceipt 就绪实测回执（逐入口证据；具名 JSON 载具，禁止 map/[]byte 裸写）。
	ReadyReceipt DomainReadyReceipt `gorm:"column:ready_receipt;type:json;serializer:json;comment:就绪实测回执(逐入口证据)"`
	// ReadyReceiptAt 回执产生时刻（供「5 分钟内」判定的落地时间戳）。
	ReadyReceiptAt *time.Time `gorm:"column:ready_receipt_at;comment:就绪回执产生时间(5分钟内判定)"`
	CreatedBy      string     `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id"`
	UpdatedBy      string     `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id"`
	DeletedBy      string     `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id"`
}

func (DomainEntity) TableName() string {
	return TableNameDomain
}

type DomainEntityList []DomainEntity

func (l DomainEntityList) ToMap() map[string]DomainEntity {
	m := make(map[string]DomainEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}

// DomainReadyReceipt 是就绪实测回执的具名 JSON 载具（AGENTS.md：JSON 列必须用具名载具，
// 禁止 map/[]byte/any 裸写）。逐入口记录实测证据；仅当回执为「5 分钟内 + 当前配置代次 +
// 全部入口通过且可认证」才允许 verified→tls_ready（v3 §5.1 / §5.5 B6）。
type DomainReadyReceipt struct {
	DomainRecordID string                     `json:"domainRecordId"` // 域记录 id（防重放到别的域）
	NormalizedHost string                     `json:"normalizedHost"` // 归一化 host（NormalizeHost 结果）
	TenantID       string                     `json:"tenantId"`       // 归属租户
	ConfigEpoch    int64                      `json:"configEpoch"`    // 产出回执时的权威配置代次
	Entries        DomainReadyReceiptEntryList `json:"entries"`       // 逐入口证据
	ProbedAt       int64                      `json:"probedAt"`       // 探测时刻（Unix 秒）
}

// DomainReadyReceiptEntry 单个生产入口的就绪证据。
type DomainReadyReceiptEntry struct {
	EntryPath       string `json:"entryPath"`       // 入口（path 或 listener 标识）
	TargetInstance  string `json:"targetInstance"`  // 目标实例 ID（受限只读挑战回执）
	TenantPin       string `json:"tenantPin"`       // 目标实例 tenant-pin
	RouteEpoch      int64  `json:"routeEpoch"`      // 路由代次
	CertFingerprint string `json:"certFingerprint"` // 实际呈现的证书指纹
	NotAfter        int64  `json:"notAfter"`        // 证书到期（Unix 秒）
}

// DomainReadyReceiptEntryList 是 []DomainReadyReceiptEntry 的具名切片（JSON 列载具用）。
type DomainReadyReceiptEntryList []DomainReadyReceiptEntry
