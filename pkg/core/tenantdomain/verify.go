package tenantdomain

import (
	"context"
	"time"

	"github.com/morehao/ark-iam/pkg/core/domainauto"
	"github.com/morehao/ark-iam/pkg/model"
)

// EnsureVerificationChallenge 为 draft 域生成/刷新 IAM 归属校验挑战值（写 verification_token +
// challenge_record=`_iam-verify.<host>`；verification_method=dns_txt）。返回期望值供 domainauto 轮询。
//
// 只对 draft 且非 discovery 之外的登录域；不改状态机（推进走 VerifyOwnership/Verify）。代次由调用方给。
func (t *Tx) EnsureVerificationChallenge(ctx context.Context, domainID string, generation int64) (*domainauto.VerifyExpectation, error) {
	d, err := t.loadDomain(ctx, domainID)
	if err != nil {
		return nil, err
	}
	if d.Status != model.DomainStatusDraft {
		return nil, ErrInvalidTransition
	}
	token, err := domainauto.NewVerificationToken()
	if err != nil {
		return nil, err
	}
	host := NormalizeHost(d.Domain)
	if _, err := t.domainDao().UpdateFieldsWithTx(t.scope(ctx), t.DB, d.ID, map[string]any{
		"verification_token":  token,
		"verification_method": model.DomainVerificationDNSTXT,
		"challenge_record":    domainauto.ChallengeRecordName(host),
		"updated_by":          t.Operator,
	}); err != nil {
		return nil, err
	}
	return &domainauto.VerifyExpectation{
		DomainRecordID: d.ID,
		TenantID:       t.TenantID,
		NormalizedHost: host,
		Token:          token,
		Generation:     generation,
	}, nil
}

// VerifyOwnership 轮询 `_iam-verify.<host>` TXT，命中且与期望（tenant+域记录+验证代次+token）一致
// → draft→verified（复用 Verify 状态机语义，仅换挑战记录名）。不改状态机语义。
//
// 返回 (advanced, error)：advanced=true 表示已推进 verified；ErrVerifyNoMatch/ErrVerifyGeneration
// 表示未命中/代次不符（不推进，可重试）。
func (t *Tx) VerifyOwnership(ctx context.Context, domainID string, exp domainauto.VerifyExpectation, resolver domainauto.TXTResolver, now time.Time) (bool, error) {
	if err := domainauto.VerifyTXT(ctx, resolver, exp); err != nil {
		return false, err
	}
	if _, err := t.Verify(ctx, domainID, model.DomainVerificationDNSTXT, exp.Token, now); err != nil {
		return false, err
	}
	return true, nil
}
