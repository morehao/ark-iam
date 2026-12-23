package dtotenant

import (
	"encoding/json"

	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
)

// 服务账号凭据管理 DTO（/v1/tenant/machine-users/{machineUserID}/credentials*）。

type MachineUserCredentialCreateReq struct {
	MachineUserID string                             `json:"-" uri:"machineUserID" binding:"required"` // 服务账号ID
	Name          string                             `json:"name" binding:"required"`                  // 凭据名称
	Type          model.ServiceAccountCredentialType `json:"type" binding:"required"`                  // 凭据类型(client_secret/public_key)
	ExpiresAt     int64                              `json:"expiresAt"`                                // 过期时间(unix秒；0=缺省 now+90d)
	PublicKeyJWK  json.RawMessage                    `json:"publicKeyJWK"`                             // 公开 JWK(仅 public_key)
	KeyAlgorithm  model.ServiceAccountKeyAlgorithm   `json:"keyAlgorithm"`                             // 签名算法 RS256/ES256(仅 public_key)
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type MachineUserCredentialListReq struct {
	MachineUserID string `json:"-" uri:"machineUserID" binding:"required"` // 服务账号ID
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type MachineUserCredentialRevokeReq struct {
	MachineUserID string `json:"-" uri:"machineUserID" binding:"required"` // 服务账号ID
	CredentialID  string `json:"-" uri:"credentialID" binding:"required"`  // 凭据ID
	// Operator 由 controller 从鉴权结果填入（json:"-"，客户端不可伪造）。
	Operator objidentity.Operator
}

type MachineUserCredentialListItem struct {
	CredentialID         string                             `json:"credentialID"`         // 凭据ID(也是 private_key_jwt 的 kid)
	ServiceAccountID     string                             `json:"serviceAccountID"`     // 服务账号ID
	Name                 string                             `json:"name"`                 // 凭据名称
	Type                 model.ServiceAccountCredentialType `json:"type"`                 // 凭据类型(client_secret/public_key)
	SecretPrefix         string                             `json:"secretPrefix"`         // client_secret 展示前缀(仅 client_secret)
	PublicKeyFingerprint string                             `json:"publicKeyFingerprint"` // 公钥指纹(sha256 canonical JSON 前16hex；仅 public_key)
	KeyAlgorithm         model.ServiceAccountKeyAlgorithm   `json:"keyAlgorithm"`         // 签名算法(仅 public_key)
	LastUsedAt           *int64                             `json:"lastUsedAt"`           // 最后使用时间(unix秒,null=从未使用)
	ExpiresAt            int64                              `json:"expiresAt"`            // 过期时间(unix秒)
	RevokedAt            *int64                             `json:"revokedAt"`            // 撤销时间(unix秒,null=未撤销)
	CreatedAt            int64                              `json:"createdAt"`            // 创建时间(unix秒)
	UpdatedAt            int64                              `json:"updatedAt"`            // 更新时间(unix秒)
}

type MachineUserCredentialListResp struct {
	List  []MachineUserCredentialListItem `json:"list"`  // 数据列表
	Total int64                           `json:"total"` // 数据总条数
}

type MachineUserCredentialCreateResp struct {
	CredentialID string                             `json:"credentialID"`           // 凭据ID
	ClientID     string                             `json:"clientID"`               // 服务账号 OAuth client_id = sa_<machineUserID>
	Name         string                             `json:"name"`                   // 凭据名称
	Type         model.ServiceAccountCredentialType `json:"type"`                   // 凭据类型
	Secret       string                             `json:"secret,omitempty"`       // client_secret 明文(仅本次返回一次)
	SecretPrefix string                             `json:"secretPrefix,omitempty"` // client_secret 展示前缀
	KeyAlgorithm model.ServiceAccountKeyAlgorithm   `json:"keyAlgorithm,omitempty"` // public_key 签名算法
	ExpiresAt    int64                              `json:"expiresAt"`              // 过期时间(unix秒)
}
