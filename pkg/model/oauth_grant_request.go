package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameOAuthGrantRequest = "iam_oauth_grant_request"

// OAuthGrantRequestEntity 授权 ↔ 协议 requestID 关联（一个授权关联一个或多个 requestID）。
//
// 无软删除 / 无 updated_at 列：追加型，一行只插一次；request_id 全表唯一
// （iam_uk_oauth_grant_request），刷新轮换沿用同一 requestID，不再插新行。
// tenant_id 是租户作用域列，由租户插件自动过滤。
type OAuthGrantRequestEntity struct {
	gormdao.StringID
	GrantID   string    `gorm:"column:grant_id;type:varchar(36);not null;comment:授权id(iam_oauth_grant.id)" json:"grantID"`
	RequestID string    `gorm:"column:request_id;type:varchar(64);not null;uniqueIndex:iam_uk_oauth_grant_request;comment:协议引擎requestID(授权事务/刷新族id)" json:"requestID"`
	TenantID  string    `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:使用租户id(租户作用域列)" json:"tenantID"`
	CreatedAt time.Time `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
}

func (OAuthGrantRequestEntity) TableName() string {
	return TableNameOAuthGrantRequest
}

type OAuthGrantRequestEntityList []OAuthGrantRequestEntity

func (l OAuthGrantRequestEntityList) ToMap() map[string]OAuthGrantRequestEntity {
	m := make(map[string]OAuthGrantRequestEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
