package svctenant

import (
	"context"
	"crypto/elliptic"
	"encoding/base64"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/pkg/audit"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/dao"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/golib/dbaccess/gormdao"
	"github.com/morehao/golib/glog"
	"github.com/morehao/golib/gutil"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	serviceAccountCredentialDefaultTTL = 90 * 24 * time.Hour
	serviceAccountCredentialMaxTTL     = 365 * 24 * time.Hour
	serviceAccountCredentialNameMaxLen = 128
)

// ServiceAccountCredentialSvc 服务账号凭据管理（租户端，系统管理员门槛）。
type ServiceAccountCredentialSvc interface {
	Create(ctx context.Context, req *dtotenant.MachineUserCredentialCreateReq) (*dtotenant.MachineUserCredentialCreateResp, error)
	List(ctx context.Context, req *dtotenant.MachineUserCredentialListReq) (*dtotenant.MachineUserCredentialListResp, error)
	Revoke(ctx context.Context, req *dtotenant.MachineUserCredentialRevokeReq) error
}

type serviceAccountCredentialSvc struct {
	db gormdao.DBGetter
}

var _ ServiceAccountCredentialSvc = (*serviceAccountCredentialSvc)(nil)

func NewServiceAccountCredentialSvc(db gormdao.DBGetter) ServiceAccountCredentialSvc {
	if db == nil {
		db = dbclient.IamDB
	}
	return &serviceAccountCredentialSvc{db: db}
}

func (svc *serviceAccountCredentialSvc) credentialDao() *dao.ServiceAccountCredentialDao {
	return dao.NewServiceAccountCredentialDao(dao.WithDBGetter(svc.db))
}

// loadMachineUser 复用服务账号服务的不存在判定（跨租户/非服务账号均按不存在）。
func (svc *serviceAccountCredentialSvc) loadMachineUser(ctx context.Context, tenantID, machineUserID string) (*model.UserEntity, error) {
	return (&machineUserSvc{db: svc.db}).loadMachineUser(ctx, tenantID, machineUserID)
}

