package rp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubTokenProvider 是 TokenProvider 的测试桩：按调用次序返回 tokens。
type stubTokenProvider struct {
	tokens      []string
	calls       int
	invalidated int
}

func (s *stubTokenProvider) Token(context.Context) (string, error) {
	idx := s.calls
	if idx >= len(s.tokens) {
		idx = len(s.tokens) - 1
	}
	s.calls++
	if idx < 0 {
		return "", errors.New("no token")
	}
	return s.tokens[idx], nil
}

func (s *stubTokenProvider) Invalidate() { s.invalidated++ }

// errTokenProvider 永远返回错的 TokenProvider（验证 Token 失败立即报错，不发请求）。
type errTokenProvider struct{}

func (errTokenProvider) Token(context.Context) (string, error) { return "", errors.New("token fail") }
func (errTokenProvider) Invalidate()                           {}

func TestNewExchanger_Validation(t *testing.T) {
	_, err := NewExchanger(ExchangerConfig{}, nil)
	require.Error(t, err)
	_, err = NewExchanger(ExchangerConfig{BaseURL: "http://x"}, nil)
	require.Error(t, err, "缺少 TokenProvider 必须构造失败")
	ex, err := NewExchanger(ExchangerConfig{BaseURL: "http://x", TokenProvider: &stubTokenProvider{tokens: []string{"t"}}}, nil)
	require.NoError(t, err)
	require.NotNil(t, ex)
}

func TestExchanger_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, exchangePath, r.URL.Path)
		require.Equal(t, "Bearer tok-1", r.Header.Get("Authorization"))
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var req struct {
			Issuer          string           `json:"issuer"`
			ExternalSubject string           `json:"externalSubject"`
			Profile         *ExternalProfile `json:"profile"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		assert.Equal(t, "wechat_miniapp", req.Issuer)
		assert.Equal(t, "openid-abc", req.ExternalSubject)
		require.NotNil(t, req.Profile)
		assert.Equal(t, "union-xyz", req.Profile.UnionID)

		_, _ = fmt.Fprint(w, `{"code":0,"msg":"ok","data":{"accessToken":"at","expiresIn":7200,"tokenType":"Bearer","personId":"p-1"}}`)
	}))
	defer srv.Close()

	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: &stubTokenProvider{tokens: []string{"tok-1"}}}, nil)
	require.NoError(t, err)
	res, err := ex.Exchange(context.Background(), "wechat_miniapp", "openid-abc", &ExternalProfile{UnionID: "union-xyz"})
	require.NoError(t, err)
	assert.Equal(t, "at", res.AccessToken)
	assert.Equal(t, int64(7200), res.ExpiresIn)
	assert.Equal(t, "Bearer", res.TokenType)
	assert.Equal(t, "p-1", res.PersonID)
}

func TestExchanger_TrailingSlashBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, exchangePath, r.URL.Path) // 不应出现双斜杠
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"accessToken":"at","personId":"p"}}`)
	}))
	defer srv.Close()

	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL + "/", TokenProvider: &stubTokenProvider{tokens: []string{"tok"}}}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
	require.NoError(t, err)
}

func TestExchanger_Errors(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		wantSub string
	}{
		{"non-2xx", http.StatusForbidden, `{"code":1,"msg":"forbidden"}`, "returned 403"},
		{"biz-code", http.StatusOK, `{"code":500,"msg":"boom","data":{}}`, "biz error"},
		{"missing-token", http.StatusOK, `{"code":0,"data":{"personId":"p"}}`, "missing accessToken"},
		{"missing-person", http.StatusOK, `{"code":0,"data":{"accessToken":"at"}}`, "missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: &stubTokenProvider{tokens: []string{"tok"}}}, nil)
			require.NoError(t, err)
			_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSub)
		})
	}
}

func TestExchanger_ArgValidation(t *testing.T) {
	ex, err := NewExchanger(ExchangerConfig{BaseURL: "http://x", TokenProvider: &stubTokenProvider{tokens: []string{"tok"}}}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "", "sub", nil)
	require.Error(t, err)
	_, err = ex.Exchange(context.Background(), "iss", "", nil)
	require.Error(t, err)
}

// TestExchanger_401InvalidateRetryOnce 断言 401 时 Invalidate 后只重试一次，且第二次带新 token。
func TestExchanger_401InvalidateRetryOnce(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		if atomic.LoadInt32(&requests) == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"error":"invalid_token"}`)
			return
		}
		require.Equal(t, "Bearer tok-2", r.Header.Get("Authorization"))
		_, _ = fmt.Fprint(w, `{"code":0,"data":{"accessToken":"at","personId":"p"}}`)
	}))
	defer srv.Close()

	provider := &stubTokenProvider{tokens: []string{"tok-1", "tok-2"}}
	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: provider}, nil)
	require.NoError(t, err)
	res, err := ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
	require.NoError(t, err)
	assert.Equal(t, "at", res.AccessToken)
	assert.Equal(t, int32(2), atomic.LoadInt32(&requests), "401 后必须只重试一次")
	assert.Equal(t, 2, provider.calls)
	assert.Equal(t, 1, provider.invalidated)
}

// TestExchanger_401StillFailsAfterOneRetry 断言重试后仍 401 则失败（不多次重试）。
func TestExchanger_401StillFailsAfterOneRetry(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":"invalid_token"}`)
	}))
	defer srv.Close()

	provider := &stubTokenProvider{tokens: []string{"tok-1", "tok-2"}}
	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: provider}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "401")
	assert.Equal(t, int32(2), atomic.LoadInt32(&requests), "恰好两次请求：原始 + 一次重试")
	assert.Equal(t, 1, provider.invalidated)
}

// TestExchanger_Non401NoRetry 断言非 401 错误（如 403）不重试、不 Invalidate。
func TestExchanger_Non401NoRetry(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"error":"access_denied"}`)
	}))
	defer srv.Close()

	provider := &stubTokenProvider{tokens: []string{"tok-1", "tok-2"}}
	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: provider}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
	require.Error(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&requests), "非 401 不得重试")
	assert.Equal(t, 0, provider.invalidated)
}

// TestExchanger_TokenProviderError 断言取 token 失败直接返回错误，不发请求。
func TestExchanger_TokenProviderError(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
	}))
	defer srv.Close()

	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, TokenProvider: errTokenProvider{}}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token fail")
	assert.Equal(t, int32(0), atomic.LoadInt32(&requests))
}
