package svctenant

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/morehao/ark-iam/apps/tenantadmin/dto/dtotenant"
	"github.com/morehao/ark-iam/apps/tenantadmin/testutil"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/credential"
	"github.com/morehao/ark-iam/pkg/model"
	"github.com/morehao/ark-iam/pkg/object/objidentity"
	"gorm.io/gorm"
)

// newSACredentialTestFixture 建服务账号凭据/scope 测试环境：一个租户 + 超级管理员 + 服务账号。
func newSACredentialTestFixture(t *testing.T) (*gorm.DB, string, *model.UserEntity, *model.UserEntity) {
	t.Helper()
	db := testutil.SetupSQLite(t,
		&model.UserEntity{}, &model.RoleEntity{}, &model.UserRoleEntity{}, &model.UserApplicationEntity{},
		&model.ApplicationEntity{}, &model.TenantApplicationEntity{},
		&model.ServiceAccountCredentialEntity{}, &model.ServiceAccountScopeEntity{}, &model.APIResourceEntity{},
		&model.AuditLogEntity{}, &model.DepartmentEntity{}, &model.DepartmentUserEntity{},
	)
	tenantID := "t1"
	admin := seedTestOperator(t, tenantID, true)
	machine := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "svc-cred"}
	if err := db.Create(machine).Error; err != nil {
		t.Fatalf("seed machine: %v", err)
	}
	return db, tenantID, admin, machine
}

func saAdminOp(t *testing.T, tenantID, userID string) (context.Context, objidentity.Operator) {
	t.Helper()
	g := newTestTenantCtx(tenantID, userID)
	return requestCtx(g), operatorOf(g)
}

func TestServiceAccountCredentialCreateClientSecret(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	resp, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "ci-prod",
		Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	})
	if err != nil {
		t.Fatalf("create client_secret credential: %v", err)
	}
	if resp.CredentialID == "" || resp.ClientID != model.BuildServiceAccountClientID(machine.ID) {
		t.Fatalf("create resp identity = %+v", resp)
	}
	if len(resp.Secret) != credential.ClientSecretBytes*2 || resp.SecretPrefix != resp.Secret[:credential.ClientSecretPrefixLen] {
		t.Fatalf("secret shape = len:%d prefix:%q", len(resp.Secret), resp.SecretPrefix)
	}
	if resp.ExpiresAt <= time.Now().Unix() || resp.ExpiresAt > time.Now().Add(91*24*time.Hour).Unix() {
		t.Fatalf("default expiresAt = %d, want ~now+90d", resp.ExpiresAt)
	}

	var row model.ServiceAccountCredentialEntity
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("id = ?", resp.CredentialID).First(&row).Error; err != nil {
		t.Fatalf("load credential: %v", err)
	}
	if row.SecretHash != credential.HashSecret(resp.Secret) || row.SecretPrefix != resp.SecretPrefix {
		t.Errorf("stored secret hash/prefix mismatch hash=%q prefix=%q", row.SecretHash, row.SecretPrefix)
	}
	if row.SecretHash == resp.Secret {
		t.Error("明文 secret 不得落库")
	}
	if row.PublicKeyJWK.Kty != "" {
		t.Errorf("client_secret public_key_jwk must be zero, got %+v", row.PublicKeyJWK)
	}

	// 同一 SA 第二把 client_secret 并存
	if _, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "ci-staging",
		Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	}); err != nil {
		t.Fatalf("create second credential: %v", err)
	}
	list, err := svc.List(ctx, &dtotenant.MachineUserCredentialListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil {
		t.Fatalf("list credentials: %v", err)
	}
	if list.Total != 2 || len(list.List) != 2 {
		t.Fatalf("list total=%d len=%d, want 2", list.Total, len(list.List))
	}
	for _, item := range list.List {
		if item.SecretPrefix == "" || item.Type != model.ServiceAccountCredentialTypeClientSecret || item.ExpiresAt <= 0 || item.CreatedAt <= 0 || item.UpdatedAt <= 0 {
			t.Errorf("list item incomplete: %+v", item)
		}
		if item.PublicKeyFingerprint != "" || item.KeyAlgorithm != "" {
			t.Errorf("client_secret list item must not carry fingerprint/keyAlgorithm: %+v", item)
		}
	}
}

