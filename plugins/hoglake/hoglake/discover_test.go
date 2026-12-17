package hoglake

import (
	"net/http"
	"strings"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	prodMRN      = "mrn://asset/catalog/hoglake/prod"
	analyticsMRN = "mrn://asset/namespace/hoglake/prod.analytics"
	bareMRN      = "mrn://asset/namespace/hoglake/prod.bare"
	eventsMRN    = "mrn://asset/table/hoglake/prod.analytics.events"
	usersMRN     = "mrn://asset/table/hoglake/prod.analytics.users"
	dailyMRN     = "mrn://asset/view/hoglake/prod.analytics.daily"
)

func TestDiscoverEmitsEveryAsset(t *testing.T) {
	result, err := discover(t, standardFake(), nil)
	require.NoError(t, err)

	assert.ElementsMatch(t, []string{
		prodMRN, "mrn://asset/catalog/hoglake/lite", "mrn://asset/catalog/hoglake/empty",
		analyticsMRN, bareMRN, "mrn://asset/namespace/hoglake/lite.app",
		eventsMRN, usersMRN, "mrn://asset/table/hoglake/lite.app.accounts",
		dailyMRN,
	}, mrnsOf(result))
}

func TestDiscoverContainsEdges(t *testing.T) {
	result, err := discover(t, standardFake(), nil)
	require.NoError(t, err)

	assert.True(t, hasEdge(result, prodMRN, analyticsMRN))
	assert.True(t, hasEdge(result, analyticsMRN, eventsMRN))
	assert.True(t, hasEdge(result, analyticsMRN, dailyMRN))

	emitted := map[string]bool{}
	for _, m := range mrnsOf(result) {
		emitted[m] = true
	}
	for _, e := range result.Lineage {
		assert.True(t, emitted[e.Source], "edge source %s was not emitted", e.Source)
		assert.True(t, emitted[e.Target], "edge target %s was not emitted", e.Target)
	}
}

func TestDiscoverSkipsRemoteNamespaces(t *testing.T) {
	f := standardFake()
	result, err := discover(t, f, nil)
	require.NoError(t, err)

	assert.False(t, anyContains(mrnsOf(result), "prod.mounted"))
	for _, r := range f.requests() {
		assert.False(t, strings.HasPrefix(r.Path, "/v1/catalogs/prod/namespaces/mounted/"), r.Path)
	}
}

func TestDiscoverEmptyCatalogAndNamespace(t *testing.T) {
	result, err := discover(t, standardFake(), nil)
	require.NoError(t, err)

	assert.Contains(t, mrnsOf(result), "mrn://asset/catalog/hoglake/empty")
	assert.Contains(t, mrnsOf(result), bareMRN)
	for _, e := range result.Lineage {
		assert.NotEqual(t, bareMRN, e.Source)
	}
}

func TestDiscoverCatalogsFilterIsCaseInsensitive(t *testing.T) {
	result, err := discover(t, standardFake(), pluginsdk.RawConfig{"catalogs": []any{"PROD"}})
	require.NoError(t, err)

	mrns := mrnsOf(result)
	assert.Contains(t, mrns, eventsMRN)
	assert.False(t, anyContains(mrns, "/lite"))
	assert.False(t, anyContains(mrns, "/empty"))
}

func TestDiscoverFailsWhenAConfiguredCatalogIsNotListed(t *testing.T) {
	// Hoglake leaves out catalogs the token may not read, so a configured
	// catalog that isn't listed must fail the run rather than be withdrawn.
	result, err := discover(t, standardFake(), pluginsdk.RawConfig{"catalogs": []any{"prod", "missing"}})

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "missing")
	assert.NotContains(t, err.Error(), "prod,")
}

func TestDiscoverWithoutViews(t *testing.T) {
	f := standardFake()
	result, err := discover(t, f, pluginsdk.RawConfig{"include_views": false})
	require.NoError(t, err)

	for _, a := range result.Assets {
		assert.NotEqual(t, "View", a.Type)
	}
	for _, r := range f.requests() {
		assert.False(t, strings.HasSuffix(r.Path, "/views"), r.Path)
	}
}

