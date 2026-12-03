package model

import (
	"time"

	"github.com/morehao/golib/dbaccess/gormdao"
)

const TableNamePersonEmailVerification = "iam_person_email_verification"

// PersonEmailVerificationState 邮箱验证态（具名枚举，禁 bool）。
type PersonEmailVerificationState string

const (
	// PersonEmailVerificationVerified 已验证（当前生效；可用于 S10 邮箱域发现的可信判定）。
	PersonEmailVerificationVerified PersonEmailVerificationState = "verified"
	// PersonEmailVerificationPending 待验证（已发起、未完成；不可信）。
	PersonEmailVerificationPending PersonEmailVerificationState = "pending"
	// PersonEmailVerificationRevoked 已撤销（换绑/解绑/撤销验证后旧证明立即失效）。
	PersonEmailVerificationRevoked PersonEmailVerificationState = "revoked"
)

// PersonEmailVerificationEntity 是「person + 规范化邮箱」的可信验证记录（v3 §5.8 B1）。
//
// S10 邮箱域发现只推荐归属，其前置是「存在当前生效的可信验证记录」：`state=verified` 且
// 未被换绑/撤销。OP 的 PrimaryEmail 不作为控制权证明，故必须有本表的独立验证态。
//
// 唯一索引 (person_id, normalized_email)：同一邮箱对同一 person 至多一条当前记录（换绑走 revoke 旧行 + 新增）。
type PersonEmailVerificationEntity struct {
	gormdao.BaseEntity
	PersonID        string                       `gorm:"column:person_id;type:varchar(36);not null;default:'';comment:自然人id"`
	NormalizedEmail string                       `gorm:"column:normalized_email;type:varchar(160);not null;default:'';comment:规范化邮箱(lower+域punycode)"`
	State           PersonEmailVerificationState `gorm:"column:state;type:varchar(16);not null;default:'pending';comment:验证态: verified/pending/revoked"`
	VerifiedAt      *time.Time                   `gorm:"column:verified_at;comment:验证通过时间(verified非空)"`
}

func (PersonEmailVerificationEntity) TableName() string {
	return TableNamePersonEmailVerification
}

type PersonEmailVerificationEntityList []PersonEmailVerificationEntity
