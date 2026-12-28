package directory

import (
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/morehao/ark-iam/contract"
	"github.com/morehao/ark-iam/pkg/code"
	"github.com/morehao/ark-iam/pkg/identity"
	"github.com/morehao/golib/biz/gcontext/gincontext"
)

// 搜索路由组的独立鉴权链（设计 §7.1 第 3 步）：
//
//	OIDCAuth（签名/签发者/有效期/目录专属 audience）
//	→ RequireDirectorySearchToken（身份存在 + tenant_id + 服务账号 token profile）
//	→ RequireDirectorySearchScope（每个端点的端点权限）。
//
// 刻意不走旧的 RequireDirectoryRead：旧 directory.read 不自动升级为新的细粒度 scope。

// RequireDirectorySearchToken 校验验签身份存在、带 tenant_id、且是服务账号 token profile。
func RequireDirectorySearchToken() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ident := identity.OIDCIdentityFromContext(ctx)
		if ident == nil {
			abort(ctx, http.StatusUnauthorized, code.RpDirectoryUnauthorizedError,
				code.GetError(code.RpDirectoryUnauthorizedError).Msg)
			return
		}
		if ident.TenantID == "" {
			abort(ctx, http.StatusForbidden, code.RpDirectoryForbiddenError, "令牌未携带租户作用域")
			return
		}
		if ident.TokenProfile != contract.TokenProfileResourceClientCredentials {
			abort(ctx, http.StatusForbidden, code.RpDirectoryForbiddenError, "需要服务账号令牌")
			return
		}
		ctx.Next()
	}
}

// RequireDirectorySearchScope 要求令牌携带给定 endpoint scope（全部都要有）。
func RequireDirectorySearchScope(scopes ...string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		ident := identity.OIDCIdentityFromContext(ctx)
		if ident == nil {
			abort(ctx, http.StatusUnauthorized, code.RpDirectoryUnauthorizedError,
				code.GetError(code.RpDirectoryUnauthorizedError).Msg)
			return
		}
		for _, s := range scopes {
			if !ident.HasScope(s) {
				abort(ctx, http.StatusForbidden, code.RpDirectoryForbiddenError, "缺少 "+s+" 权限")
				return
			}
		}
		ctx.Next()
	}
}

// searchErrorCodeNumber 把 SearchError 映射到 pkg/code 的数值错误码。
func searchErrorCodeNumber(se *SearchError) int {
	switch se.Status {
	case http.StatusBadRequest:
		switch se.Reason {
		case "invalid_filter", "":
			return code.RpDirectorySearchInvalidFilterError
		case "query_too_complex":
			return code.RpDirectorySearchQueryTooComplexError
		case "invalid_cursor":
			return code.RpDirectorySearchInvalidCursorError
		case "expand_limit":
			return code.RpDirectorySearchExpandLimitError
		}
		return code.RpDirectoryBadRequestError
	case http.StatusForbidden:
		return code.RpDirectoryForbiddenError
	case http.StatusUnauthorized:
		return code.RpDirectoryUnauthorizedError
	case http.StatusTooManyRequests:
		return code.RpDirectorySearchTooManyRequestsError
	default:
		return code.RpDirectoryUnavailableError
	}
}

// writeSearchError 输出统一错误信封（400/401/403/429/503）。
// data.reason 承载 400 的细分 reason（invalid_filter 等）。
func writeSearchError(ctx *gin.Context, se *SearchError) {
	errorCode := searchErrorCodeNumber(se)
	msg := se.Msg
	if msg == "" {
		msg = errMsg(errorCode)
	}
	body := gin.H{
		"code":      errorCode,
		"requestID": gincontext.GetRequestID(ctx),
		"msg":       msg,
		"data":      nil,
	}
	if se.Reason != "" && se.Status == http.StatusBadRequest {
		body["data"] = gin.H{"reason": string(se.Reason)}
	}
	if se.Status == http.StatusTooManyRequests {
		secs := int(math.Ceil(se.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		ctx.Header("Retry-After", strconv.Itoa(secs))
	}
	ctx.AbortWithStatusJSON(se.Status, body)
}

func errMsg(errorCode int) string {
	if e := code.GetError(errorCode); e.Msg != "" {
		return e.Msg
	}
	return "目录服务暂不可用"
}