func TestDiscoverFailsOnAForbiddenCatalog(t *testing.T) {
	f := standardFake().on("/v1/catalogs/lite/namespaces", status(http.StatusForbidden))
	result, err := discover(t, f, nil)

	require.Error(t, err)
	assert.Nil(t, result, "a 403 fails the run (R-PLUGIN-8) rather than withdrawing the catalog")
}

func TestDiscoverFailsOnAForbiddenTable(t *testing.T) {
	f := standardFake().on("/v1/catalogs/prod/namespaces/analytics/tables/users", status(http.StatusForbidden))
	result, err := discover(t, f, nil)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "users")
}

func TestDiscoverSkipsACatalogDroppedMidRun(t *testing.T) {
	f := standardFake().on("/v1/catalogs/lite/namespaces", status(http.StatusNotFound))
	result, err := discover(t, f, nil)
	require.NoError(t, err)

	assert.False(t, anyContains(mrnsOf(result), "/lite"))
	assert.Contains(t, mrnsOf(result), eventsMRN)
}

func TestDiscoverReportsStatistics(t *testing.T) {
	result, err := discover(t, standardFake(), nil)
	require.NoError(t, err)

	stat := func(assetMRN, metric string) (float64, bool) {
		for _, s := range result.Statistics {
			if s.AssetMRN == assetMRN && s.MetricName == metric {
				return s.Value, true
			}
		}
		return 0, false
	}
	rows, ok := stat(eventsMRN, "asset.row_count")
	assert.True(t, ok)
	assert.Equal(t, float64(100), rows)
	size, ok := stat(prodMRN, "asset.size_bytes")
	assert.True(t, ok)
	assert.Equal(t, float64(8192), size)
	_, ok = stat("mrn://asset/catalog/hoglake/lite", "asset.row_count")
	assert.False(t, ok, "lite reports no totals")
}

func TestDiscoverWithAZone(t *testing.T) {
	result, err := discover(t, standardFake(), pluginsdk.RawConfig{"zone": "prod-eu"})
	require.NoError(t, err)

	require.NotEmpty(t, result.Assets)
	for _, m := range mrnsOf(result) {
		assert.Contains(t, m, "hoglake@prod-eu/")
	}
}

func TestDiscoverSkipsTableDroppedAfterListing(t *testing.T) {
	f := standardFake().on("/v1/catalogs/prod/namespaces/analytics/tables/users", status(http.StatusNotFound))
	result, err := discover(t, f, nil)
	require.NoError(t, err)

	assert.Contains(t, mrnsOf(result), eventsMRN)
	assert.NotContains(t, mrnsOf(result), usersMRN)
}

func TestDiscoverFailsOnA404ThatHoglakeDidNotSend(t *testing.T) {
	// A gateway in front of hoglake answering 404 mid-run must not read as
	// "catalog gone": the run would succeed and Marmot would delete it.
	f := standardFake().on("/v1/catalogs/lite/namespaces", fakeResponse{http.StatusNotFound, "<html>404 page not found</html>"})
	result, err := discover(t, f, nil)

	require.Error(t, err)
	assert.Nil(t, result)
}

func TestDiscoverFailsOnPersistentServerError(t *testing.T) {
	recordSleeps(t)
	f := standardFake().on("/v1/catalogs/prod/namespaces/analytics/tables/users", status(http.StatusInternalServerError))
	result, err := discover(t, f, nil)

	require.Error(t, err)
	assert.Nil(t, result, "a partial result would make Marmot delete what the run didn't reach")
	assert.Contains(t, err.Error(), "users")
}

func TestDiscoverFailsWhenCatalogListFails(t *testing.T) {
	f := standardFake().on("/v1/catalogs", status(http.StatusForbidden))
	result, err := discover(t, f, nil)

	require.Error(t, err)
	assert.Nil(t, result)
}

func TestDiscoverOnlySendsGET(t *testing.T) {
	f := standardFake()
	_, err := discover(t, f, nil)
	require.NoError(t, err)

	require.NotEmpty(t, f.requests())
	for _, r := range f.requests() {
		assert.Equal(t, http.MethodGet, r.Method, r.Path)
	}
}
