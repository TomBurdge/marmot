package hoglake

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordSleeps replaces the retry wait with a recorder for one test.
func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var waits []time.Duration
	orig := sleep
	sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	t.Cleanup(func() { sleep = orig })
	return &waits
}

// sequence answers each request with the next status in statuses (the last
// one repeating) and counts the requests. A 2xx answers an empty list.
func sequence(statuses []int, header http.Header) (http.HandlerFunc, *atomic.Int32) {
	var n atomic.Int32
	return func(w http.ResponseWriter, _ *http.Request) {
		i := int(n.Add(1)) - 1
		if i >= len(statuses) {
			i = len(statuses) - 1
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(statuses[i])
		if statuses[i] < 300 {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_, _ = w.Write([]byte(`{"error":"backend_unavailable","detail":"try later"}`))
	}, &n
}

func testClient(t *testing.T, h http.Handler, cfg Config) *client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	if cfg.Host == "" {
		cfg.Host = srv.URL
	}
	cfg.VerifySSL = true
	return newClient(context.Background(), &cfg)
}

func TestClientSendsBearerToken(t *testing.T) {
	var got string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("[]"))
	}), Config{Token: "t1"})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Bearer t1", got)
}

func TestClientSendsNoAuthHeaderWithoutCredentials(t *testing.T) {
	got := "unset"
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("[]"))
	}), Config{})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "", got)
}

func TestClientClientCredentials(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "client_credentials", r.PostForm.Get("grant_type"))
		assert.Equal(t, "hoglake", r.PostForm.Get("audience"))
		id, secret, ok := r.BasicAuth()
		if !ok {
			id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
		}
		assert.Equal(t, "c", id)
		assert.Equal(t, "s", secret)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"minted","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(idp.Close)

	var got string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("[]"))
	}), Config{TokenURI: idp.URL, ClientID: "c", ClientSecret: "s", Audience: "hoglake"})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Bearer minted", got)
}

func TestClientDoesNotRetryTokenEndpointRefusal(t *testing.T) {
	waits := recordSleeps(t)
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
	}))
	t.Cleanup(idp.Close)
	h, n := sequence([]int{200}, nil)
	c := testClient(t, h, Config{TokenURI: idp.URL, ClientID: "c", ClientSecret: "sekrit"})

	_, err := c.listCatalogs(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "token_uri")
	assert.NotContains(t, err.Error(), "sekrit")
	assert.Empty(t, *waits)
	assert.Equal(t, int32(0), n.Load())
}

func TestClientVerifiesTheIdentityProviderEvenWithVerifySSLOff(t *testing.T) {
	// verify_ssl is about hoglake's certificate; the client secret must
	// never go to an identity provider whose certificate isn't checked.
	recordSleeps(t)
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"minted","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(idp.Close)
	h, n := sequence([]int{200}, nil)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := newClient(context.Background(), &Config{Host: srv.URL, VerifySSL: false, TokenURI: idp.URL, ClientID: "c", ClientSecret: "s"})

	_, err := c.listCatalogs(context.Background())
	require.Error(t, err)
	assert.Equal(t, int32(0), n.Load())
}

func TestClientVerifySSLOffStillReachesASelfSignedHoglakeWithClientCredentials(t *testing.T) {
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"minted","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(idp.Close)
	var got string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(context.Background(), &Config{Host: srv.URL, VerifySSL: false, TokenURI: idp.URL, ClientID: "c", ClientSecret: "s"})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "Bearer minted", got)
}

func TestClientHostWithPathPrefix(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte("[]"))
	}))
	t.Cleanup(srv.Close)
	c := newClient(context.Background(), &Config{Host: srv.URL + "/hoglake", VerifySSL: true})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "/hoglake/v1/catalogs", path)
}

func TestClientRetriesHonourRetryAfter(t *testing.T) {
	waits := recordSleeps(t)
	h, _ := sequence([]int{503, 200}, http.Header{"Retry-After": {"2"}})
	c := testClient(t, h, Config{})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{2 * time.Second}, *waits)
}

func TestClientRetryAfterCappedAt30s(t *testing.T) {
	waits := recordSleeps(t)
	h, _ := sequence([]int{503, 200}, http.Header{"Retry-After": {"120"}})
	c := testClient(t, h, Config{})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{30 * time.Second}, *waits)
}

func TestClientBacksOffWithoutRetryAfter(t *testing.T) {
	waits := recordSleeps(t)
	h, _ := sequence([]int{500, 500, 200}, nil)
	c := testClient(t, h, Config{})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, *waits)
}

func TestClientGivesUpAfterThreeRetries(t *testing.T) {
	recordSleeps(t)
	h, n := sequence([]int{503}, nil)
	c := testClient(t, h, Config{})

	_, err := c.listCatalogs(context.Background())
	require.Error(t, err)
	assert.Equal(t, int32(4), n.Load())
	assert.False(t, isGone(err))
}

