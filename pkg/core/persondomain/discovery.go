// Package persondomain 承载 S10 组织级邮箱域发现（v3 §5.8）：按用户邮箱域把其**推荐**归属到租户。
//
// 边界（关键）：本包只做「发现/推荐」，**不建成员、不赋权、不改 issuer、不搬运 authRequestID**。
// 邮箱域名→租户只是登录时在「本次授权请求已合法的成员集合」内**标记推荐**，绝不缩小候选集合。
//
// 依赖前置（B1）：推荐依赖「可信邮箱验证记录」——`person_id + 规范化邮箱` 存在有效验证态。
// OP 明确不把 PrimaryEmail 当已验证（persistent_store.go:432）。**无可用验证记录则退化为无推荐**
// （不凭未验证邮箱推荐）。可信验证源经 EmailTrusted 注入；未注入时一律视为「不可信」（fail-safe）。
package persondomain

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/morehao/ark-iam/pkg/core/tenantdomain"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// ErrAmbiguousDiscovery 表示同一邮箱域命中多个租户（应中止本次发现并告警，不伪装成未命中）。
var ErrAmbiguousDiscovery = errors.New("persondomain: email domain matches multiple tenants")

// EmailTrusted 判定「personID + 规范化邮箱」是否有可信验证记录（当前生效、未解绑/撤销）。
// 未注入时视为不可信（返回 false），发现退化为「无推荐」。
type EmailTrusted func(ctx context.Context, personID, normalizedEmail string) bool

var (
	trustedMu sync.RWMutex
	trusted   EmailTrusted
)

// SetEmailTrusted 注入可信邮箱判定实现（组合根/上线前置就绪后注入）。
func SetEmailTrusted(fn EmailTrusted) {
	trustedMu.Lock()
	trusted = fn
	trustedMu.Unlock()
}

func emailIsTrusted(ctx context.Context, personID, normalizedEmail string) bool {
	trustedMu.RLock()
	fn := trusted
	trustedMu.RUnlock()
	if fn == nil {
		return false // fail-safe：无验证源 → 不推荐
	}
	return fn(ctx, personID, normalizedEmail)
}

// emailDomainOf 取邮箱的规范化整域（@ 之后），经 NormalizeHost 单入口。
func emailDomainOf(email string) string {
	for i := 0; i < len(email); i++ {
		if email[i] == '@' {
			return tenantdomain.NormalizeHost(email[i+1:])
		}
	}
	return ""
}

// ResolveTenantByEmailDomain 按邮箱域**只推荐**归属租户（v3 §5.8）。
//
// 规则：
//   - 只接受**精确归一化整域**匹配（NormalizeHost 后整域；无父域/后缀/通配）；
//   - 只查 未软删 + verified/active + (usage=email 或 both) 的发现/登录域登记（跨租户）；
//   - 多命中 → 返回 ErrAmbiguousDiscovery（调用方中止+告警，不伪装未命中）；
//   - 存储错误 → 原样返回（不降级为未命中）。
//
// 返回命中的 tenantID 集合（去重）。空 = 无匹配（不推荐）。
func ResolveTenantByEmailDomain(ctx context.Context, db *gorm.DB, email string) ([]string, error) {
	host := emailDomainOf(email)
	if host == "" {
		return nil, nil
	}
	var rows []model.DomainEntity
	err := db.WithContext(crossTenant(ctx)).Model(&model.DomainEntity{}).
		Where("domain = ? AND deleted_at IS NULL", host).
		Where("status = ?", model.DomainStatusActive).
		Where("domain_usage IN ?", []model.DomainUsage{model.DomainUsageEmail, model.DomainUsageBoth}).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	seen := map[string]struct{}{}
	var tenants []string
	for i := range rows {
		t := rows[i].TenantID
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		tenants = append(tenants, t)
	}
	if len(tenants) > 1 {
		return nil, ErrAmbiguousDiscovery
	}
	return tenants, nil
}

// RecommendWithin 在「本次授权请求已合法的成员租户集合」内标记邮箱域推荐（v3 §5.8 / B1）。
//
// 语义（严格只推荐、不授权）：
//   - 先算「有效成员 ∩ 客户端/应用准入 ∩ issuer/Host 约束」得到 authorized（调用方传入，本函数不改）；
//   - 若存在可信邮箱验证记录（personID+规范化邮箱），按邮箱域发现候选租户；
//   - 候选 ∩ authorized 非空 → 返回推荐租户（仅用于在已合法集合内**标记推荐**，不缩小集合）；
//   - 无可信验证记录 / 无匹配 / 多命中 → 返回空，推荐不介入（保留原有零/单/多候选判定）。
//
// 返回 (recommended, error)：recommended 为空表示不推荐；error 仅用于多命中告警等（调用方可忽略并保留原分支）。
func RecommendWithin(ctx context.Context, db *gorm.DB, personID, email string, authorized []string) (string, error) {
	normEmail := normalizeEmail(email)
	if normEmail == "" || !emailIsTrusted(ctx, personID, normEmail) {
		return "", nil // 无可信验证记录 → 不推荐
	}
	discovered, err := ResolveTenantByEmailDomain(ctx, db, normEmail)
	if err != nil {
		return "", err // 多命中/存储错误：调用方中止发现+告警
	}
	if len(discovered) == 0 {
		return "", nil
	}
	cand := discovered[0]
	for _, t := range authorized {
		if t == cand {
			return cand, nil // 只在已合法集合内推荐，不缩小集合
		}
	}
	return "", nil
}

// normalizeEmail 归一化整邮箱：小写 + trim；域部分经 NormalizeHost（保一致性）。不验证格式。
func normalizeEmail(email string) string {
	email = trimLower(email)
	if email == "" {
		return ""
	}
	at := -1
	for i := 0; i < len(email); i++ {
		if email[i] == '@' {
			at = i
			break
		}
	}
	if at <= 0 || at == len(email)-1 {
		return ""
	}
	local := email[:at]
	domain := tenantdomain.NormalizeHost(email[at+1:])
	if domain == "" {
		return ""
	}
	return local + "@" + domain
}

// crossTenant 返回跨租户作用域 ctx（iam_domain 是租户表，发现必须显式跨租户读）。
func crossTenant(ctx context.Context) context.Context {
	return dbclient.CrossTenantContext(ctx)
}

// trimLower 去空白并小写。
func trimLower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
