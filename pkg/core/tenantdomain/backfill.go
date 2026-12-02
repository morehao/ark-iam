package tenantdomain

import (
	"context"
	"fmt"
	"time"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// publishedStatuses 是「曾经发布过（已达 active 或其后状态）」的域状态集合。
// 用于 C3 存量回填：这些行的 host/issuer 视为「曾发布」，应入不可变归属账本。
var publishedStatuses = []model.DomainStatus{
	model.DomainStatusActive,
	model.DomainStatusDisabled,
	model.DomainStatusRetired,
	model.DomainStatusReleased,
}

// BackfillResult 汇总一次 C3 存量回填的结果（供运维核查/审计）。
type BackfillResult struct {
	HostRecorded   int // 新写入的 host 归属行数
	IssuerRecorded int // 新写入的 issuer 归属行数
	Frozen         int // 因冲突/不明被冻结的行数
	Conflicts      []string
}

// BackfillOwnership 从可证历史（iam_domain 的曾发布行）回填 iam_domain_ownership（C3 / 闸门①）。
//
// 规则：
//   - 遍历全部「曾发布」域名行（status ∈ publishedStatuses），按 NormalizeHost 分组；
//   - 单一租户占用的 host/issuer → 写归属行（owner=该租户，frozen=disable），首次发布时刻取该组最早 created_at；
//   - 多租户占用同一 host/issuer（历史冲突）或归属不明 → 写 frozen=enable，并计入 Conflicts；
//   - 幂等：已存在归属行则跳过（不覆盖首次发布时刻、不改冻结态，需人工处置）。
//
// 该函数在 AutoMigrate 之后、启强制门禁之前由运维/domainctl 触发一次；纯新增账，可重复执行。
func BackfillOwnership(ctx context.Context, db *gorm.DB) (*BackfillResult, error) {
	res := &BackfillResult{}
	ownDao := dao.NewDomainOwnershipDao(dao.WithDBGetter(func(context.Context) *gorm.DB { return db }))

	var rows []model.DomainEntity
	if err := db.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.DomainEntity{}).
		Where("deleted_at IS NULL AND status IN ?", publishedStatuses).
		Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}

	// 按 (scope, value) 归组：组内租户集合 + 最早 created_at。
	type group struct {
		tenants map[string]bool
		earliest time.Time
	}
	groups := map[string]*group{}
	key := func(scope model.DomainOwnershipScope, value string) string { return string(scope) + "\x00" + value }
	add := func(scope model.DomainOwnershipScope, value, tenant string, created time.Time) {
		if value == "" {
			return
		}
		k := key(scope, value)
		g := groups[k]
		if g == nil {
			g = &group{tenants: map[string]bool{}, earliest: created}
			groups[k] = g
		}
		g.tenants[tenant] = true
		if created.Before(g.earliest) {
			g.earliest = created
		}
	}
	for i := range rows {
		r := rows[i]
		host := NormalizeHost(r.Domain)
		add(model.DomainOwnershipScopeHost, host, r.TenantID, r.CreatedAt)
		// issuer 只对 primary 派生（login/both 的 primary 才是 issuer 来源）。
		if r.DomainRole == model.DomainRolePrimary {
			add(model.DomainOwnershipScopeIssuer, DeriveIssuer(r.Domain, ""), r.TenantID, r.CreatedAt)
		}
	}

	for k, g := range groups {
		scope, value := splitOwnershipKey(k)
		// 已存在则跳过（幂等；冻结态需人工处置）。
		existing, err := ownDao.GetByScopeValue(ctx, scope, value)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			continue
		}
		row := &model.DomainOwnershipEntity{
			Scope:            scope,
			Value:            value,
			FirstPublishedAt: g.earliest,
			Frozen:           model.DomainOwnershipFrozenDisable,
		}
		if len(g.tenants) == 1 {
			for t := range g.tenants {
				row.OwnerTenantID = t
			}
		} else {
			// 冲突：多租户占用同一 host/issuer，冻结（fail-closed），owner 取最早者但不可发布。
			row.Frozen = model.DomainOwnershipFrozenEnable
			res.Frozen++
			res.Conflicts = append(res.Conflicts, fmt.Sprintf("%s=%s tenants=%v", scope, value, keysOf(g.tenants)))
		}
		if err := ownDao.InsertWithTx(ctx, db, row); err != nil {
			return nil, err
		}
		if scope == model.DomainOwnershipScopeHost {
			res.HostRecorded++
		} else {
			res.IssuerRecorded++
		}
	}
	return res, nil
}

func splitOwnershipKey(k string) (model.DomainOwnershipScope, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == 0 {
			return model.DomainOwnershipScope(k[:i]), k[i+1:]
		}
	}
	return model.DomainOwnershipScope(k), ""
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
