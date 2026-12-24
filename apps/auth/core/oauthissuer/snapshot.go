// Package oauthissuer 承载单 issuer 门面的平台 issuer 描述：一份元数据快照同时服务
// 既有 OIDC Discovery 与新增 RFC 8414 元数据，避免两条发现路径各自组装端点表而漂移。
//
// 平台 issuer 只有一个（{origin}/oidc）；自定义域 issuer 仍走既有 OIDC 发现，不进入本包。
package oauthissuer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/zitadel/oidc/v3/pkg/oidc"
)

// AuthorizationServerMetadataPrefix 是 RFC 8414 §3 的 well-known 路径前缀。
// issuer 带 path 时，元数据路径为前缀 + issuer.path（本仓平台 issuer 为 .../oidc）。
const AuthorizationServerMetadataPrefix = "/.well-known/oauth-authorization-server"

// Snapshot 是平台 issuer 的唯一元数据快照：同一份 JSON 字节同时返回给
// GET /oidc/.well-known/openid-configuration（平台 Host）与
// GET /.well-known/oauth-authorization-server/oidc（RFC 8414）。
//
// 快照是不可变值：构建后不再随请求的 Host/issuer 变化；自定义域请求不得复用它。
type Snapshot struct {
	issuer string
	doc    oidc.DiscoveryConfiguration
	raw    []byte
}

// NewSnapshot 以既有 OIDC Discovery 文档为基础，冻结为平台 issuer 的统一元数据快照。
//
// base 必须已经由 op.CreateDiscoveryConfig 按平台 issuer 生成（端点/能力并集保持既有 OIDC
// 语义）；这里只补齐平台 issuer 级能力：
//   - client_id_metadata_document_supported: true（CIMD 是 issuer 级共享能力，两个 profile
//     共用 URL client_id 解析；由 T12/T13 兑现）；
//   - token_endpoint_auth_methods_supported 补 private_key_jwt：服务账号 client_credentials
//     的 token 端点（ServiceAccountTokenHandler）支持 private_key_jwt / client_secret_basic，
//     但 op.Config 的通用 private_key_jwt 未开启（oidcop/client.go M5 的 fail-closed 语义
//     决定不能全局打开），故基础 discovery 不会自动声明；平台 issuer 快照如实补充声明。
//   - authorization_response_iss_parameter_supported 由 provider 配置（T1）原生给出，快照不覆写。
func NewSnapshot(platformIssuer string, base oidc.DiscoveryConfiguration) (*Snapshot, error) {
	platformIssuer = strings.TrimRight(strings.TrimSpace(platformIssuer), "/")
	if platformIssuer == "" {
		return nil, fmt.Errorf("oauthissuer: platform issuer is empty")
	}
	baseIssuer := strings.TrimRight(strings.TrimSpace(base.Issuer), "/")
	if baseIssuer == "" {
		return nil, fmt.Errorf("oauthissuer: base discovery document has no issuer")
	}
	if baseIssuer != platformIssuer {
		return nil, fmt.Errorf("oauthissuer: base discovery issuer %q does not match platform issuer %q", base.Issuer, platformIssuer)
	}
	doc := base
	doc.Issuer = platformIssuer
	// 平台 issuer 级能力：两份发现文档必须同时声明（同一快照序列化）。
	doc.ClientIDMetadataDocumentSupported = true
	doc.TokenEndpointAuthMethodsSupported = appendAuthMethodIfMissing(
		doc.TokenEndpointAuthMethodsSupported, oidc.AuthMethodPrivateKeyJWT)
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("oauthissuer: marshal metadata snapshot: %w", err)
	}
	return &Snapshot{issuer: platformIssuer, doc: doc, raw: raw}, nil
}

// appendAuthMethodIfMissing 返回追加了 method 的副本（已存在则不重复追加）。
// 不改写入参切片，避免调用方共享底层数组被意外修改。
func appendAuthMethodIfMissing(methods []oidc.AuthMethod, method oidc.AuthMethod) []oidc.AuthMethod {
	out := append([]oidc.AuthMethod(nil), methods...)
	for _, m := range out {
		if m == method {
			return out
		}
	}
	return append(out, method)
}

// Issuer 返回快照对应的平台 issuer（已去尾斜杠）。
func (s *Snapshot) Issuer() string {
	if s == nil {
		return ""
	}
	return s.issuer
}

// JSON 返回快照的序列化结果（副本，调用方可安全持有/比较）。
func (s *Snapshot) JSON() []byte {
	if s == nil {
		return nil
	}
	return bytes.Clone(s.raw)
}

// Document 返回快照文档的副本（供测试/断言使用；切片字段与内部快照共享只读底层，不得修改）。
func (s *Snapshot) Document() oidc.DiscoveryConfiguration {
	if s == nil {
		return oidc.DiscoveryConfiguration{}
	}
	return s.doc
}

// AuthorizationServerMetadataPath 按 RFC 8414 §3 返回 issuer 对应的元数据绝对路径：
// /.well-known/oauth-authorization-server + issuer.path（issuer 无 path 时仅前缀）。
//
// 例：https://iam.example.com/oidc      -> /.well-known/oauth-authorization-server/oidc
//
//	https://iam.example.com/iam/oidc  -> /.well-known/oauth-authorization-server/iam/oidc
func AuthorizationServerMetadataPath(issuer string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(issuer))
	if err != nil {
		return "", fmt.Errorf("oauthissuer: parse issuer %q: %w", issuer, err)
	}
	if u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("oauthissuer: issuer %q is not an absolute URL", issuer)
	}
	return AuthorizationServerMetadataPrefix + strings.TrimRight(u.Path, "/"), nil
}
