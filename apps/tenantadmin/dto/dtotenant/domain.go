package dtotenant

import "github.com/morehao/ark-iam/pkg/object/objidentity"

// DomainPageListReq 租户端只读查询本租户域名/证书状态（v3 §5.6：只读展示，本期不做自助建域）。
type DomainPageListReq struct {
	Page     int    `json:"page" form:"page"`
	PageSize int    `json:"pageSize" form:"pageSize"`
	Status   string `json:"status" form:"status"`
	Operator objidentity.Operator
}

// DomainListItem 只读域名/证书状态项（不出敏感字段，不出私钥/令牌）。
type DomainListItem struct {
	ID            string `json:"id"`
	Domain        string `json:"domain"`
	DomainRole    string `json:"domainRole"`
	DomainUsage   string `json:"domainUsage"`
	Status        string `json:"status"`
	CertStatus    string `json:"certStatus"`          // 边缘证书状态只读镜像（none/pending/ready/failed/expiring）
	CertNotAfter  *int64 `json:"certNotAfter"`        // 证书到期（秒级，可空）
	VerifiedAt    *int64 `json:"verifiedAt"`
	TLSReadyAt    *int64 `json:"tlsReadyAt"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// DomainPageListResp 分页结果。
type DomainPageListResp struct {
	List  []DomainListItem `json:"list"`
	Total int64            `json:"total"`
}
