package oauthas_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/morehao/ark-iam/pkg/model"
)

// TestConsentAuditApproveAndDeny 验证实时同意链路的 consent.approve / consent.deny 审计：
// 动作、租户、grant/资源目标、CIMD 兼容的 client_id_hash 与 detail 均落库，且不记录凭证原文。
func TestConsentAuditApproveAndDeny(t *testing.T) {
	e := newTestEnv(t, nil)
	cookie := e.newSession(e.tenantA.ID)

	flow := e.approve(testClientID, testResourceA, testScopeRead, testState, cookie)
	grant := e.currentGrantFor(e.tenantA.ID, e.person.ID, model.OAuthClientKindRegistered, testClientID, e.resourceA.ID)
	require.NotNil(t, grant)
	require.NotEmpty(t, flow.code)

	var approve model.AuditLogEntity
	require.NoError(t, e.rawDB().Where("action = ?", model.AuditActionConsentApprove).Order("created_at ASC").Take(&approve).Error)
	require.Equal(t, model.AuditTargetTypeOAuthGrant, approve.TargetType)
	require.Equal(t, grant.ID, approve.TargetID)
	require.Equal(t, e.tenantA.ID, approve.TenantID)
	require.Equal(t, testClientID, approve.ClientID)
	require.NotEmpty(t, approve.ClientIDHash)
	require.Equal(t, e.person.ID, approve.ActorPersonID)
	require.Equal(t, e.memberA.ID, approve.ActorUserID)
	require.Contains(t, approve.Detail, `"grantID"`)
	require.NotContains(t, approve.Detail, flow.code, "审计不得记录授权码原文")

	// deny：不写 grant，但必须写 consent.deny 审计。
	verifier, _ := newPKCE()
	q := e.authorizeQuery(testClientID, testRedirectURI, testResourceA, testScopeRead, "ark-state-deny", verifier)
	token, _ := e.consentURLFor(q, cookie)
	status, body, _ := e.postConsent(token, "deny", cookie, nil)
	require.Equal(t, 200, status, "deny body: %v", body)

	var deny model.AuditLogEntity
	require.NoError(t, e.rawDB().Where("action = ?", model.AuditActionConsentDeny).Order("created_at ASC").Take(&deny).Error)
	require.Equal(t, e.tenantA.ID, deny.TenantID)
	require.Equal(t, e.resourceA.ID, deny.TargetID)
	require.Equal(t, testClientID, deny.ClientID)
	require.NotEmpty(t, deny.ClientIDHash)
	require.Contains(t, deny.Detail, `"decision":"deny"`)
}
