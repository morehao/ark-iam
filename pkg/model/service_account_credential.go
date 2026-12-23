package model

import (
	"strings"
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNameServiceAccountCredential = "iam_service_account_credential"

// ServiceAccountClientIDPrefix 服务账号 OAuth client_id 的前缀：client_id = sa_<iam_user.id>。
const ServiceAccountClientIDPrefix = "sa_"

// BuildServiceAccountClientID 由服务账号 ID（iam_user.id）派生 OAuth client_id。
func BuildServiceAccountClientID(serviceAccountID string) string {
	return ServiceAccountClientIDPrefix + serviceAccountID
}

// ParseServiceAccountClientID 从 client_id 解析服务账号 ID；非 sa_ 前缀或空 ID 返回 false。
func ParseServiceAccountClientID(clientID string) (string, bool) {
	if !strings.HasPrefix(clientID, ServiceAccountClientIDPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(clientID, ServiceAccountClientIDPrefix)
	if id == "" {
		return "", false
	}
	return id, true
}

// ServiceAccountCredentialType 服务账号凭据类型。
type ServiceAccountCredentialType string

// 服务账号凭据类型取值（禁止硬编码）。
const (
	ServiceAccountCredentialTypeClientSecret ServiceAccountCredentialType = "client_secret"
	ServiceAccountCredentialTypePublicKey    ServiceAccountCredentialType = "public_key"
)

// ServiceAccountKeyAlgorithm 服务账号 public_key 凭据（private_key_jwt）的签名算法。
type ServiceAccountKeyAlgorithm string

// 服务账号 public_key 签名算法取值（禁止硬编码）。
const (
	ServiceAccountKeyAlgorithmRS256 ServiceAccountKeyAlgorithm = "RS256"
	ServiceAccountKeyAlgorithmES256 ServiceAccountKeyAlgorithm = "ES256"
)

// ServiceAccountCredentialEntity 服务账号凭据：一个服务账号可有多条有效凭据（轮换 / 过期 / 吊销）。
//
// 凭据状态由字段派生（deleted_at / revoked_at / expires_at），没有状态枚举列；
// 可用性的唯一判定是 deleted_at IS NULL ∧ revoked_at IS NULL ∧ expires_at > now。
// 主键 id 同时是 private_key_jwt 断言的 kid。
type ServiceAccountCredentialEntity struct {
	gormdao.BaseEntity
	TenantID         string                       `gorm:"column:tenant_id;type:varchar(36);not null;default:'';comment:租户id" json:"tenantID"`
	ServiceAccountID string                       `gorm:"column:service_account_id;type:varchar(36);not null;comment:服务账号id(iam_user.id,user_type=machine)" json:"serviceAccountID"`
	Name             string                       `gorm:"column:name;type:varchar(128);not null;default:'';comment:凭据名称" json:"name"`
	CredentialType   ServiceAccountCredentialType `gorm:"column:credential_type;type:varchar(32);not null;default:'';comment:凭据类型(client_secret/public_key)" json:"credentialType"`
	SecretHash       string                       `gorm:"column:secret_hash;type:varchar(64);not null;default:'';comment:client_secret摘要(SHA-256十六进制)" json:"-"`
	SecretPrefix     string                       `gorm:"column:secret_prefix;type:varchar(16);not null;default:'';comment:凭据展示前缀(不参与认证)" json:"secretPrefix"`
	PublicKeyJWK     ServiceAccountPublicKeyJWK   `gorm:"column:public_key_jwk;type:json;serializer:json;not null;default:('{}');comment:public_key公开JWK" json:"publicKeyJWK"`
	KeyAlgorithm     ServiceAccountKeyAlgorithm   `gorm:"column:key_algorithm;type:varchar(16);not null;default:'';comment:public_key签名算法(RS256/ES256)" json:"keyAlgorithm"`
	ExpiresAt        time.Time                    `gorm:"column:expires_at;not null;comment:过期时间" json:"expiresAt"`
	LastUsedAt       *time.Time                   `gorm:"column:last_used_at;comment:最后使用时间" json:"lastUsedAt"`
	RevokedAt        *time.Time                   `gorm:"column:revoked_at;comment:撤销时间" json:"revokedAt"`
	CreatedBy        string                       `gorm:"column:created_by;type:varchar(36);not null;default:'';comment:创建人id" json:"createdBy"`
	UpdatedBy        string                       `gorm:"column:updated_by;type:varchar(36);not null;default:'';comment:更新人id" json:"updatedBy"`
	DeletedBy        string                       `gorm:"column:deleted_by;type:varchar(36);not null;default:'';comment:删除人id" json:"deletedBy"`
}

func (ServiceAccountCredentialEntity) TableName() string {
	return TableNameServiceAccountCredential
}

// IsUsableAt 判断凭据在 now 时点是否可用：未删、未撤销、未过期。
// 这是「凭据可用性」的唯一判定（状态由字段派生，不做后台状态机）。
func (e *ServiceAccountCredentialEntity) IsUsableAt(now time.Time) bool {
	return e != nil && e.DeletedAt.Time.IsZero() && e.RevokedAt == nil && e.ExpiresAt.After(now)
}

type ServiceAccountCredentialEntityList []ServiceAccountCredentialEntity

func (l ServiceAccountCredentialEntityList) ToMap() map[string]ServiceAccountCredentialEntity {
	m := make(map[string]ServiceAccountCredentialEntity)
	for _, v := range l {
		m[v.ID] = v
	}
	return m
}
