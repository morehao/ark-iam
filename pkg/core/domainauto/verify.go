package domainauto

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// VerifyChallengePrefix 是 IAM 归属校验 TXT 记录名的前缀：记录名 = `_iam-verify.<归一化host>`。
// 与 ACME 委派 `_acme-challenge.<host>` 是两套独立记录、两个成功条件，互不替代（v3 §5.1 B6）。
const VerifyChallengePrefix = "_iam-verify."

// TXTResolver 是权威 NS 的 TXT 查询抽象（生产直查权威 NS、不经递归缓存；测试用 fake）。
type TXTResolver interface {
	// LookupTXT 返回 `_iam-verify.<host>` 的 TXT 记录值列表（直查权威 NS）。
	LookupTXT(ctx context.Context, recordName string) ([]string, error)
}

// 归属校验哨兵错误。
var (
	ErrVerifyNoMatch      = errors.New("domainauto: _iam-verify TXT not matched")
	ErrVerifyGeneration   = errors.New("domainauto: verify generation/token mismatch")
)

// VerifyExpectation 是一次归属校验的期望值（绑 tenant + 域记录 + 验证代次）。
type VerifyExpectation struct {
	DomainRecordID string // 域记录 id（防重放到别的域）
	TenantID       string
	NormalizedHost string // 归一化 host（NormalizeHost）
	Token          string // 期望的 verification_token（租户专属不可预测值）
	// Generation 是验证代次（域记录每次重发挑战应 +1，旧代次记录即使命中也不推进）。
	Generation int64
}

// ChallengeRecordName 返回该 host 的 IAM 归属校验记录名：`_iam-verify.<host>`。
func ChallengeRecordName(host string) string { return VerifyChallengePrefix + host }

// expectedTXTValue 是期望写进 `_iam-verify.<host>` TXT 的值：绑 tenant + 域记录 + 验证代次 + token，
// 使命中即证明「该 host 的控制权在当前租户、当前域记录、当前验证代次」，且防别租户抢先写。
func expectedTXTValue(exp VerifyExpectation) string {
	return fmt.Sprintf("iam-verify;t=%s;d=%s;g=%d;k=%s", exp.TenantID, exp.DomainRecordID, exp.Generation, exp.Token)
}

// VerifyTXT 直查权威 NS 轮询 `_iam-verify.<host>` TXT，命中且与期望（tenant+域记录+验证代次+token）
// 一致则返回 nil（可推进 draft→verified）；否则返回对应哨兵错误。
//
// 不接受「有任意 TXT」即通过：必须命中**本租户/本域记录/本验证代次**的精确值（v3 §5.1）。
func VerifyTXT(ctx context.Context, r TXTResolver, exp VerifyExpectation) error {
	values, err := r.LookupTXT(ctx, ChallengeRecordName(exp.NormalizedHost))
	if err != nil {
		return err
	}
	want := expectedTXTValue(exp)
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if v == want {
			return nil
		}
		// 命中同一域名但代次/token 不符：明确区分（不当作未命中），提示重新发挑战。
		if strings.Contains(v, "d="+exp.DomainRecordID) && strings.Contains(v, "t="+exp.TenantID) {
			return ErrVerifyGeneration
		}
	}
	return ErrVerifyNoMatch
}

// NewVerificationToken 生成租户专属不可预测验证值（32 hex chars = 16 bytes）。
// 不落日志明文（调用方仅在写入 verification_token 时使用）。
func NewVerificationToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
