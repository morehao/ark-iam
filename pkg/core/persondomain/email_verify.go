package persondomain

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
)

// 验证 token 形态策略（非落库字典值，集中于此）。
const (
	// emailVerifyTokenBytes 验证 token 随机字节数（32 字节 = 256 bit 熵，高熵机密）。
	emailVerifyTokenBytes = 32
	// EmailVerifyTokenTTL 是验证链接的默认有效期（一次性 token 过期即失效）。
	EmailVerifyTokenTTL = 24 * time.Hour
)

// 哨兵错误：回调确认失败的可预期业务边界（调用方映射到对应错误码）。
var (
	// ErrEmailVerifyTokenInvalid token 不存在/已消费/非 pending（含摘要查不到记录）。
	ErrEmailVerifyTokenInvalid = errors.New("persondomain: email verification token invalid")
	// ErrEmailVerifyTokenExpired token 已过期。
	ErrEmailVerifyTokenExpired = errors.New("persondomain: email verification token expired")
)

// MarkEmailVerified 记录/更新「person + 规范化邮箱」为 verified（可信验证记录，S10 前置 B1）。
// 唯一 (person_id, normalized_email)：存在则改 verified，否则新建。换绑/解绑走 RevokeEmail。
func MarkEmailVerified(ctx context.Context, db *gorm.DB, personID, email string, now time.Time) error {
	norm := normalizeEmail(email)
	if personID == "" || norm == "" {
		return errors.New("persondomain: personID/email 不能为空")
	}
	cross := dbclient.CrossTenantContext(ctx)
	var existing model.PersonEmailVerificationEntity
	err := db.WithContext(cross).Where("person_id = ? AND normalized_email = ? AND deleted_at IS NULL", personID, norm).First(&existing).Error
	if err == nil {
		return db.WithContext(cross).Model(&model.PersonEmailVerificationEntity{}).Where("id = ?", existing.ID).
			Updates(map[string]any{"state": model.PersonEmailVerificationVerified, "verified_at": now}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	row := &model.PersonEmailVerificationEntity{PersonID: personID, NormalizedEmail: norm, State: model.PersonEmailVerificationVerified, VerifiedAt: &now}
	return db.WithContext(cross).Create(row).Error
}

// RevokeEmail 撤销「person + 规范化邮箱」的可信验证记录（换绑/解绑/撤销验证：旧证明立即失效）。
func RevokeEmail(ctx context.Context, db *gorm.DB, personID, email string) error {
	norm := normalizeEmail(email)
	cross := dbclient.CrossTenantContext(ctx)
	return db.WithContext(cross).Model(&model.PersonEmailVerificationEntity{}).
		Where("person_id = ? AND normalized_email = ? AND deleted_at IS NULL", personID, norm).
		Updates(map[string]any{"state": model.PersonEmailVerificationRevoked, "verified_at": nil}).Error
}

// IsEmailTrusted 判定「person + 规范化邮箱」是否有当前生效的可信验证记录（state=verified）。
// 供 persondomain.SetEmailTrusted 装配（组合根注入）。
func IsEmailTrusted(ctx context.Context, db *gorm.DB, personID, email string) bool {
	norm := normalizeEmail(email)
	if personID == "" || norm == "" {
		return false
	}
	var cnt int64
	if err := db.WithContext(dbclient.CrossTenantContext(ctx)).Model(&model.PersonEmailVerificationEntity{}).
		Where("person_id = ? AND normalized_email = ? AND state = ? AND deleted_at IS NULL", personID, norm, model.PersonEmailVerificationVerified).
		Count(&cnt).Error; err != nil {
		return false // fail-closed：查不到即不可信
	}
	return cnt > 0
}

// StartEmailVerification 发起对「person + 邮箱」的验证：生成一次性高熵 token，落一条 pending 记录
// （只存 token 摘要与过期时间），返回**明文 token**（仅发信时回显一次，调用方负责投递/丢弃）。
//
// 语义：
//   - 同一 (person, 规范化邮箱) 若已存在记录（pending 或 verified 或 revoked），复用该行：重置为
//     pending + 新 token 摘要 + 过期时间，并清空 verified_at/consumed_at —— 重新发起即重发新链接，
//     旧 token 摘要被覆盖（旧链接立即失效）。
//   - 返回 token 明文与过期时间；token 明文绝不落库/日志。
//
// requireSession 之外不校验「是否已是 verified」：重复发起无害（重发新链接），确认后照常 verified。
func StartEmailVerification(ctx context.Context, db *gorm.DB, personID, email string, now time.Time, ttl time.Duration) (token string, expiresAt time.Time, err error) {
	norm := normalizeEmail(email)
	if personID == "" || norm == "" {
		return "", time.Time{}, errors.New("persondomain: personID/email 不能为空")
	}
	if ttl <= 0 {
		ttl = EmailVerifyTokenTTL
	}
	raw, err := credential.GenerateSecret(emailVerifyTokenBytes)
	if err != nil {
		return "", time.Time{}, err
	}
	hash := credential.HashSecret(raw)
	exp := now.Add(ttl)
	cross := dbclient.CrossTenantContext(ctx)

	var existing model.PersonEmailVerificationEntity
	qerr := db.WithContext(cross).Where("person_id = ? AND normalized_email = ? AND deleted_at IS NULL", personID, norm).First(&existing).Error
	if qerr == nil {
		// 复用既有行：重置为 pending + 新 token（覆盖旧摘要使旧链接失效）。
		if err := db.WithContext(cross).Model(&model.PersonEmailVerificationEntity{}).Where("id = ?", existing.ID).
			Updates(map[string]any{
				"state":       model.PersonEmailVerificationPending,
				"token_hash":  hash,
				"expires_at":  exp,
				"verified_at": nil,
				"consumed_at": nil,
			}).Error; err != nil {
			return "", time.Time{}, err
		}
		return raw, exp, nil
	}
	if !errors.Is(qerr, gorm.ErrRecordNotFound) {
		return "", time.Time{}, qerr
	}
	row := &model.PersonEmailVerificationEntity{
		PersonID:        personID,
		NormalizedEmail: norm,
		State:           model.PersonEmailVerificationPending,
		TokenHash:       hash,
		ExpiresAt:       &exp,
	}
	if err := db.WithContext(cross).Create(row).Error; err != nil {
		return "", time.Time{}, err
	}
	return raw, exp, nil
}

// ConfirmEmailVerification 用回调带回的明文 token 完成验证：按摘要定位 pending 记录 →
// 校验未过期/未消费 → 一次性消费（consumed_at 置位）并 MarkEmailVerified。
//
// 返回：
//   - nil：确认成功（记录转 verified）；
//   - ErrEmailVerifyTokenInvalid：摘要查不到记录 / 非 pending / 已消费；
//   - ErrEmailVerifyTokenExpired：已过期；
//   - 其它：存储错误（原样返回，不降级）。
func ConfirmEmailVerification(ctx context.Context, db *gorm.DB, token string, now time.Time) error {
	raw := ""
	if token != "" {
		raw = token
	}
	hash := credential.HashSecret(raw)
	cross := dbclient.CrossTenantContext(ctx)

	var rec model.PersonEmailVerificationEntity
	qerr := db.WithContext(cross).Where("token_hash = ? AND deleted_at IS NULL", hash).First(&rec).Error
	if errors.Is(qerr, gorm.ErrRecordNotFound) {
		return ErrEmailVerifyTokenInvalid
	}
	if qerr != nil {
		return qerr
	}
	if rec.State != model.PersonEmailVerificationPending || rec.ConsumedAt != nil {
		return ErrEmailVerifyTokenInvalid
	}
	if rec.ExpiresAt == nil || now.After(*rec.ExpiresAt) {
		return ErrEmailVerifyTokenExpired
	}
	// 一次性消费 + 转 verified + 记 consumed_at（同一行）。
	if err := db.WithContext(cross).Model(&model.PersonEmailVerificationEntity{}).Where("id = ?", rec.ID).
		Updates(map[string]any{
			"state":       model.PersonEmailVerificationVerified,
			"verified_at": now,
			"consumed_at": now,
		}).Error; err != nil {
		return err
	}
	return nil
}
