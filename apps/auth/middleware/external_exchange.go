// SPDX-License-Identifier: AGPL-3.0-only

package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/apps/auth/service/svcoidc"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
)

// RequireExternalExchange 是外部主体换取入口(POST /v1/auth/external/exchange)的专用策略中间件。
//
// 该入口**只允许带 external:exchange scope 的机器令牌调用**（服务账号 P0 终态）：
// 旧的 API Key 通道放行分支已删除。任意自然人可伪造 openid 换 token，必须拒绝。
//
// 状态码语义：
//   - 401：无/坏令牌（由上游 OIDCAuth 负责，这里兜底）；
//   - 403：非机器令牌、机器令牌没有 external:exchange scope、或令牌 tenant_id 与目标租户不符。
//
// 判定式（设计 §外部主体换取入口）：identity.IsMachine && identity.HasScope("external:exchange")
// 且 token 的 tenant_id 必须等于目标租户。服务层继续校验归属用户是 active machine、租户匹配。
func RequireExternalExchange() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ident := identity.OIDCIdentityFromContext(ctx)
		if ident == nil || !ident.IsMachine || !ident.HasScope("external:exchange") {
			abortForbidden(ctx, "外部身份换取接口需要带 external:exchange scope 的机器令牌")
			return
		}
		if ident.TenantID == "" {
			abortForbidden(ctx, "外部身份换取接口需要机器令牌携带 tenant_id")
			return
		}
		// 显式传入的 tenantId 必须与令牌 tenant_id 一致（缺省的目标租户由服务层按 connector
		// default_tenant_id 解析，服务层同样校验归属用户租户 == 目标租户）。
		if targetTenantID := externalExchangeRequestTenantID(ctx); targetTenantID != "" && targetTenantID != ident.TenantID {
			abortForbidden(ctx, "外部身份换取接口的令牌租户与目标租户不一致")
			return
		}
		// 把已验签 identity 的 tenant_id 交给服务层做「token tenant == 目标租户」的最终比对。
		ctx.Request = ctx.Request.WithContext(svcoidc.WithExternalExchangeTokenTenant(ctx.Request.Context(), ident.TenantID))
		ctx.Next()
	}
}

// externalExchangeRequestTenantID 读取请求体里的 tenantId（可选显式确认）。读完把体恢复，
// 不能破坏 controller 的 ShouldBindJSON。
func externalExchangeRequestTenantID(ctx *gin.Context) string {
	if ctx.Request == nil || ctx.Request.Body == nil {
		return ""
	}
	body, err := io.ReadAll(ctx.Request.Body)
	if err != nil {
		return ""
	}
	ctx.Request.Body = io.NopCloser(bytes.NewReader(body))
	var payload struct {
		TenantID string `json:"tenantId"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	return payload.TenantID
}

func abortForbidden(ctx *gin.Context, msg string) {
	ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"code":      code.AuthExternalExchangeForbiddenError,
		"requestID": gincontext.GetRequestID(ctx),
		"msg":       msg,
		"data":      nil,
	})
}
