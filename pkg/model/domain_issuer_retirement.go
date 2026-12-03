package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameDomainIssuerRetirement = "iam_domain_issuer_retirement"

// DomainIssuerRetirementEntity 记录「切换主域后退下的旧 issuer」的**只读验签窗口**（v3 §5.9 S11）。
//
// 语义：
//   - 每次 SwitchPrimaryDomain 把旧 issuer 退下时写一行；窗口 [T0, Tend)；
//   - T0 = 切换事务提交点起停签；Tend = Emax + 30s（Emax = 切换时刻 + 最大 token TTL 安全上界，
//     30s = RP 验签时钟容差）；
//   - 窗口内旧 Host 只放行 discovery/JWKS 的 GET/HEAD（返回精确旧 issuer），
//     旧 authorize/token/userinfo/logout 返 410；Tend 起旧只读端点也 410；
//   - 旧 refresh/在途授权码/旧 OP 会话切换即作废（按 issuer+登录代次），回切不复活。
//
// 旧 JWT 验签依赖共享 keyset 的旧 kid 保留至窗口结束（KeySet 不提前摘除 publishedKeys）。
type DomainIssuerRetirementEntity struct {
	gormdao.BaseEntity
	TenantID  string    `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:退下旧issuer所属租户"`
	OldIssuer string    `gorm:"column:old_issuer;type:varchar(256);not null;default:'';comment:退下的旧issuer(归一化完整URL)"`
	OldHost   string    `gorm:"column:old_host;type:varchar(256);not null;default:'';comment:退下的旧primary host(归一化)"`
	T0        time.Time `gorm:"column:t0;not null;comment:停签起点(切换提交时刻)"`
	Tend      time.Time `gorm:"column:tend;not null;comment:只读验签窗口终点(Emax+30s)"`
	// EmaxExp 是切换时已签旧 JWT 的 exp 安全上界（Unix 秒）；Tend = Emax+30s。
	EmaxExp int64 `gorm:"column:emax_exp;type:bigint;not null;default:0;comment:旧JWT exp安全上界(unix秒)"`
}

func (DomainIssuerRetirementEntity) TableName() string {
	return TableNameDomainIssuerRetirement
}

type DomainIssuerRetirementEntityList []DomainIssuerRetirementEntity
