package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameServiceAccountScope = "iam_service_account_scope"

// ServiceAccountScopeEntity 服务账号在某 API 资源上的 scope 授权（一条 scope 一行）。
//
// 无软删除列：全量替换在同一事务内物理 DELETE + INSERT，不保留 tombstone；
// 唯一索引 iam_uk_service_account_scope 保证同一授权不重复。
type ServiceAccountScopeEntity struct {
	gormdao.StringID
	TenantID         string    `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:租户id;uniqueIndex:iam_uk_service_account_scope,priority:1" json:"tenantID"`
	ServiceAccountID string    `gorm:"column:service_account_id;type:varchar(36);not null;comment:服务账号id(iam_user.id,machine);uniqueIndex:iam_uk_service_account_scope,priority:2" json:"serviceAccountID"`
	ResourceID       string    `gorm:"column:resource_id;type:varchar(36);not null;comment:API资源id(iam_api_resource.id);uniqueIndex:iam_uk_service_account_scope,priority:3" json:"resourceID"`
	Scope            string    `gorm:"column:scope;type:varchar(128);not null;default:'';comment:scope token(无空白,去重后的一条授权);uniqueIndex:iam_uk_service_account_scope,priority:4" json:"scope"`
	CreatedAt        time.Time `gorm:"column:created_at;not null;default:CURRENT_TIMESTAMP;comment:创建时间" json:"createdAt"`
	UpdatedAt        time.Time `gorm:"column:updated_at;not null;default:CURRENT_TIMESTAMP;comment:更新时间" json:"updatedAt"`
	CreatedBy        string    `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy        string    `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
}

func (ServiceAccountScopeEntity) TableName() string {
	return TableNameServiceAccountScope
}

type ServiceAccountScopeEntityList []ServiceAccountScopeEntity

func (l ServiceAccountScopeEntityList) ToMap() map[string]ServiceAccountScopeEntity {
	m := make(map[string]ServiceAccountScopeEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