func TestServiceAccountCredentialExpiryBounds(t *testing.T) {
	_, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	now := time.Now()
	// 显式 30 天可接受
	okResp, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "30d",
		Type: model.ServiceAccountCredentialTypeClientSecret, ExpiresAt: now.Add(30 * 24 * time.Hour).Unix(), Operator: op,
	})
	if err != nil || okResp.ExpiresAt != now.Add(30*24*time.Hour).Unix() {
		t.Fatalf("explicit 30d create: resp=%+v err=%v", okResp, err)
	}
	for _, bad := range []int64{now.Add(-time.Hour).Unix(), now.Add(365*24*time.Hour + time.Hour).Unix()} {
		_, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
			MachineUserID: machine.ID, Name: "bad-expiry",
			Type: model.ServiceAccountCredentialTypeClientSecret, ExpiresAt: bad, Operator: op,
		})
		if err != code.GetError(code.ServiceAccountCredentialParamInvalidError) {
			t.Errorf("expiresAt=%d: err=%v, want param invalid", bad, err)
		}
	}
}

func rsaTestJWK(t *testing.T) map[string]any {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa generate: %v", err)
	}
	return map[string]any{
		"kty":     "RSA",
		"n":       base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e":       base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		"alg":     "RS256",
		"use":     "sig",
		"key_ops": []string{"verify"},
	}
}

func ecTestJWK(t *testing.T) map[string]any {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ec generate: %v", err)
	}
	x, y := make([]byte, 32), make([]byte, 32)
	key.X.FillBytes(x)
	key.Y.FillBytes(y)
	return map[string]any{
		"kty": "EC", "crv": "P-256",
		"x":   base64.RawURLEncoding.EncodeToString(x),
		"y":   base64.RawURLEncoding.EncodeToString(y),
		"alg": "ES256",
	}
}

func jsonBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json marshal: %v", err)
	}
	return b
}

func TestServiceAccountCredentialCreatePublicKey(t *testing.T) {
	_, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	for _, tc := range []struct {
		name string
		jwk  map[string]any
		alg  model.ServiceAccountKeyAlgorithm
	}{
		{"RS256", rsaTestJWK(t), model.ServiceAccountKeyAlgorithmRS256},
		{"ES256", ecTestJWK(t), model.ServiceAccountKeyAlgorithmES256},
	} {
		resp, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
			MachineUserID: machine.ID, Name: "pub-" + tc.name,
			Type:         model.ServiceAccountCredentialTypePublicKey,
			PublicKeyJWK: jsonBytes(t, tc.jwk), KeyAlgorithm: tc.alg, Operator: op,
		})
		if err != nil {
			t.Fatalf("create public_key %s: %v", tc.name, err)
		}
		if resp.Secret != "" {
			t.Errorf("public_key create must not return secret")
		}
		list, _ := svc.List(ctx, &dtotenant.MachineUserCredentialListReq{MachineUserID: machine.ID, Operator: op})
		found := false
		for _, item := range list.List {
			if item.CredentialID == resp.CredentialID {
				found = true
				if len(item.PublicKeyFingerprint) != 16 || item.KeyAlgorithm != tc.alg {
					t.Errorf("public_key list item fingerprint/keyAlgorithm = %q/%q", item.PublicKeyFingerprint, item.KeyAlgorithm)
				}
			}
		}
		if !found {
			t.Fatalf("created public_key credential not in list")
		}
	}
}

