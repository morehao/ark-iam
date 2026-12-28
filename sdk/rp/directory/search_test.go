package directory

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sdkSearchEnvelope 模拟服务端成功信封 {code:0,data:...}.
func sdkSearchEnvelope(t *testing.T, data any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"code": 0, "requestID": "rid", "msg": "success", "data": data})
	require.NoError(t, err)
	return string(b)
}

func TestSearchMembers_SingleRequestAndJSON(t *testing.T) {
	var calls atomic.Int32
	var gotPath, gotMethod, gotCT string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sdkSearchEnvelope(t, map[string]any{
			"list": []map[string]any{{"userID": "u1", "name": "张三", "status": "active", "userType": "member"}},
			"page": map[string]any{"hasMore": false},
		})))
	}))
	defer srv.Close()

	c := newClient(t, srv.URL, nil)
	resp, err := c.SearchMembers(context.Background(), &MemberSearchReq{
		Filter: &MemberFilter{Phone: &EqFilter{Eq: "+8613800000000"}},
		Page:   PageRequest{Limit: 5},
	})
	require.NoError(t, err)
	require.Len(t, resp.List, 1)
	assert.Equal(t, "u1", resp.List[0].UserID)
	assert.Equal(t, int32(1), calls.Load(), "一次搜索只发一次请求")
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/directory/members/search", gotPath)
	assert.Contains(t, gotCT, "application/json")
	// 请求 JSON 中 page.limit 与 phone.eq 被编码。
	assert.Equal(t, float64(5), gotBody["page"].(map[string]any)["limit"])
	f := gotBody["filter"].(map[string]any)["phone"].(map[string]any)
	assert.Equal(t, "+8613800000000", f["eq"])
}

func TestMemberByPhone_ZeroOneMany(t *testing.T) {
	for _, tc := range []struct {
		name  string
		rows  []map[string]any
		wantE error
	}{
		{"zero", nil, ErrNotFound},
		{"one", []map[string]any{{"userID": "u1", "name": "张三"}}, nil},
		{"many", []map[string]any{{"userID": "u1"}, {"userID": "u2"}}, ErrAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var limit float64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				limit = body["page"].(map[string]any)["limit"].(float64)
				_, _ = w.Write([]byte(sdkSearchEnvelope(t, map[string]any{
					"list": tc.rows, "page": map[string]any{"hasMore": false},
				})))
			}))
			defer srv.Close()
			c := newClient(t, srv.URL, nil)
			m, err := c.MemberByPhone(context.Background(), "+8613800000000")
			assert.Equal(t, float64(2), limit, "MemberByPhone 必须 limit=2")
			if tc.wantE != nil {
				require.ErrorIs(t, err, tc.wantE)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, m)
			assert.Equal(t, "u1", m.UserID)
		})
	}
}

func TestMemberByEmail_OneRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(sdkSearchEnvelope(t, map[string]any{
			"list": []map[string]any{{"userID": "u1"}}, "page": map[string]any{"hasMore": false},
		})))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, nil)
	m, err := c.MemberByEmail(context.Background(), "zhang@example.com")
	require.NoError(t, err)
	assert.Equal(t, "u1", m.UserID)
	assert.Equal(t, int32(1), calls.Load())
}

func TestSearchErrorClassification(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   error
	}{
		{400, `{"code":106010,"msg":"invalid_filter","data":{"reason":"invalid_filter"}}`, ErrInvalidFilter},
		{400, `{"code":106011,"msg":"x","data":{"reason":"query_too_complex"}}`, ErrQueryTooComplex},
		{400, `{"code":106012,"msg":"x","data":{"reason":"invalid_cursor"}}`, ErrInvalidCursor},
		{400, `{"code":106013,"msg":"x","data":{"reason":"expand_limit"}}`, ErrExpandLimit},
		{401, `{"code":401,"msg":"invalid token"}`, ErrUnauthorized},
		{403, `{"code":403,"msg":"forbidden"}`, ErrForbidden},
		{404, `{"code":404,"msg":"not found"}`, ErrSearchUnsupported},
		{503, `{"code":503,"msg":"unavailable"}`, ErrUnavailable},
	}
	for _, tc := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		c := newClient(t, srv.URL, nil)
		_, err := c.SearchMembers(context.Background(), &MemberSearchReq{})
		require.Error(t, err, "status=%d", tc.status)
		assert.Truef(t, errors.Is(err, tc.want), "status=%d want=%v got=%v", tc.status, tc.want, err)
		// 搜索 404 绝不能映射成 ErrNotFound。
		if tc.status == 404 {
			assert.False(t, errors.Is(err, ErrNotFound))
		}
		srv.Close()
	}
}

func TestSearchRateLimitRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"code":106014,"msg":"too many contact lookups"}`))
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, nil)
	_, err := c.SearchMembers(context.Background(), &MemberSearchReq{})
	require.ErrorIs(t, err, ErrTooManyRequests)
	var rl *RateLimitError
	require.ErrorAs(t, err, &rl)
	assert.Equal(t, 7*time.Second, rl.RetryAfter)
}

// 搜索关闭自动重试：即使 Config.Retry=3，一次 5xx 只发一次请求。
func TestSearchNoRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, func(cfg *Config) { cfg.Retry = 3; cfg.StaleOnError = time.Minute })
	_, err := c.SearchMembers(context.Background(), &MemberSearchReq{})
	require.ErrorIs(t, err, ErrUnavailable)
	assert.Equal(t, int32(1), calls.Load(), "搜索不自动重试")
}

// 搜索不读写旧成员缓存（也不做 stale 降级）。
func TestSearchDoesNotTouchMemberCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/directory/members":
			_, _ = w.Write([]byte(`{"list":[{"userID":"cached-u","name":"旧缓存","status":"active","userType":"member"}],"missing":[]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/directory/members/search":
			_, _ = w.Write([]byte(sdkSearchEnvelope(t, map[string]any{
				"list": []map[string]any{{"userID": "search-u", "name": "搜索", "status": "active", "userType": "member"}},
				"page": map[string]any{"hasMore": false},
			})))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := newClient(t, srv.URL, nil)
	// 先用旧 GET 填充成员缓存。
	m, err := c.Member(context.Background(), "cached-u")
	require.NoError(t, err)
	require.Equal(t, "cached-u", m.UserID)
	c.mu.Lock()
	nBefore := len(c.members)
	c.mu.Unlock()
	require.Equal(t, 1, nBefore)

	_, err = c.SearchMembers(context.Background(), &MemberSearchReq{})
	require.NoError(t, err)

	c.mu.Lock()
	nAfter := len(c.members)
	_, cached := c.members["search-u"]
	c.mu.Unlock()
	assert.Equal(t, nBefore, nAfter, "搜索不写入旧成员缓存")
	assert.False(t, cached, "搜索结果不进入旧成员缓存")
}
