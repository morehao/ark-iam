package oauthclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	o "authelia.com/provider/oauth2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/morehao/ark-iam/apps/auth/core/oauthclient"
	"github.com/morehao/ark-iam/apps/auth/testutil"
	"github.com/morehao/ark-iam/pkg/dbclient"
	"github.com/morehao/ark-iam/pkg/model"
)

type cimdEnv struct {
	t   *testing.T
	db  *gorm.DB
	now time.Time
}

func newCIMDEnv(t *testing.T) *cimdEnv {
	t.Helper()
	db := testutil.SetupSQLite(t, &model.OAuthCIMDClientEntity{}, &model.OAuthTrustDomainEntity{})
	return &cimdEnv{t: t, db: db, now: time.Now().UTC()}
}

func (c *cimdEnv) addTrust(domain string, status model.OAuthTrustDomainStatus) {
	c.t.Helper()
	require.NoError(c.t, c.db.WithContext(dbclient.CrossTenantContext(context.Background())).Create(&model.OAuthTrustDomainEntity{
		Domain: domain, Purpose: model.OAuthTrustDomainPurposeCIMD, Status: status,
	}).Error)
}

func (c *cimdEnv) resolver(hc *http.Client) *oauthclient.Resolver {
	return oauthclient.NewResolver(oauthclient.Config{
		DB:         c.db,
		HTTPClient: hc,
		Now:        func() time.Time { return c.now },
	})
}

func (c *cimdEnv) cacheRow(clientID string) *model.OAuthCIMDClientEntity {
	c.t.Helper()
	row, err := dGetCache(c.db, clientID)
	require.NoError(c.t, err)
	return row
}