func TestServiceAccountCredentialPublicKeyInvalid(t *testing.T) {
	_, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	base := rsaTestJWK(t)
	withPrivate := map[string]any{}
	for k, v := range base {
		withPrivate[k] = v
	}
	withPrivate["d"] = "private-material"

	useEnc := map[string]any{}
	for k, v := range base {
		useEnc[k] = v
	}
	useEnc["use"] = "enc"

	noVerifyOps := map[string]any{}
	for k, v := range base {
		noVerifyOps[k] = v
	}
	noVerifyOps["key_ops"] = []string{"sign"}

	badAlg := map[string]any{}
	for k, v := range base {
		badAlg[k] = v
	}
	badAlg["alg"] = "ES256"

	cases := []struct {
		name string
		jwk  any
		alg  model.ServiceAccountKeyAlgorithm
	}{
		{"missing-jwk", nil, model.ServiceAccountKeyAlgorithmRS256},
		{"missing-alg", jsonBytes(t, base), ""},
		{"private-member", jsonBytes(t, withPrivate), model.ServiceAccountKeyAlgorithmRS256},
		{"use-enc", jsonBytes(t, useEnc), model.ServiceAccountKeyAlgorithmRS256},
		{"keyops-sign", jsonBytes(t, noVerifyOps), model.ServiceAccountKeyAlgorithmRS256},
		{"jwk-alg-mismatch", jsonBytes(t, badAlg), model.ServiceAccountKeyAlgorithmRS256},
		{"kty-mismatch", jsonBytes(t, ecTestJWK(t)), model.ServiceAccountKeyAlgorithmRS256},
		{"unknown-alg", jsonBytes(t, base), model.ServiceAccountKeyAlgorithm("PS256")},
	}
	for _, tc := range cases {
		req := &dtotenant.MachineUserCredentialCreateReq{
			MachineUserID: machine.ID, Name: tc.name,
			Type: model.ServiceAccountCredentialTypePublicKey, KeyAlgorithm: tc.alg, Operator: op,
		}
		switch v := tc.jwk.(type) {
		case []byte:
			req.PublicKeyJWK = v
		case nil:
			req.PublicKeyJWK = nil
		}
		if _, err := svc.Create(ctx, req); err != code.GetError(code.ServiceAccountCredentialParamInvalidError) {
			t.Errorf("%s: err=%v, want param invalid", tc.name, err)
		}
	}
}

func TestServiceAccountCredentialRevokeIdempotentAndOwnership(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	created, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "revoke-me",
		Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 同租户另一个服务账号用 A 的 credentialID 撤销 → 按不存在处理，且不得改变原凭据。
	other := &model.UserEntity{TenantID: tenantID, UserType: model.UserTypeMachine, Name: "other-sa"}
	if err := db.Create(other).Error; err != nil {
		t.Fatalf("seed other machine: %v", err)
	}
	if err := svc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{
		MachineUserID: other.ID, CredentialID: created.CredentialID, Operator: op,
	}); err != code.GetError(code.ServiceAccountCredentialNotExistError) {
		t.Fatalf("cross-SA revoke: err=%v, want credential not exist", err)
	}
	var before model.ServiceAccountCredentialEntity
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("id = ?", created.CredentialID).First(&before).Error; err != nil {
		t.Fatalf("reload credential: %v", err)
	}
	if before.RevokedAt != nil {
		t.Fatal("cross-SA revoke must not modify credential")
	}

	// 正确路径：第一次写 revoked_at，第二次仍成功且不覆盖时间。
	if err := svc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{
		MachineUserID: machine.ID, CredentialID: created.CredentialID, Operator: op,
	}); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	var after model.ServiceAccountCredentialEntity
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("id = ?", created.CredentialID).First(&after).Error; err != nil {
		t.Fatalf("reload revoked: %v", err)
	}
	if after.RevokedAt == nil {
		t.Fatal("revoke must set revoked_at")
	}
	firstRevoked := *after.RevokedAt
	time.Sleep(2 * time.Millisecond)
	if err := svc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{
		MachineUserID: machine.ID, CredentialID: created.CredentialID, Operator: op,
	}); err != nil {
		t.Fatalf("idempotent revoke: %v", err)
	}
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("id = ?", created.CredentialID).First(&after).Error; err != nil {
		t.Fatalf("reload after 2nd revoke: %v", err)
	}
	if after.RevokedAt == nil || !after.RevokedAt.Equal(firstRevoked) {
		t.Errorf("idempotent revoke must not overwrite revoked_at: %v -> %v", firstRevoked, after.RevokedAt)
	}
	// 不存在的 credentialID → not exist
	if err := svc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{
		MachineUserID: machine.ID, CredentialID: "no-such", Operator: op,
	}); err != code.GetError(code.ServiceAccountCredentialNotExistError) {
		t.Fatalf("revoke unknown: err=%v, want not exist", err)
	}
}

