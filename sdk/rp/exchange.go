package rp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// ExternalProfile 是可选的外部身份建档资料（透传给统一账号建档）。
//
// 字段口径与 ark-iam 服务端 dtoexternal.ExternalProfile 一致；由 SDK 统一承载，
// 消费方无需再复制一份请求结构。
type ExternalProfile struct {
	UnionID     string `json:"unionid,omitempty"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	Email       string `json:"email,omitempty"`
}

// ExternalExchangeResult 是外部主体换取入口的响应（对应服务端 dtoexternal.ExternalExchangeResp）。
type ExternalExchangeResult struct {
	// AccessToken 是 ark-iam 签发的 RS256 access JWT（含 person_id/user_id/tenant_id 私有 claim）。
	AccessToken string
	// ExpiresIn 是 access token 有效期（秒）。
	ExpiresIn int64
	// TokenType 固定 "Bearer"。
	TokenType string
	// PersonID 是 ark-iam 统一自然人 ID，消费方用它写业务表的 person_ref。
	PersonID string
}

// Exchanger 把外部主体（如微信 openid）换取为 ark-iam 签发的 access token + personId。
//
// 抽成接口便于消费方单测注入 mock；生产用 NewExchanger 构造。
type Exchanger interface {
	Exchange(ctx context.Context, issuer, externalSubject string, profile *ExternalProfile) (*ExternalExchangeResult, error)
}

// TokenProvider 是外部主体换取入口的取令牌接口。
//
// Token 返回可用的 access token（通常注入 *TokenClient：它自带 900s 令牌缓存、并发刷新与
// 提前续期）；Invalidate 丢弃缓存令牌（Exchange 收到 401 后调用，随后只重试一次）。
// 与 directory.TokenProvider 同形（两方法），*TokenClient 可同时满足两处注入。
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
	Invalidate()
}

// ExchangerConfig 是外部主体换取客户端的配置。
//
// 该入口仅允许服务端机器调用（服务账号 machine token），绝不暴露给终端直连：
// 否则任意人可伪造 openid 换取到他人 token（越权登录）。
// 调用方用 TokenProvider 取 Bearer token——推荐注入 *TokenClient，并配置
// Resource="iam_exchange"、Scopes=[]string{"external:exchange"}（server 端按 external:exchange
// scope 门禁放行；普通机器 token 会被拒绝）。
type ExchangerConfig struct {
	// BaseURL 是 ark-iam 服务基地址，如 http://iam:8081。
	BaseURL string
	// TokenProvider 提供调用方服务账号的 Bearer token（必填，构造时校验）。
	TokenProvider TokenProvider
}

// exchangePath 是 ark-iam 外部身份换取入口的路由。
const exchangePath = "/v1/auth/external/exchange"

// exchanger 是 Exchanger 的 HTTP 实现。
type exchanger struct {
	baseURL string
	tokens  TokenProvider
	client  *http.Client
}

var _ Exchanger = (*exchanger)(nil)
var _ TokenProvider = (*TokenClient)(nil)

// NewExchanger 构造外部主体换取客户端。BaseURL / TokenProvider 为空时报错（构造即失败，不延后到请求）。
// hc 为 nil 时用带 DefaultHTTPTimeout 的默认 client。
func NewExchanger(cfg ExchangerConfig, hc *http.Client) (Exchanger, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, errors.New("rp: exchanger requires baseURL")
	}
	if cfg.TokenProvider == nil {
		return nil, errors.New("rp: exchanger requires tokenProvider")
	}
	if hc == nil {
		hc = &http.Client{Timeout: DefaultHTTPTimeout}
	}
	return &exchanger{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		tokens:  cfg.TokenProvider,
		client:  hc,
	}, nil
}

// Exchange 调 ark-iam external/exchange。每次请求前从 TokenProvider 取 Bearer token；
// 收到 401 时 Invalidate 后只重试一次（仍失败即报错），其它错误不重试、不降级、不自签。
// 任何非 2xx / 信封 code!=0 / 缺 accessToken 或 personId 都返回错误——降级策略由消费方决定。
func (e *exchanger) Exchange(ctx context.Context, issuer, externalSubject string, profile *ExternalProfile) (*ExternalExchangeResult, error) {
	if issuer == "" {
		return nil, errors.New("rp: exchange requires issuer")
	}
	if externalSubject == "" {
		return nil, errors.New("rp: exchange requires externalSubject")
	}
	reqBody := struct {
		Issuer          string           `json:"issuer"`
		ExternalSubject string           `json:"externalSubject"`
		Profile         *ExternalProfile `json:"profile,omitempty"`
	}{Issuer: issuer, ExternalSubject: externalSubject, Profile: profile}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("rp: marshal exchange request: %w", err)
	}

	token, err := e.tokens.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("rp: get exchange token: %w", err)
	}
	status, body, err := e.post(ctx, payload, token)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		// 401：令牌可能被撤销/过期。Invalidate 后只重试一次（TokenClient 会重新取令牌）。
		e.tokens.Invalidate()
		token, err = e.tokens.Token(ctx)
		if err != nil {
			return nil, fmt.Errorf("rp: get exchange token after 401: %w", err)
		}
		status, body, err = e.post(ctx, payload, token)
		if err != nil {
			return nil, err
		}
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("rp: exchange returned %d: %s", status, truncate(string(body), 256))
	}

	var env struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			AccessToken string `json:"accessToken"`
			ExpiresIn   int64  `json:"expiresIn"`
			TokenType   string `json:"tokenType"`
			PersonID    string `json:"personId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("rp: decode exchange body: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("rp: exchange biz error: code=%d msg=%s", env.Code, env.Msg)
	}
	if env.Data.AccessToken == "" || env.Data.PersonID == "" {
		return nil, fmt.Errorf("rp: exchange missing accessToken/personId: %s", truncate(string(body), 256))
	}
	return &ExternalExchangeResult{
		AccessToken: env.Data.AccessToken,
		ExpiresIn:   env.Data.ExpiresIn,
		TokenType:   env.Data.TokenType,
		PersonID:    env.Data.PersonID,
	}, nil
}

// post 发一次 exchange 请求，返回状态码与响应体（已读全文、已关 body）。
func (e *exchanger) post(ctx context.Context, payload []byte, token string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+exchangePath, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, fmt.Errorf("rp: new exchange request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := e.client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("rp: call exchange: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("rp: read exchange body: %w", err)
	}
	return resp.StatusCode, body, nil
}
