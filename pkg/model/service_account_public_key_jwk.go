package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// ServiceAccountPublicKeyJWK 服务账号 public_key 凭据的公开 JWK 载具
// （iam_service_account_credential.public_key_jwk）。
//
// 白名单固定为 kty/crv/n/e/x/y/alg/use/key_ops；字段声明顺序即 canonical JSON 的
// 序列化顺序（encoding/json 按结构体字段顺序输出），因此同一公钥无论输入 JSON 的
// 字段顺序如何，经 ParseServiceAccountPublicKeyJWK 解析后重新序列化都得到同一份字节。
// 只有白名单字段会进入载具；其余字段（尤其 d/p/q/dp/dq/qi/oth/k 等私钥成员）解析时拒绝。
type ServiceAccountPublicKeyJWK struct {
	Kty    string   `json:"kty,omitempty"`
	Crv    string   `json:"crv,omitempty"`
	N      string   `json:"n,omitempty"`
	E      string   `json:"e,omitempty"`
	X      string   `json:"x,omitempty"`
	Y      string   `json:"y,omitempty"`
	Alg    string   `json:"alg,omitempty"`
	Use    string   `json:"use,omitempty"`
	KeyOps []string `json:"key_ops,omitempty"`
}

// serviceAccountPublicKeyJWKWhitelist 是公开 JWK 载具允许出现的 JSON 字段名。
var serviceAccountPublicKeyJWKWhitelist = map[string]struct{}{
	"kty":     {},
	"crv":     {},
	"n":       {},
	"e":       {},
	"x":       {},
	"y":       {},
	"alg":     {},
	"use":     {},
	"key_ops": {},
}

// ParseServiceAccountPublicKeyJWK 把请求里的公开 JWK JSON 解析为白名单载具。
//
// 只接受 JSON 对象且字段必须在白名单内：出现任何白名单外字段（含全部私钥成员）即报错，
// 由调用方映射为创建参数错误。返回的载具经 CanonicalJSON 重新序列化即为 canonical 形态。
func ParseServiceAccountPublicKeyJWK(raw []byte) (ServiceAccountPublicKeyJWK, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ServiceAccountPublicKeyJWK{}, fmt.Errorf("service account public key JWK: %w", err)
	}
	if fields == nil {
		return ServiceAccountPublicKeyJWK{}, fmt.Errorf("service account public key JWK: empty JWK")
	}
	for name := range fields {
		if _, ok := serviceAccountPublicKeyJWKWhitelist[name]; !ok {
			return ServiceAccountPublicKeyJWK{}, fmt.Errorf("service account public key JWK: field %q is not allowed", name)
		}
	}
	var jwk ServiceAccountPublicKeyJWK
	if err := json.Unmarshal(raw, &jwk); err != nil {
		return ServiceAccountPublicKeyJWK{}, fmt.Errorf("service account public key JWK: %w", err)
	}
	return jwk, nil
}

// CanonicalJSON 按结构体固定字段顺序重新序列化（canonical JSON）。
func (j ServiceAccountPublicKeyJWK) CanonicalJSON() ([]byte, error) {
	return json.Marshal(j)
}

// Fingerprint 是 canonical JSON 的 sha256 十六进制前 16 位。
// 仅用于列表展示，不是 kid（private_key_jwt 的 kid 恒为 credential.id）。
func (j ServiceAccountPublicKeyJWK) Fingerprint() string {
	canonical, err := j.CanonicalJSON()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])[:16]
}
