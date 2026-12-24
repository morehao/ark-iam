package svcoauthas

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
)

// AuditEvent 授权/同意/管理操作审计入参（复用 iam_audit_log，不写原始凭证）。
//
// 顶层字段落到 audit_log 的结构化列；Detail 以 JSON 落 detail 文本。
// ClientID 超过 64 字节（CIMD HTTPS URL，最长 512）时不落 client_id 列（避免截断成
// 错误的半截 URL），只在 client_id_hash 写 sha256；T3 新加的列即为此用。
type AuditEvent struct {
	Action     model.AuditAction
	TargetType model.AuditTargetType
	TargetID   string
	TenantID   string
	ClientID   string
	Detail     map[string]any
	Operator   objidentity.Operator
}

// RecordAudit 写一条授权审计（best-effort；失败只记日志、不阻断业务）。
//
// 显式 CrossTenantContext 写入：审计是跨租户旁路，且调用方 ctx 可能只带请求租户作用域。
// 后续 T7/T12 的 consent.approve / consent.deny 审计也应复用本方法（会写 client_id_hash）。
func (s *Service) RecordAudit(ctx context.Context, e AuditEvent) {
	s.recordAuditWithGetter(ctx, s.getter(), e)
}

// recordAuditWithGetter 用指定 DBGetter 写审计：事务内调用方必须传 txGetter，
// 使审计与业务写入同一连接/事务（SQLite 同事务内另开连接会 table locked；PG 亦只有
// 同事务才能随回滚撤销审计）。
func (s *Service) recordAuditWithGetter(ctx context.Context, getter gormdao.DBGetter, e AuditEvent) {
	if ctx == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			glog.Errorf(ctx, "[svcoauthas.RecordAudit] panic recovered, action:%s, panic:%v", e.Action, r)
		}
	}()

	detail := ""
	if len(e.Detail) > 0 {
		if raw, err := json.Marshal(e.Detail); err == nil {
			detail = string(raw)
		}
	}
	clientID := e.ClientID
	clientIDHash := ""
	if clientID != "" {
		sum := sha256.Sum256([]byte(clientID))
		clientIDHash = hex.EncodeToString(sum[:])
		if len(clientID) > 64 {
			// 既有 client_id 列只有 varchar(64)，长 CIMD URL 只落摘要，不截断写入。
			clientID = ""
		}
	}
	entity := &model.AuditLogEntity{
		ActorPersonID: e.Operator.PersonID,
		ActorUserID:   e.Operator.UserID,
		TenantID:      e.TenantID,
		ClientID:      clientID,
		ClientIDHash:  clientIDHash,
		Action:        e.Action,
		TargetType:    e.TargetType,
		TargetID:      e.TargetID,
		Result:        model.AuditResultSuccess,
		IP:            e.Operator.ClientIP,
		UserAgent:     e.Operator.UserAgent,
		Detail:        detail,
		CreatedBy:     e.Operator.UserID,
	}
	if getter == nil {
		getter = s.getter()
	}
	if err := dao.NewAuditLogDao(dao.WithDBGetter(getter)).Insert(dbclient.CrossTenantContext(ctx), entity); err != nil {
		glog.Errorf(ctx, "[svcoauthas.RecordAudit] insert fail, action:%s, err:%v", e.Action, err)
	}
}
