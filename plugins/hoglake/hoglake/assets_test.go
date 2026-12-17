package hoglake

import (
	"encoding/json"
	"testing"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func statsByName(t *testing.T, stats []pluginsdk.Statistic, assetMRN string) map[string]float64 {
	t.Helper()
	out := map[string]float64{}
	for _, s := range stats {
		assert.Equal(t, assetMRN, s.AssetMRN, s.MetricName)
		out[s.MetricName] = s.Value
	}
	return out
}

func TestMRNsCarryTheZone(t *testing.T) {
	cfg := &Config{BaseConfig: pluginsdk.BaseConfig{Zone: "prod-eu"}}
	a := namespaceAsset(cfg, "prod", namespaceInfo{Name: "analytics"})
	assert.Equal(t, "mrn://asset/namespace/hoglake@prod-eu/prod.analytics", *a.MRN)
	assert.Equal(t, "analytics", *a.Name)

	// The view's MRN uses the namespace as listed, not as the view reports it.
	v := viewAsset(&Config{}, "prod", "analytics", viewInfo{Name: "daily", Namespace: "Analytics"})
	assert.Equal(t, "mrn://asset/view/hoglake/prod.analytics.daily", *v.MRN)
}

func TestCatalogTotalsAreStatisticsNotMetadata(t *testing.T) {
	sampled := catalogInfo{Name: "prod", DataPath: "s3://lake/prod/", HeadSnapshotID: 7,
		TableCount: ptr(int64(3)), LiveRows: ptr(int64(100)), LiveSizeBytes: ptr(int64(2048))}
	unsampled := catalogInfo{Name: "prod", DataPath: "s3://lake/prod/", HeadSnapshotID: 9}

	a, stats := catalogAsset(&Config{}, sampled)
	assert.Equal(t, "mrn://asset/catalog/hoglake/prod", *a.MRN)
	assert.Equal(t, "Catalog", a.Type)
	assert.Equal(t, map[string]any{"data_path": "s3://lake/prod/"}, a.Metadata)
	assert.Equal(t, map[string]float64{"asset.row_count": 100, "asset.size_bytes": 2048}, statsByName(t, stats, *a.MRN))

	b, none := catalogAsset(&Config{}, unsampled)
	assert.Empty(t, none, "no zero statistics for a catalog hoglake reports no totals for")
	assert.Equal(t, a.Metadata, b.Metadata, "totals appearing between runs must not change the asset")
}

func TestNamespaceAsset(t *testing.T) {
	a := namespaceAsset(&Config{}, "prod", namespaceInfo{Name: "analytics"})
	assert.Equal(t, "mrn://asset/namespace/hoglake/prod.analytics", *a.MRN)
	assert.Equal(t, "Namespace", a.Type)
	assert.Equal(t, map[string]any{"catalog": "prod", "namespace": "analytics"}, a.Metadata)
}

func TestTableAsset(t *testing.T) {
	var info tableInfo
	require.NoError(t, json.Unmarshal([]byte(eventsTableJSON), &info))
	info.Properties["catalog"] = "spoof"
	sum := tableSummary{Name: "events", TableUUID: info.TableUUID, RecordCount: 10, FileCount: 2, FileSizeBytes: 4096, SnapshotCount: 5}

	a, stats := tableAsset(&Config{}, "prod", "analytics", sum, &info)

	assert.Equal(t, "mrn://asset/table/hoglake/prod.analytics.events", *a.MRN)
	assert.Equal(t, "events", *a.Name)
	assert.Equal(t, "Table", a.Type)
	require.NotNil(t, a.Description)
	assert.Equal(t, "Raw events", *a.Description)
	assert.Equal(t, []string{"Hoglake"}, a.Providers)
	assert.Equal(t, map[string]any{
		"owner_team":     "data",
		"catalog":        "prod",
		"namespace":      "analytics",
		"table_uuid":     info.TableUUID,
		"partition_spec": "day(ts)",
		"sort_spec":      "ts desc nulls_last",
	}, a.Metadata)
	assert.Equal(t, map[string]float64{"asset.row_count": 10, "asset.size_bytes": 4096, "asset.column_count": 4}, statsByName(t, stats, *a.MRN))

	var cols []map[string]any
	require.NoError(t, json.Unmarshal([]byte(a.Schema["columns"]), &cols))
	require.Len(t, cols, 4)
	assert.Equal(t, "id", cols[0]["column_name"])
	assert.Equal(t, "long", cols[0]["data_type"])
	assert.Equal(t, false, cols[0]["is_nullable"])
	assert.Equal(t, "decimal(18,2)", cols[1]["data_type"])
	assert.Equal(t, true, cols[1]["is_nullable"])
	assert.Equal(t, "In pounds", cols[1]["description"])
	assert.Equal(t, "struct<city: string, zip: int>", cols[2]["data_type"])
}

func TestViewAsset(t *testing.T) {
	v := viewInfo{Name: "daily", Namespace: "analytics", ViewUUID: "7c9e", Dialect: "trino", SQL: "SELECT 1"}
	a := viewAsset(&Config{}, "prod", "analytics", v)
	assert.Equal(t, "mrn://asset/view/hoglake/prod.analytics.daily", *a.MRN)
	assert.Equal(t, "View", a.Type)
	require.NotNil(t, a.Query)
	assert.Equal(t, "SELECT 1", *a.Query)
	require.NotNil(t, a.QueryLanguage)
	assert.Equal(t, "SQL", *a.QueryLanguage)
	assert.Equal(t, map[string]any{"catalog": "prod", "namespace": "analytics", "view_uuid": "7c9e", "dialect": "trino"}, a.Metadata)
}

func ptr[T any](v T) *T { return &v }

func TestTypeString(t *testing.T) {
	cases := []struct {
		name string
		col  column
		want string
	}{
		{"scalar", column{Type: "long"}, "long"},
		{"decimal", column{Type: "decimal", TypeParams: map[string]any{"precision": float64(18), "scale": float64(2)}}, "decimal(18,2)"},
		{"list", column{Type: "list", Children: []column{{Name: "element", Type: "string"}}}, "list<string>"},
		{"map", column{Type: "map", Children: []column{{Name: "key", Type: "string"}, {Name: "value", Type: "long"}}}, "map<string, long>"},
		{"struct", column{Type: "struct", Children: []column{{Name: "city", Type: "string"}, {Name: "zip", Type: "int"}}}, "struct<city: string, zip: int>"},
		{"nested", column{Type: "list", Children: []column{{Name: "element", Type: "struct", Children: []column{{Name: "a", Type: "int"}}}}}, "list<struct<a: int>>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, typeString(tc.col))
		})
	}
}

