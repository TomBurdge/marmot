package hoglake

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
)

type fakeResponse struct {
	status int
	body   string
}

func ok(body string) fakeResponse { return fakeResponse{http.StatusOK, body} }

func status(code int) fakeResponse {
	return fakeResponse{code, `{"error":"fake","detail":"served by the test"}`}
}

type recordedRequest struct{ Method, Path string }

// fakeHoglake serves canned answers by URL path. A path's responses are
// served in order, the last one repeating; unknown paths answer 404.
type fakeHoglake struct {
	mu     sync.Mutex
	routes map[string][]fakeResponse
	served map[string]int
	reqs   []recordedRequest
}

func newFakeHoglake() *fakeHoglake {
	return &fakeHoglake{routes: map[string][]fakeResponse{}, served: map[string]int{}}
}

func (f *fakeHoglake) on(path string, responses ...fakeResponse) *fakeHoglake {
	f.routes[path] = responses
	return f
}

func (f *fakeHoglake) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, recordedRequest{r.Method, r.URL.Path})
		responses, found := f.routes[r.URL.Path]
		resp := status(http.StatusNotFound)
		if found {
			i := min(f.served[r.URL.Path], len(responses)-1)
			f.served[r.URL.Path]++
			resp = responses[i]
		}
		f.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.status)
		_, _ = w.Write([]byte(resp.body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeHoglake) requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.reqs...)
}

// standardFake is a server with a PostgreSQL catalog (prod), a Hoglite one
// without totals (lite) and an empty one; prod has a remote namespace
// (mounted) and an empty one (bare).
func standardFake() *fakeHoglake {
	const ns = "/v1/catalogs/prod/namespaces"
	return newFakeHoglake().
		on("/v1/catalogs", ok(`[
			{"name":"prod","data_path":"s3://lake/prod/","head_snapshot_id":42,"schema_version":1,"table_count":2,"live_rows":110,"live_size_bytes":8192},
			{"name":"lite","data_path":"s3://lake/lite/","head_snapshot_id":3,"schema_version":1},
			{"name":"empty","data_path":"s3://lake/empty/","head_snapshot_id":0,"schema_version":1}]`)).
		on(ns, ok(`[{"name":"analytics"},{"name":"mounted","remote":true},{"name":"bare"}]`)).
		on(ns+"/analytics/tables", ok(`[
			{"name":"events","table_uuid":"0b0f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b10","record_count":100,"file_count":2,"file_size_bytes":4096,"snapshot_count":5},
			{"name":"users","table_uuid":"1c1f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b11","record_count":10,"file_count":1,"file_size_bytes":4096,"snapshot_count":1}]`)).
		on(ns+"/analytics/tables/events", ok(eventsTableJSON)).
		on(ns+"/analytics/tables/users", ok(`{"name":"users","namespace":"analytics","table_uuid":"1c1f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b11","read_snapshot_id":42,
			"columns":[{"field_id":1,"ordinal":0,"name":"id","type":"long"}]}`)).
		on(ns+"/analytics/views", ok(`[{"name":"daily","namespace":"analytics","view_uuid":"7c9e6679-7425-40de-944b-e07fc1f90ae7","dialect":"trino","sql":"SELECT * FROM events"}]`)).
		on(ns+"/bare/tables", ok(`[]`)).
		on(ns+"/bare/views", ok(`[]`)).
		on("/v1/catalogs/lite/namespaces", ok(`[{"name":"app"}]`)).
		on("/v1/catalogs/lite/namespaces/app/tables", ok(`[
			{"name":"accounts","table_uuid":"2d2f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b12","record_count":1,"file_count":1,"file_size_bytes":512,"snapshot_count":1}]`)).
		on("/v1/catalogs/lite/namespaces/app/tables/accounts", ok(`{"name":"accounts","namespace":"app","table_uuid":"2d2f3c1e-7d1a-4d6e-9a43-5f0f6c3a2b12","read_snapshot_id":3,
			"columns":[{"field_id":1,"ordinal":0,"name":"id","type":"uuid"}]}`)).
		on("/v1/catalogs/lite/namespaces/app/views", ok(`[]`)).
		on("/v1/catalogs/empty/namespaces", ok(`[]`))
}

// discover runs a full Discover against f with host pointed at it.
func discover(t *testing.T, f *fakeHoglake, overrides pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	t.Helper()
	srv := f.start(t)
	raw := pluginsdk.RawConfig{"host": srv.URL}
	for k, v := range overrides {
		raw[k] = v
	}
	return (&Source{}).Discover(context.Background(), raw)
}

func mrnsOf(result *pluginsdk.DiscoveryResult) []string {
	out := make([]string, 0, len(result.Assets))
	for _, a := range result.Assets {
		out = append(out, *a.MRN)
	}
	return out
}

func hasEdge(result *pluginsdk.DiscoveryResult, source, target string) bool {
	for _, e := range result.Lineage {
		if e.Source == source && e.Target == target && e.Type == "CONTAINS" {
			return true
		}
	}
	return false
}

func anyContains(items []string, sub string) bool {
	for _, s := range items {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
