package router

import (
	"context"
	"errors"

	"github.com/morehao/ark-iam/apps/auth/core/oauthas"
	"github.com/morehao/ark-iam/apps/auth/middleware"
)

// serviceAccountAdmission 把共享 resource 准入（oauthas.AdmitForServiceAccount）适配成
// middleware.ServiceAccountAdmissionFunc，供 router 装配点注入 ServiceAccountTokenHandler。
//
// oauthas 包 import 本包的兄弟包 middleware（RequestContext）→ middleware 不能 import
// oauthas；router 同时 import 两者，是唯一能在装配点搭桥的位置（lead 裁决 (a)）。
//
// 把 oauthas 的三个准入哨兵错误折算成 middleware 侧的 outcome 枚举（本包同时 import
// 双方，errors.Is 可判）；其它错误（存储错误）原样回传，由 handler 映射为 server_error。
func serviceAccountAdmission(ctx context.Context, in middleware.ServiceAccountAdmissionInput) (middleware.ServiceAccountAdmissionOutcome, error) {
	_, err := oauthas.AdmitForServiceAccount(ctx, oauthas.ServiceAccountAdmissionInput{
		TenantID:         in.TenantID,
		ServiceAccountID: in.ServiceAccountID,
		ResourceID:       in.ResourceID,
		Scopes:           in.Scopes,
		CredentialID:     in.CredentialID,
		Now:              in.Now,
	})
	switch {
	case err == nil:
		return middleware.ServiceAccountAdmitOK, nil
	case errors.Is(err, oauthas.ErrResourceUnavailable):
		return middleware.ServiceAccountAdmitResourceUnavailable, nil
	case errors.Is(err, oauthas.ErrScopeNotAllowed):
		return middleware.ServiceAccountAdmitScopeNotAllowed, nil
	case errors.Is(err, oauthas.ErrAdmissionDenied):
		return middleware.ServiceAccountAdmitDenied, nil
	default:
		return middleware.ServiceAccountAdmitOK, err
	}
}