// Create 创建服务账号凭据。
//
// 凭据类型：client_secret 由服务端生成 32 字节随机 secret（只展示一次，库里只存 SHA-256 摘要与前缀）；
// public_key 只存公开 JWK（白名单载具，拒绝私钥成员等）。expires_at 缺省 now+90d、最大 now+365d。
func (svc *serviceAccountCredentialSvc) Create(ctx context.Context, req *dtotenant.MachineUserCredentialCreateReq) (*dtotenant.MachineUserCredentialCreateResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.ServiceAccountCredentialCreateError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	machineUser, err := svc.loadMachineUser(ctx, tenantID, req.MachineUserID)
	if err != nil {
		return nil, err
	}
	// 服务账号 active 才允许创建凭据（suspended 时已有凭据仍可列出与撤销，恢复 active 后可创建）。
	if machineUser.Status != model.UserStatusActive {
		return nil, code.GetError(code.ServiceAccountCredentialCreateError)
	}

	if strings.TrimSpace(req.Name) == "" || len([]rune(req.Name)) > serviceAccountCredentialNameMaxLen {
		return nil, code.GetError(code.ServiceAccountCredentialParamInvalidError)
	}

	now := time.Now()
	expiresAt, ok := resolveServiceAccountCredentialExpiresAt(now, req.ExpiresAt)
	if !ok {
		return nil, code.GetError(code.ServiceAccountCredentialParamInvalidError)
	}

	operatorID := req.Operator.UserID
	entity := &model.ServiceAccountCredentialEntity{
		TenantID:         tenantID,
		ServiceAccountID: req.MachineUserID,
		Name:             req.Name,
		CredentialType:   req.Type,
		ExpiresAt:        expiresAt,
		CreatedBy:        operatorID,
		UpdatedBy:        operatorID,
	}
	resp := &dtotenant.MachineUserCredentialCreateResp{
		ClientID:  model.BuildServiceAccountClientID(req.MachineUserID),
		Name:      req.Name,
		Type:      req.Type,
		ExpiresAt: expiresAt.Unix(),
	}

	switch req.Type {
	case model.ServiceAccountCredentialTypeClientSecret:
		rawSecret, err := credential.GenerateSecret(credential.ClientSecretBytes)
		if err != nil {
			glog.Errorf(ctx, "[svcsaCredential.Create] GenerateSecret fail, err:%v", err)
			return nil, code.GetError(code.ServiceAccountCredentialCreateError)
		}
		entity.SecretHash = credential.HashSecret(rawSecret)
		entity.SecretPrefix = credential.Prefix(rawSecret, credential.ClientSecretPrefixLen)
		resp.Secret = rawSecret
		resp.SecretPrefix = entity.SecretPrefix
	case model.ServiceAccountCredentialTypePublicKey:
		jwk, err := validateServiceAccountPublicKeyJWK(req.PublicKeyJWK, req.KeyAlgorithm)
		if err != nil {
			glog.Errorf(ctx, "[svcsaCredential.Create] invalid public key JWK: %v", err)
			return nil, code.GetError(code.ServiceAccountCredentialParamInvalidError)
		}
		entity.PublicKeyJWK = jwk
		entity.KeyAlgorithm = req.KeyAlgorithm
		resp.KeyAlgorithm = req.KeyAlgorithm
	default:
		return nil, code.GetError(code.ServiceAccountCredentialParamInvalidError)
	}

	txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
		// 凭据创建与删除服务账号/scope 替换串行：事务内 SELECT ... FOR UPDATE 锁 iam_user 的 SA 行。
		var locked model.UserEntity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND tenant_id = ? AND user_type = ? AND deleted_at IS NULL", req.MachineUserID, tenantID, model.UserTypeMachine).
			First(&locked).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return code.GetError(code.UserNotExistError)
			}
			return err
		}
		return svc.credentialDao().WithTx(tx).Insert(ctx, entity)
	})
	if txErr != nil {
		if txErr == code.GetError(code.UserNotExistError) {
			return nil, txErr
		}
		glog.Errorf(ctx, "[svcsaCredential.Create] transaction fail, err:%v, req:%s", txErr, gutil.ToJsonString(req))
		return nil, code.GetError(code.ServiceAccountCredentialCreateError)
	}
	resp.CredentialID = entity.ID

	audit.WriteAudit(ctx, audit.AuditEntry{
		Action:     model.AuditActionServiceAccountCredentialCreate,
		TenantID:   tenantID,
		Result:     model.AuditResultSuccess,
		TargetType: model.AuditTargetTypeServiceAccountCredential,
		TargetID:   entity.ID,
		Detail:     gutil.ToJsonString(map[string]any{"serviceAccountID": req.MachineUserID, "name": req.Name, "type": req.Type}),
		Operator:   req.Operator,
	})
	return resp, nil
}

// resolveServiceAccountCredentialExpiresAt 解析过期时间：0=now+90d；允许 (now, now+365d]。
func resolveServiceAccountCredentialExpiresAt(now time.Time, expiresAtUnix int64) (time.Time, bool) {
	if expiresAtUnix == 0 {
		return now.Add(serviceAccountCredentialDefaultTTL), true
	}
	expiresAt := time.Unix(expiresAtUnix, 0)
	if !expiresAt.After(now) {
		return time.Time{}, false
	}
	if expiresAt.After(now.Add(serviceAccountCredentialMaxTTL)) {
		return time.Time{}, false
	}
	return expiresAt, true
}