func TestPartitionAndSortStrings(t *testing.T) {
	cols := []column{
		{FieldID: 1, Name: "id", Type: "long"},
		{FieldID: 2, Name: "addr", Type: "struct", Children: []column{{FieldID: 3, Name: "city", Type: "string"}}},
		{FieldID: 4, Name: "ts", Type: "timestamptz"},
	}
	part := &partitionSpec{Fields: []partitionField{
		{SourceFieldID: 3, Transform: "identity"},
		{SourceFieldID: 1, Transform: "bucket", TransformParam: ptr(int64(16))},
		{SourceFieldID: 4, Transform: "day"},
	}}
	assert.Equal(t, "addr.city, bucket[16](id), day(ts)", partitionString(part, cols))
	assert.Equal(t, "", partitionString(nil, cols))
	assert.Equal(t, "", partitionString(&partitionSpec{}, cols))

	sort := &sortSpec{Fields: []sortField{
		{SourceFieldID: 4, Direction: "desc", NullOrder: "nulls_last"},
		{SourceFieldID: 1, Direction: "asc", NullOrder: "nulls_first"},
	}}
	assert.Equal(t, "ts desc nulls_last, id asc nulls_first", sortString(sort, cols))
	assert.Equal(t, "", sortString(nil, cols))
}

func TestTagsAreInterpolated(t *testing.T) {
	cfg := &Config{BaseConfig: pluginsdk.BaseConfig{Tags: pluginsdk.TagsConfig{"hoglake"}}}
	a := namespaceAsset(cfg, "prod", namespaceInfo{Name: "analytics"})
	assert.Contains(t, a.Tags, "hoglake")
}

func TestContainsEdge(t *testing.T) {
	e := containsEdge("mrn://namespace/hoglake/prod.analytics", "mrn://table/hoglake/prod.analytics.events")
	assert.Equal(t, pluginsdk.LineageEdge{
		Source: "mrn://namespace/hoglake/prod.analytics",
		Target: "mrn://table/hoglake/prod.analytics.events",
		Type:   "CONTAINS",
	}, e)
}