func TestServiceAccountCredentialRequiresSystemAdmin(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	_ = admin
	member := seedTestOperator(t, tenantID, false)
	ctx, op := saAdminOp(t, tenantID, member.ID)
	svc := NewServiceAccountCredentialSvc(nil)

	if _, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "x",
		Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	}); err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Errorf("non-admin create: err=%v", err)
	}
	if _, err := svc.List(ctx, &dtotenant.MachineUserCredentialListReq{MachineUserID: machine.ID, Operator: op}); err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Errorf("non-admin list: err=%v", err)
	}
	if err := svc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{MachineUserID: machine.ID, CredentialID: "x", Operator: op}); err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Errorf("non-admin revoke: err=%v", err)
	}

	// suspended 的 SA 不允许创建凭据（已有凭据仍可列出/撤销，active 后可创建）
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Model(&model.UserEntity{}).
		Where("id = ?", machine.ID).Update("status", model.UserStatusSuspended).Error; err != nil {
		t.Fatalf("suspend machine: %v", err)
	}
	actx, aop := saAdminOp(t, tenantID, admin.ID)
	if _, err := svc.Create(actx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "suspended", Type: model.ServiceAccountCredentialTypeClientSecret, Operator: aop,
	}); err != code.GetError(code.ServiceAccountCredentialCreateError) {
		t.Errorf("suspended SA create: err=%v, want create error", err)
	}
}

func TestServiceAccountCredentialCrossTenantIsNotFound(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	svc := NewServiceAccountCredentialSvc(nil)
	cred, err := svc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "cross", Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 另一个租户的管理员 + 本租户的 SA / credentialID → 按不存在
	otherAdmin := seedTestOperator(t, "t2", true)
	octx, oop := saAdminOp(t, "t2", otherAdmin.ID)
	if _, err := svc.List(octx, &dtotenant.MachineUserCredentialListReq{MachineUserID: machine.ID, Operator: oop}); err != code.GetError(code.UserNotExistError) {
		t.Errorf("cross-tenant list: err=%v", err)
	}
	if err := svc.Revoke(octx, &dtotenant.MachineUserCredentialRevokeReq{MachineUserID: machine.ID, CredentialID: cred.CredentialID, Operator: oop}); err != code.GetError(code.UserNotExistError) {
		t.Errorf("cross-tenant revoke: err=%v", err)
	}
	_ = db
}