func TestClientRetriesTransportErrors(t *testing.T) {
	waits := recordSleeps(t)
	var n atomic.Int32
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			require.NoError(t, err)
			_ = conn.Close() // drop the connection without an answer
			return
		}
		_, _ = w.Write([]byte("[]"))
	}), Config{})

	_, err := c.listCatalogs(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []time.Duration{time.Second}, *waits)
}

func TestClientDoesNotRetry4xx(t *testing.T) {
	recordSleeps(t)
	for _, status := range []int{403, 404} {
		h, n := sequence([]int{status}, nil)
		c := testClient(t, h, Config{})

		_, err := c.listCatalogs(context.Background())
		require.Error(t, err)
		assert.Equal(t, int32(1), n.Load(), "status %d", status)
	}
}

func TestIsGone(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"hoglake 404", newHTTPError(404, []byte(`{"error":"not_found","detail":"catalog 'x'"}`)), true},
		{"gateway 404", newHTTPError(404, []byte("<html>404 page not found</html>")), false},
		{"hoglake 403", newHTTPError(403, []byte(`{"error":"forbidden","detail":"no read scope"}`)), false},
		{"hoglake 500", newHTTPError(500, []byte(`{"error":"internal","detail":"boom"}`)), false},
		{"not an HTTP error", context.Canceled, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isGone(tc.err))
		})
	}
}

func TestClient401NamesTheAuthMode(t *testing.T) {
	h, _ := sequence([]int{401}, nil)

	_, err := testClient(t, h, Config{Token: "t1"}).listCatalogs(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "check the token")
	assert.NotContains(t, err.Error(), "t1")

	_, err = testClient(t, h, Config{}).listCatalogs(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "none is configured")
}

func TestSleepCtxReturnsWhenContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := sleepCtx(ctx, 30*time.Second)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), time.Second)
}

const eventsTableJSON = `{
  "name": "events", "namespace": "analytics",
  "table_uuid": "0b0f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b10",
  "read_snapshot_id": 42,
  "comment": "Raw events",
  "properties": {"owner_team": "data"},
  "columns": [
    {"field_id": 1, "ordinal": 0, "name": "id", "type": "long", "nullable": false},
    {"field_id": 2, "ordinal": 1, "name": "amount", "type": "decimal", "type_params": {"precision": 18, "scale": 2}, "comment": "In pounds"},
    {"field_id": 3, "ordinal": 2, "name": "addr", "type": "struct", "children": [
      {"field_id": 4, "ordinal": 0, "name": "city", "type": "string"},
      {"field_id": 5, "ordinal": 1, "name": "zip", "type": "int"}
    ]},
    {"field_id": 6, "ordinal": 3, "name": "ts", "type": "timestamptz"}
  ],
  "partition_spec": {"spec_id": 1, "fields": [{"source_field_id": 6, "transform": "day"}]},
  "sort_spec": {"sort_id": 1, "fields": [{"source_field_id": 6, "direction": "desc", "null_order": "nulls_last"}]}
}`

func TestClientDecodesTable(t *testing.T) {
	var path, totals string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, totals = r.URL.Path, r.URL.Query().Get("totals")
		_, _ = w.Write([]byte(eventsTableJSON))
	}), Config{})

	tbl, err := c.getTable(context.Background(), "prod", "analytics", "events")
	require.NoError(t, err)
	assert.Equal(t, "/v1/catalogs/prod/namespaces/analytics/tables/events", path)
	assert.Equal(t, "false", totals)

	assert.Equal(t, "0b0f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b10", tbl.TableUUID)
	require.NotNil(t, tbl.Comment)
	assert.Equal(t, "Raw events", *tbl.Comment)
	assert.Equal(t, map[string]string{"owner_team": "data"}, tbl.Properties)
	require.Len(t, tbl.Columns, 4)
	require.NotNil(t, tbl.Columns[0].Nullable)
	assert.False(t, *tbl.Columns[0].Nullable)
	assert.Nil(t, tbl.Columns[1].Nullable)
	assert.Equal(t, map[string]any{"precision": float64(18), "scale": float64(2)}, tbl.Columns[1].TypeParams)
	require.Len(t, tbl.Columns[2].Children, 2)
	assert.Equal(t, int64(5), tbl.Columns[2].Children[1].FieldID)
	require.NotNil(t, tbl.PartitionSpec)
	assert.Equal(t, "day", tbl.PartitionSpec.Fields[0].Transform)
	require.NotNil(t, tbl.SortSpec)
	assert.Equal(t, "nulls_last", tbl.SortSpec.Fields[0].NullOrder)
}