// List 列出某服务账号的全部凭据（含已撤销/已过期；不返回 secret/hash）。
func (svc *serviceAccountCredentialSvc) List(ctx context.Context, req *dtotenant.MachineUserCredentialListReq) (*dtotenant.MachineUserCredentialListResp, error) {
	if err := requireSystemAdmin(ctx, req.Operator, code.ServiceAccountCredentialListError); err != nil {
		return nil, err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if _, err := svc.loadMachineUser(ctx, tenantID, req.MachineUserID); err != nil {
		return nil, err
	}

	list, err := svc.credentialDao().GetListByCond(ctx, &dao.ServiceAccountCredentialCond{
		BaseCond:         &gormdao.BaseCond{OrderField: "created_at DESC, id DESC"},
		TenantID:         tenantID,
		ServiceAccountID: req.MachineUserID,
	})
	if err != nil {
		glog.Errorf(ctx, "[svcsaCredential.List] dao GetListByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return nil, code.GetError(code.ServiceAccountCredentialListError)
	}
	respList := make([]dtotenant.MachineUserCredentialListItem, 0, len(list))
	for _, v := range list {
		item := dtotenant.MachineUserCredentialListItem{
			CredentialID:     v.ID,
			ServiceAccountID: v.ServiceAccountID,
			Name:             v.Name,
			Type:             v.CredentialType,
			SecretPrefix:     v.SecretPrefix,
			KeyAlgorithm:     v.KeyAlgorithm,
			LastUsedAt:       timePtrUnix(v.LastUsedAt),
			ExpiresAt:        v.ExpiresAt.Unix(),
			RevokedAt:        timePtrUnix(v.RevokedAt),
			CreatedAt:        v.CreatedAt.Unix(),
			UpdatedAt:        v.UpdatedAt.Unix(),
		}
		if v.CredentialType == model.ServiceAccountCredentialTypePublicKey {
			item.PublicKeyFingerprint = v.PublicKeyJWK.Fingerprint()
		}
		respList = append(respList, item)
	}
	return &dtotenant.MachineUserCredentialListResp{List: respList, Total: int64(len(respList))}, nil
}

// Revoke 幂等撤销一条凭据：仅当 revoked_at IS NULL 时写当前时间，不覆盖已有撤销时间；
// 不删行（保留审计）。查询必须同时带 tenant_id + service_account_id + id。
func (svc *serviceAccountCredentialSvc) Revoke(ctx context.Context, req *dtotenant.MachineUserCredentialRevokeReq) error {
	if err := requireSystemAdmin(ctx, req.Operator, code.ServiceAccountCredentialRevokeError); err != nil {
		return err
	}
	tenantID := dbclient.TenantIDFromContext(ctx)
	if _, err := svc.loadMachineUser(ctx, tenantID, req.MachineUserID); err != nil {
		return err
	}

	cond := &dao.ServiceAccountCredentialCond{
		BaseCond:         &gormdao.BaseCond{ID: req.CredentialID},
		TenantID:         tenantID,
		ServiceAccountID: req.MachineUserID,
	}
	cred, err := svc.credentialDao().GetByCond(ctx, cond)
	if err != nil {
		glog.Errorf(ctx, "[svcsaCredential.Revoke] dao GetByCond fail, err:%v, req:%s", err, gutil.ToJsonString(req))
		return code.GetError(code.ServiceAccountCredentialRevokeError)
	}
	if cred == nil {
		return code.GetError(code.ServiceAccountCredentialNotExistError)
	}

	if cred.RevokedAt == nil {
		txErr := svc.db(ctx).Transaction(func(tx *gorm.DB) error {
			var row model.ServiceAccountCredentialEntity
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND tenant_id = ? AND service_account_id = ?", req.CredentialID, tenantID, req.MachineUserID).
				First(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return code.GetError(code.ServiceAccountCredentialNotExistError)
				}
				return err
			}
			if row.RevokedAt != nil {
				return nil
			}
			now := time.Now()
			return tx.Model(&model.ServiceAccountCredentialEntity{}).
				Where("id = ? AND tenant_id = ? AND service_account_id = ? AND revoked_at IS NULL", req.CredentialID, tenantID, req.MachineUserID).
				Select("revoked_at", "updated_by").
				Updates(&model.ServiceAccountCredentialEntity{RevokedAt: &now, UpdatedBy: req.Operator.UserID}).Error
		})
		if txErr != nil {
			if txErr == code.GetError(code.ServiceAccountCredentialNotExistError) {
				return txErr
			}
			glog.Errorf(ctx, "[svcsaCredential.Revoke] transaction fail, err:%v, req:%s", txErr, gutil.ToJsonString(req))
			return code.GetError(code.ServiceAccountCredentialRevokeError)
		}
	}

	audit.WriteAudit(ctx, audit.AuditEntry{
		Action:     model.AuditActionServiceAccountCredentialRevoke,
		TenantID:   tenantID,
		Result:     model.AuditResultSuccess,
		TargetType: model.AuditTargetTypeServiceAccountCredential,
		TargetID:   cred.ID,
		Operator:   req.Operator,
	})
	return nil
}

// validateServiceAccountPublicKeyJWK 校验 public_key 凭据的公开 JWK 与 keyAlgorithm。
// 白名单字段由 model.ParseServiceAccountPublicKeyJWK 在解析阶段把关（未知字段/私钥成员直接拒绝）。
func validateServiceAccountPublicKeyJWK(raw []byte, algorithm model.ServiceAccountKeyAlgorithm) (model.ServiceAccountPublicKeyJWK, error) {
	if len(raw) == 0 {
		return model.ServiceAccountPublicKeyJWK{}, errors.New("publicKeyJWK is required")
	}
	jwk, err := model.ParseServiceAccountPublicKeyJWK(raw)
	if err != nil {
		return model.ServiceAccountPublicKeyJWK{}, err
	}
	switch algorithm {
	case model.ServiceAccountKeyAlgorithmRS256:
		if jwk.Kty != "RSA" {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("kty must be RSA for RS256")
		}
		if jwk.Alg != "" && jwk.Alg != string(algorithm) {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("jwk alg does not match keyAlgorithm")
		}
		if jwk.N == "" || jwk.E == "" {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("RSA JWK requires n/e")
		}
		nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
		if err != nil || new(big.Int).SetBytes(nBytes).BitLen() < 2048 {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("RSA modulus must be >= 2048 bits")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
		if err != nil {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("invalid RSA exponent")
		}
		e := new(big.Int).SetBytes(eBytes).Int64()
		if e < 3 || e > 1<<31-1 {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("invalid RSA exponent")
		}
	case model.ServiceAccountKeyAlgorithmES256:
		if jwk.Kty != "EC" || jwk.Crv != "P-256" {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("EC P-256 JWK required for ES256")
		}
		if jwk.Alg != "" && jwk.Alg != string(algorithm) {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("jwk alg does not match keyAlgorithm")
		}
		if jwk.X == "" || jwk.Y == "" {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("EC JWK requires x/y")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
		if err != nil {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("invalid EC x")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(jwk.Y)
		if err != nil {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("invalid EC y")
		}
		x, y := new(big.Int).SetBytes(xBytes), new(big.Int).SetBytes(yBytes)
		if !elliptic.P256().IsOnCurve(x, y) {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("EC point is not on P-256")
		}
	default:
		return model.ServiceAccountPublicKeyJWK{}, errors.New("keyAlgorithm must be RS256 or ES256")
	}
	if jwk.Use != "" && jwk.Use != "sig" {
		return model.ServiceAccountPublicKeyJWK{}, errors.New("use must be sig")
	}
	if len(jwk.KeyOps) > 0 {
		hasVerify := false
		for _, op := range jwk.KeyOps {
			switch op {
			case "verify":
				hasVerify = true
			case "sign", "decrypt", "wrapKey":
				return model.ServiceAccountPublicKeyJWK{}, errors.New("key_ops must not contain sign/decrypt/wrapKey")
			}
		}
		if !hasVerify {
			return model.ServiceAccountPublicKeyJWK{}, errors.New("key_ops must include verify")
		}
	}
	return jwk, nil
}

// timePtrUnix *time.Time -> *int64（unix 秒）。nil 原样返回。
func timePtrUnix(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	v := t.Unix()
	return &v
}