func TestServiceAccountScopeListsCatalogAndFullReplace(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)

	app1 := &model.ApplicationEntity{Code: "app_one", Name: "应用一", Status: model.AppStatusEnable}
	app2 := &model.ApplicationEntity{Code: "app_two", Name: "应用二", Status: model.AppStatusEnable}
	for _, a := range []*model.ApplicationEntity{app1, app2} {
		if err := db.Create(a).Error; err != nil {
			t.Fatalf("seed app: %v", err)
		}
	}
	sub := &model.TenantApplicationEntity{TenantID: tenantID, AppID: app1.ID, Status: model.TenantApplicationStatusEnable}
	if err := db.Create(sub).Error; err != nil {
		t.Fatalf("seed subscription: %v", err)
	}
	resApp := &model.APIResourceEntity{AppID: app1.ID, Audience: "app_one_api", Name: "应用一 API", Status: model.APIResourceStatusEnable}
	resApp2 := &model.APIResourceEntity{AppID: app2.ID, Audience: "app_two_api", Name: "应用二 API", Status: model.APIResourceStatusEnable}
	resAppless := &model.APIResourceEntity{AppID: "", Audience: "rpapi", Name: "只读目录 API", Status: model.APIResourceStatusEnable}
	resDisabled := &model.APIResourceEntity{AppID: "", Audience: "old_api", Name: "停用资源", Status: model.APIResourceStatusDisable}
	for _, r := range []*model.APIResourceEntity{resApp, resApp2, resAppless, resDisabled} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("seed api resource: %v", err)
		}
	}

	svc := NewServiceAccountScopeSvc(nil)
	list, err := svc.List(ctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: op})
	if err != nil {
		t.Fatalf("list scopes: %v", err)
	}
	ids := map[string]bool{}
	for _, it := range list {
		ids[it.ResourceID] = true
		if it.ResourceID == resApp.ID && (it.Name != "应用一 API" || it.Audience != "app_one_api" || it.AppName != "应用一") {
			t.Errorf("app-bound scope item mismatch: %+v", it)
		}
	}
	if !ids[resApp.ID] || !ids[resAppless.ID] {
		t.Fatalf("catalog must contain subscribed app-bound + app-less; got %v", ids)
	}
	if ids[resApp2.ID] || ids[resDisabled.ID] {
		t.Errorf("catalog must exclude unsubscribed app-bound + disabled resource; got %v", ids)
	}

	// 全量替换：r1 授两个（含重复去重），r2 清空（空=不授）
	if err := svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: op, Grants: []dtotenant.MachineUserScopeGrant{
		{ResourceID: resApp.ID, Scopes: []string{"orders.write", "orders.read", "orders.read"}},
		{ResourceID: resAppless.ID, Scopes: []string{}},
	}}); err != nil {
		t.Fatalf("update scopes: %v", err)
	}
	var count int64
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Model(&model.ServiceAccountScopeEntity{}).Where("service_account_id = ?", machine.ID).Count(&count).Error; err != nil {
		t.Fatalf("count scopes: %v", err)
	}
	if count != 2 {
		t.Fatalf("scope rows after update = %d, want 2 (dedupe)", count)
	}
	list2, _ := svc.List(ctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: op})
	for _, it := range list2 {
		if it.ResourceID == resApp.ID && strings.Join(it.Scopes, ",") != "orders.read,orders.write" {
			t.Errorf("granted scopes = %v, want sorted [orders.read orders.write]", it.Scopes)
		}
	}

	// 再次全量替换：旧行物理删（无 tombstone），只留新集合
	if err := svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: op, Grants: []dtotenant.MachineUserScopeGrant{
		{ResourceID: resAppless.ID, Scopes: []string{"directory.read"}},
	}}); err != nil {
		t.Fatalf("update scopes 2: %v", err)
	}
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Model(&model.ServiceAccountScopeEntity{}).Where("service_account_id = ?", machine.ID).Count(&count).Error; err != nil {
		t.Fatalf("count scopes2: %v", err)
	}
	if count != 1 {
		t.Fatalf("scope rows after 2nd update = %d, want 1", count)
	}
	// 无效 scope 语法 / 未知 resourceID → 整单拒绝、原数据不变
	if err := svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: op, Grants: []dtotenant.MachineUserScopeGrant{
		{ResourceID: resAppless.ID, Scopes: []string{"bad scope with space"}},
	}}); err != code.GetError(code.ServiceAccountScopeInvalidError) {
		t.Errorf("bad scope syntax: err=%v", err)
	}
	if err := svc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: op, Grants: []dtotenant.MachineUserScopeGrant{
		{ResourceID: "unknown-resource", Scopes: []string{"x"}},
	}}); err != code.GetError(code.ServiceAccountScopeResourceInvalidError) {
		t.Errorf("unknown resource: err=%v", err)
	}
	if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Model(&model.ServiceAccountScopeEntity{}).Where("service_account_id = ?", machine.ID).Count(&count).Error; err != nil {
		t.Fatalf("count scopes3: %v", err)
	}
	if count != 1 {
		t.Errorf("precheck failure must keep old scopes, count=%d", count)
	}

	// 非管理员被拒
	member := seedTestOperator(t, tenantID, false)
	mctx, mop := saAdminOp(t, tenantID, member.ID)
	if _, err := svc.List(mctx, &dtotenant.MachineUserScopeListReq{MachineUserID: machine.ID, Operator: mop}); err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Errorf("non-admin scope list: err=%v", err)
	}
	if err := svc.Update(mctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: mop}); err != code.GetError(code.UserSystemAdminRequiredError) {
		t.Errorf("non-admin scope update: err=%v", err)
	}
}

