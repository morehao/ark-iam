package mcpverify

// T17 最终复验：真实 gateway 上确认 `73061cc` 的实时同意审计落库，
// 并经平台管理 API `GET /v1/platform/oauth-audit-logs` 读取（actionType=consent）。
//
// 前置：T16 的 setup + flow/deep 已在该 gateway/DB 上执行（至少一条 consent.approve）；
// env: MCP_VERIFY_T17_AUDIT=1 + 平台 admin 凭据。

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestT17_ConsentAuditLogs(t *testing.T) {
	if envTrim("MCP_VERIFY_T17_AUDIT") != "1" {
		t.Skip("MCP_VERIFY_T17_AUDIT!=1：T17 审计查询默认跳过（由 T17 编排显式开启）")
	}
	h := newHarness(t)
	adminUser := mustEnv(t, envT16AdminUser, "平台 admin 用户名")
	adminPass := mustEnv(t, envT16AdminPass, "平台 admin 口令")

	accessToken, _, _ := accessTokenViaLogin(t, h, defaultOIDCClientID, defaultOIDCRedirectURI, "openid", adminUser, adminPass, "")

	raw := h.apiOK(http.MethodGet, "/v1/platform/oauth-audit-logs?actionType=consent&pageSize=20", accessToken, nil)
	var resp struct {
		List []struct {
			AuditLogID string `json:"auditLogID"`
			CreatedAt  int64  `json:"createdAt"`
			ActorName  string `json:"actorName"`
			ActionType string `json:"actionType"`
			Target     string `json:"target"`
			TenantName string `json:"tenantName"`
			Detail     string `json:"detail"`
		} `json:"list"`
		Total int64 `json:"total"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("oauth-audit-logs 响应 data 解析失败：%v raw=%s", err, truncate(string(raw), 500))
	}
	if resp.Total < 1 || len(resp.List) == 0 {
		t.Fatalf("oauth-audit-logs actionType=consent 无记录（期望至少一条 consent.approve）：raw=%s", truncate(string(raw), 500))
	}
	found := false
	for _, it := range resp.List {
		if it.ActionType != "consent" {
			continue
		}
		if strings.Contains(it.Detail, "grantID") || strings.Contains(it.Detail, "grant") {
			found = true
			t.Logf("audit item: actionType=%s target=%s actor=%s tenant=%s detail=%s", it.ActionType, it.Target, it.ActorName, it.TenantName, truncate(it.Detail, 220))
			break
		}
	}
	if !found {
		t.Fatalf("consent 审计里没有带 grant 信息的明细：raw=%s", truncate(string(raw), 600))
	}
	t.Logf("GET /v1/platform/oauth-audit-logs?actionType=consent → total=%d，至少有 1 条带 grant 的 consent.approve 审计", resp.Total)

	// deny 是可选验证：真实 gateway 流程未提交 deny；如已有记录一并输出（不强制存在）。
	denyRaw := h.apiOK(http.MethodGet, "/v1/platform/oauth-audit-logs?actionType=deny&pageSize=5", accessToken, nil)
	var denyResp struct {
		Total int64            `json:"total"`
		List  []map[string]any `json:"list"`
	}
	_ = json.Unmarshal(denyRaw, &denyResp)
	t.Logf("GET /v1/platform/oauth-audit-logs?actionType=deny → total=%d（真实 gateway 未提交 deny；deny 审计由 TestConsentAuditApproveAndDeny 单测覆盖）", denyResp.Total)
}
