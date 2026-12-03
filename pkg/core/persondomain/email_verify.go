package persondomain

import (
	"context"
	"errors"
	"time"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"gorm.io/gorm"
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
