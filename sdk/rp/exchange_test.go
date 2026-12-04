package rp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewExchanger_Validation(t *testing.T) {
	_, err := NewExchanger(ExchangerConfig{}, nil)
	require.Error(t, err)
	_, err = NewExchanger(ExchangerConfig{BaseURL: "http://x"}, nil)
	require.Error(t, err)
	_, err = NewExchanger(ExchangerConfig{BaseURL: "http://x", APIKey: "k"}, nil)
	require.NoError(t, err)
}

func TestExchanger_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, exchangePath, r.URL.Path)
		require.Equal(t, "k-123", r.Header.Get("x-api-key"))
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

	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, APIKey: "k-123"}, nil)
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

	ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL + "/", APIKey: "k"}, nil)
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
			ex, err := NewExchanger(ExchangerConfig{BaseURL: srv.URL, APIKey: "k"}, nil)
			require.NoError(t, err)
			_, err = ex.Exchange(context.Background(), "wechat_miniapp", "o", nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantSub)
		})
	}
}

func TestExchanger_ArgValidation(t *testing.T) {
	ex, err := NewExchanger(ExchangerConfig{BaseURL: "http://x", APIKey: "k"}, nil)
	require.NoError(t, err)
	_, err = ex.Exchange(context.Background(), "", "sub", nil)
	require.Error(t, err)
	_, err = ex.Exchange(context.Background(), "iss", "", nil)
	require.Error(t, err)
}