func TestServiceAccountAuditWritesActor(t *testing.T) {
	db, tenantID, admin, machine := newSACredentialTestFixture(t)
	ctx, op := saAdminOp(t, tenantID, admin.ID)
	credSvc := NewServiceAccountCredentialSvc(nil)
	scopeSvc := NewServiceAccountScopeSvc(nil)
	machineSvc := NewMachineUserSvc(nil)

	cred, err := credSvc.Create(ctx, &dtotenant.MachineUserCredentialCreateReq{
		MachineUserID: machine.ID, Name: "audit", Type: model.ServiceAccountCredentialTypeClientSecret, Operator: op,
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}
	if err := credSvc.Revoke(ctx, &dtotenant.MachineUserCredentialRevokeReq{MachineUserID: machine.ID, CredentialID: cred.CredentialID, Operator: op}); err != nil {
		t.Fatalf("revoke credential: %v", err)
	}
	res := &model.APIResourceEntity{AppID: "", Audience: "rpapi", Name: "只读目录 API", Status: model.APIResourceStatusEnable}
	if err := db.Create(res).Error; err != nil {
		t.Fatalf("seed resource: %v", err)
	}
	if err := scopeSvc.Update(ctx, &dtotenant.MachineUserScopeUpdateReq{MachineUserID: machine.ID, Operator: op, Grants: []dtotenant.MachineUserScopeGrant{
		{ResourceID: res.ID, Scopes: []string{"directory.read"}},
	}}); err != nil {
		t.Fatalf("scope update: %v", err)
	}
	if err := machineSvc.UpdateStatus(ctx, &dtotenant.MachineUserStatusReq{MachineUserID: machine.ID, Status: model.UserStatusSuspended, Operator: op}); err != nil {
		t.Fatalf("status: %v", err)
	}
	if err := machineSvc.UpdateRoles(ctx, &dtotenant.MachineUserRolesUpdateReq{MachineUserID: machine.ID, AppID: "app-x", RoleIDs: []string{}, Operator: op}); err != nil {
		t.Fatalf("update roles: %v", err)
	}
	if err := machineSvc.Delete(ctx, &dtotenant.MachineUserDeleteReq{MachineUserID: machine.ID, Operator: op}); err != nil {
		t.Fatalf("delete: %v", err)
	}

	for _, want := range []model.AuditAction{
		model.AuditActionServiceAccountCredentialCreate,
		model.AuditActionServiceAccountCredentialRevoke,
		model.AuditActionServiceAccountScopeUpdate,
		model.AuditActionServiceAccountStatusUpdate,
		model.AuditActionServiceAccountRoleReplace,
		model.AuditActionServiceAccountDelete,
	} {
		var rows []model.AuditLogEntity
		if err := db.WithContext(newTestTenantCtx(tenantID, admin.ID)).Where("tenant_id = ? AND action = ?", tenantID, want).Find(&rows).Error; err != nil {
			t.Fatalf("query audit %s: %v", want, err)
		}
		if len(rows) == 0 {
			t.Errorf("missing audit row for %s", want)
			continue
		}
		if rows[0].ActorUserID == "" {
			t.Errorf("audit %s actor_user_id is empty", want)
		}
		if rows[0].ActorUserID != admin.ID {
			t.Errorf("audit %s actor_user_id = %q, want %q", want, rows[0].ActorUserID, admin.ID)
		}
	}
}