func dGetCache(db *gorm.DB, clientID string) (*model.OAuthCIMDClientEntity, error) {
	var row model.OAuthCIMDClientEntity
	err := db.WithContext(dbclient.CrossTenantContext(context.Background())).Where("client_id = ?", clientID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

type cimdDocServer struct {
	url   string
	hits  int32
	mu    sync.Mutex
	close func()
}

// startDocServer 启动 TLS CIMD 文档站点；mutate 可以改文档或返回自定义响应。
func startDocServer(t *testing.T, mutate func(host string, doc map[string]any) (int, string, []byte)) (*cimdDocServer, *http.Client) {
	t.Helper()
	ds := &cimdDocServer{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ds.mu.Lock()
		ds.hits++
		ds.mu.Unlock()
		doc := map[string]any{
			"client_id":                  "https://" + r.Host + r.URL.Path,
			"client_name":                "CIMD Test Client",
			"redirect_uris":              []string{"https://cimd-client.example/callback"},
			"token_endpoint_auth_method": "none",
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"application_type":           "native",
			"scope":                      "orders:read offline_access",
		}
		status := http.StatusOK
		contentType := "application/json"
		var body []byte
		if mutate != nil {
			status, contentType, body = mutate(r.Host, doc)
		}
		if body == nil {
			body, _ = json.Marshal(doc)
		}
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	ds.url = srv.URL + "/client.json"
	ds.close = srv.Close

	guarded := o.NewSpecialUseAddressGuardedHTTPClient(o.WithSpecialUseAddressGuardAllowLoopback(netip.MustParseAddr("127.0.0.1")))
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	return ds, guarded.StandardClient()
}

func TestValidateClientID(t *testing.T) {
	valid := []string{
		"https://client.example.org/client.json",
		"https://client.example.org:8443/a/b.json?x=1",
	}
	for _, id := range valid {
		require.NoError(t, oauthclient.ValidateClientID(id), id)
	}
	invalid := []string{
		"",
		"http://client.example.org/client.json",
		"https://user:pass@client.example.org/client.json",
		"https://client.example.org/client.json#frag",
		"https://client.example.org/",
		"https://client.example.org",
		"https://client.example.org/a/../b.json",
		"https://client.example.org/a/%2e%2e/b.json",
		"https://client.example.org/client.json ",
		"https://client.example.org/client.json\n",
		"https://" + strings.Repeat("a", 600) + ".example.org/client.json",
	}
	for _, id := range invalid {
		err := oauthclient.ValidateClientID(id)
		require.Error(t, err, "client_id %q should be rejected", id)
		require.ErrorIs(t, err, oauthclient.ErrInvalidClientID, id)
	}
}

func TestResolveSuccessCacheAndTrust(t *testing.T) {
	e := newCIMDEnv(t)
	e.addTrust("127.0.0.1", model.OAuthTrustDomainStatusEnable)
	ds, hc := startDocServer(t, nil)
	r := e.resolver(hc)

	doc, err := r.Resolve(context.Background(), ds.url)
	require.NoError(t, err)
	require.Equal(t, ds.url, doc.ClientID)
	require.Equal(t, "CIMD Test Client", doc.Metadata.ClientName)
	require.Equal(t, "127.0.0.1", doc.SourceHost)
	require.Equal(t, model.TokenEndpointAuthMethodNone, doc.Metadata.TokenEndpointAuthMethod)
	require.Equal(t, model.RedirectURIList{"https://cimd-client.example/callback"}, doc.Metadata.RedirectURIs)
	require.Equal(t, "native", doc.Metadata.ApplicationType)
	require.False(t, doc.FromCache)
	require.Equal(t, int32(1), ds.hits)

	// 缓存写入 iam_oauth_cimd_client（未过期）。
	row := e.cacheRow(ds.url)
	require.NotNil(t, row)
	require.Equal(t, "127.0.0.1", row.SourceHost)
	require.WithinDuration(t, e.now.Add(oauthclient.DefaultCacheTTL), row.ExpiresAt, time.Second)

	// 命中缓存：不发起网络抓取。
	doc2, err := r.Resolve(context.Background(), ds.url)
	require.NoError(t, err)
	require.True(t, doc2.FromCache)
	require.Equal(t, int32(1), ds.hits, "second resolve must hit cache")

	// 缓存过期后重新抓取（缓存 upsert 更新）。
	e.now = e.now.Add(oauthclient.DefaultCacheTTL + time.Minute)
	doc3, err := r.Resolve(context.Background(), ds.url)
	require.NoError(t, err)
	require.False(t, doc3.FromCache)
	require.Equal(t, int32(2), ds.hits)

	// 信任域被停用：即使缓存仍在也拒绝（先校验信任域再读缓存）。
	e.now = time.Now().UTC()
	require.NoError(t, e.db.WithContext(dbclient.CrossTenantContext(context.Background())).
		Model(&model.OAuthTrustDomainEntity{}).Where("domain = ?", "127.0.0.1").
		Update("status", model.OAuthTrustDomainStatusDisable).Error)
	_, err = r.Resolve(context.Background(), ds.url)
	require.ErrorIs(t, err, oauthclient.ErrUntrustedDomain)

	// 未登记域。
	e.addTrust("trusted.example.com", model.OAuthTrustDomainStatusEnable)
	_, err = r.Resolve(context.Background(), "https://untrusted.example.com/client.json")
	require.ErrorIs(t, err, oauthclient.ErrUntrustedDomain)
}

func TestResolveFailClosedNoStale(t *testing.T) {
	e := newCIMDEnv(t)
	e.addTrust("127.0.0.1", model.OAuthTrustDomainStatusEnable)
	fail := false
	ds, hc := startDocServer(t, func(host string, doc map[string]any) (int, string, []byte) {
		if fail {
			return http.StatusInternalServerError, "application/json", []byte(`{}`)
		}
		return 0, "", nil
	})
	r := e.resolver(hc)

	_, err := r.Resolve(context.Background(), ds.url)
	require.NoError(t, err)
	require.NotNil(t, e.cacheRow(ds.url))

	// 缓存过期 + 抓取失败（500）→ 失败即拒，不回落过期缓存。
	e.now = e.now.Add(oauthclient.DefaultCacheTTL + time.Minute)
	fail = true
	_, err = r.Resolve(context.Background(), ds.url)
	require.Error(t, err)
	require.ErrorIs(t, err, oauthclient.ErrFetchFailed)

	// 首次抓取即失败：不写缓存。
	freshURL := ds.url + "?fresh=1"
	_, err = r.Resolve(context.Background(), freshURL)
	require.Error(t, err)
	require.Nil(t, e.cacheRow(freshURL))
}

func TestResolveSSRFDefaultBlocksLoopback(t *testing.T) {
	e := newCIMDEnv(t)
	e.addTrust("127.0.0.1", model.OAuthTrustDomainStatusEnable)

	var hits int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"client_id":"https://` + r.Host + r.URL.Path + `","redirect_uris":["https://cimd.example/cb"],"token_endpoint_auth_method":"none","grant_types":["authorization_code"],"response_types":["code"]}`))
	}))
	defer srv.Close()

	// 使用测试站点 CA（TLS 可验证）+ **不放行回环** 的 special-use 防护客户端：
	// 若没有地址防护就会真的连上并把 hits 变成 1。
	guarded := o.NewSpecialUseAddressGuardedHTTPClient()
	guarded.HTTPClient.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	hc := guarded.StandardClient()

	r := e.resolver(hc)
	_, err := r.Resolve(context.Background(), srv.URL+"/client.json")
	require.Error(t, err, "default guarded client must refuse loopback CIMD fetches")
	require.Equal(t, int32(0), hits, "SSRF guard must reject before connecting")
}

func TestResolveMetadataValidation(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(host string, doc map[string]any) (int, string, []byte)
	}{
		{"client_id_mismatch", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["client_id"] = "https://other.example.org/client.json"
			return 0, "", nil
		}},
		{"auth_method_not_none", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["token_endpoint_auth_method"] = "client_secret_basic"
			return 0, "", nil
		}},
		{"no_redirect_uris", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["redirect_uris"] = []string{}
			return 0, "", nil
		}},
		{"public_http_redirect", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["redirect_uris"] = []string{"http://client.example.com/cb"}
			return 0, "", nil
		}},
		{"localhost_redirect", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["redirect_uris"] = []string{"http://localhost:8080/cb"}
			return 0, "", nil
		}},
		{"custom_scheme_redirect", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["redirect_uris"] = []string{"myapp://cb"}
			return 0, "", nil
		}},
		{"wildcard_redirect", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["redirect_uris"] = []string{"https://*.example.com/cb"}
			return 0, "", nil
		}},
		{"client_credentials_grant", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["grant_types"] = []string{"client_credentials"}
			return 0, "", nil
		}},
		{"missing_auth_code_grant", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["grant_types"] = []string{"refresh_token"}
			return 0, "", nil
		}},
		{"id_token_response_type", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["response_types"] = []string{"code", "id_token"}
			return 0, "", nil
		}},
		{"confidential_application_type", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["application_type"] = "confidential"
			return 0, "", nil
		}},
		{"wrong_content_type", func(_ string, doc map[string]any) (int, string, []byte) {
			b, _ := json.Marshal(doc)
			return http.StatusOK, "text/plain", b
		}},
		{"oversized_body", func(_ string, doc map[string]any) (int, string, []byte) {
			doc["client_name"] = strings.Repeat("A", 6000)
			return 0, "", nil
		}},
		{"invalid_json", func(_ string, doc map[string]any) (int, string, []byte) {
			return http.StatusOK, "application/json", []byte("{not-json")
		}},
		{"not_found_status", func(_ string, doc map[string]any) (int, string, []byte) {
			return http.StatusNotFound, "application/json", []byte(`{}`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newCIMDEnv(t)
			e.addTrust("127.0.0.1", model.OAuthTrustDomainStatusEnable)
			ds, hc := startDocServer(t, tc.mutate)
			r := e.resolver(hc)
			_, err := r.Resolve(context.Background(), ds.url)
			require.Error(t, err)
			require.Nil(t, e.cacheRow(ds.url), "invalid metadata must not be cached")
		})
	}
}
