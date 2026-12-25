package oauthas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"gorm.io/gorm"

	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/glog"
)

func consentModeLabel(existing bool) string {
	if existing {
		return "expand"
	}
	return "first"
}

// writeConsentAudit 写入一条同意/拒绝审计（best-effort：失败只记日志，不阻断协议响应）。
//
// 与 svcoauthas.RecordAudit 同口径：
//   - 复用 iam_audit_log；client_id 超过 64 字节（CIMD URL）时只落 client_id_hash，
//     不截断写入；
//   - 不记录任何原始凭证（code/token/secret），detail 只含 grant/resource/scope/version。
//
// db 非 nil 时（approve 的同一事务）使用同一连接写入；nil 时用 adapter 基础库连接。
func (a *Adapter) writeConsentAudit(ctx context.Context, db *gorm.DB, action model.AuditAction, tx *authRequestTx, grantID string, version int, detail map[string]any) {
	if a == nil || tx == nil || ctx == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			glog.Errorf(ctx, "[oauthas.writeConsentAudit] panic recovered, action:%s, panic:%v", action, r)
		}
	}()

	clientID := tx.ClientID
	clientIDHash := ""
	if clientID != "" {
		sum := sha256.Sum256([]byte(clientID))
		clientIDHash = hex.EncodeToString(sum[:])
		if len(clientID) > 64 {
			clientID = ""
		}
	}
	detailJSON := ""
	if len(detail) > 0 {
		if raw, err := json.Marshal(detail); err == nil {
			detailJSON = string(raw)
		}
	}
	targetID := grantID
	if targetID == "" {
		targetID = tx.ResourceID
	}
	entity := &model.AuditLogEntity{
		ActorPersonID: tx.PersonID,
		ActorUserID:   tx.TenantMemberID,
		TenantID:      tx.TenantID,
		ClientID:      clientID,
		ClientIDHash:  clientIDHash,
		Action:        action,
		TargetType:    model.AuditTargetTypeOAuthGrant,
		TargetID:      targetID,
		Result:        model.AuditResultSuccess,
		Detail:        detailJSON,
		CreatedBy:     tx.TenantMemberID,
	}
	if db == nil {
		db = a.baseDB(ctx)
	}
	if db == nil {
		return
	}
	cctx := dbclient.CrossTenantContext(ctx)
	if err := db.WithContext(cctx).Create(entity).Error; err != nil {
		glog.Errorf(ctx, "[oauthas.writeConsentAudit] insert fail, action:%s, err:%v", action, err)
	}
}
