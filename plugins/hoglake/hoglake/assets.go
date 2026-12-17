package hoglake

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/rs/zerolog/log"
)

// provider is the string every asset carries in Providers and the provider
// part of every MRN: mrn://asset/table/hoglake[@zone]/prod.analytics.events.
const provider = "Hoglake"

// newAsset builds an asset whose MRN is path, outermost first, under the
// pipeline's zone; the last part of path is its name.
func newAsset(cfg *Config, assetType string, path []string, description string, metadata map[string]any) pluginsdk.Asset {
	mrnValue := cfg.AssetMRN(assetType, provider, path...)
	name := path[len(path)-1]

	var desc *string
	if description != "" {
		desc = &description
	}

	return pluginsdk.Asset{
		Name:        &name,
		MRN:         &mrnValue,
		Type:        assetType,
		Providers:   []string{provider},
		Description: desc,
		Metadata:    metadata,
		Schema:      make(map[string]string),
		Tags:        pluginsdk.InterpolateTags(cfg.Tags, metadata),
		Sources: []pluginsdk.AssetSource{{
			Name:       provider,
			LastSyncAt: time.Now(),
			Properties: metadata,
			Priority:   1,
		}},
	}
}

func statistic(assetMRN, metric string, value int64) pluginsdk.Statistic {
	return pluginsdk.Statistic{AssetMRN: assetMRN, MetricName: metric, Value: float64(value)}
}

// catalogAsset keeps only what stays put in metadata; the totals move with
// every write, so they are statistics, and only when hoglake reports them
// (Hoglite catalogs, and catalogs not sampled yet, have none).
func catalogAsset(cfg *Config, c catalogInfo) (pluginsdk.Asset, []pluginsdk.Statistic) {
	a := newAsset(cfg, "Catalog", []string{c.Name}, "", map[string]any{"data_path": c.DataPath})

	var stats []pluginsdk.Statistic
	if c.LiveRows != nil {
		stats = append(stats, statistic(*a.MRN, "asset.row_count", *c.LiveRows))
	}
	if c.LiveSizeBytes != nil {
		stats = append(stats, statistic(*a.MRN, "asset.size_bytes", *c.LiveSizeBytes))
	}
	return a, stats
}

func namespaceAsset(cfg *Config, catalog string, ns namespaceInfo) pluginsdk.Asset {
	return newAsset(cfg, "Namespace", []string{catalog, ns.Name}, "", map[string]any{"catalog": catalog, "namespace": ns.Name})
}

func tableAsset(cfg *Config, catalog, namespace string, sum tableSummary, t *tableInfo) (pluginsdk.Asset, []pluginsdk.Statistic) {
	metadata := make(map[string]any, len(t.Properties)+5)
	// Custom properties first, so one named like a plugin key can't overwrite it.
	for k, v := range t.Properties {
		metadata[k] = v
	}
	metadata["catalog"] = catalog
	metadata["namespace"] = namespace
	metadata["table_uuid"] = t.TableUUID
	if s := partitionString(t.PartitionSpec, t.Columns); s != "" {
		metadata["partition_spec"] = s
	}
	if s := sortString(t.SortSpec, t.Columns); s != "" {
		metadata["sort_spec"] = s
	}

	a := newAsset(cfg, "Table", []string{catalog, namespace, t.Name}, deref(t.Comment), metadata)

	cols := make([]pluginsdk.Column, 0, len(t.Columns))
	for _, c := range t.Columns {
		cols = append(cols, pluginsdk.Column{
			Name:        c.Name,
			DataType:    typeString(c),
			Nullable:    c.Nullable == nil || *c.Nullable, // hoglake's default is nullable
			Description: deref(c.Comment),
		})
	}
	if err := pluginsdk.SetColumns(&a, cols); err != nil {
		log.Warn().Err(err).Str("table", t.Name).Msg("Failed to set columns")
	}

	stats := []pluginsdk.Statistic{
		statistic(*a.MRN, "asset.row_count", sum.RecordCount),
		statistic(*a.MRN, "asset.size_bytes", sum.FileSizeBytes),
		statistic(*a.MRN, "asset.column_count", int64(len(t.Columns))),
	}
	return a, stats
}

// viewAsset names the view under the namespace as listed, so its MRN always
// sits under the namespace asset its CONTAINS edge comes from.
func viewAsset(cfg *Config, catalog, namespace string, v viewInfo) pluginsdk.Asset {
	metadata := map[string]any{
		"catalog":   catalog,
		"namespace": namespace,
		"view_uuid": v.ViewUUID,
		"dialect":   v.Dialect,
	}
	a := newAsset(cfg, "View", []string{catalog, namespace, v.Name}, "", metadata)
	query, language := v.SQL, "SQL"
	a.Query = &query
	a.QueryLanguage = &language
	return a
}

func containsEdge(sourceMRN, targetMRN string) pluginsdk.LineageEdge {
	return pluginsdk.LineageEdge{Source: sourceMRN, Target: targetMRN, Type: "CONTAINS"}
}

// typeString spells a column's type out, children included:
// decimal(18,2), list<string>, map<string, long>, struct<a: int>.
func typeString(c column) string {
	switch c.Type {
	case "decimal":
		p, okP := c.TypeParams["precision"]
		s, okS := c.TypeParams["scale"]
		if okP && okS {
			return fmt.Sprintf("decimal(%v,%v)", p, s)
		}
	case "list":
		if len(c.Children) == 1 {
			return "list<" + typeString(c.Children[0]) + ">"
		}
	case "map":
		if len(c.Children) == 2 {
			return "map<" + typeString(c.Children[0]) + ", " + typeString(c.Children[1]) + ">"
		}
	case "struct":
		fields := make([]string, len(c.Children))
		for i, child := range c.Children {
			fields[i] = child.Name + ": " + typeString(child)
		}
		return "struct<" + strings.Join(fields, ", ") + ">"
	}
	return c.Type
}

// partitionString renders a partition spec as day(ts), bucket[16](id), addr.city.
func partitionString(spec *partitionSpec, cols []column) string {
	if spec == nil || len(spec.Fields) == 0 {
		return ""
	}
	paths := fieldPaths(cols)
	parts := make([]string, len(spec.Fields))
	for i, f := range spec.Fields {
		col := pathOf(paths, f.SourceFieldID)
		switch {
		case f.Transform == "identity":
			parts[i] = col
		case f.Transform == "bucket" && f.TransformParam != nil:
			parts[i] = fmt.Sprintf("bucket[%d](%s)", *f.TransformParam, col)
		default:
			parts[i] = f.Transform + "(" + col + ")"
		}
	}
	return strings.Join(parts, ", ")
}

// sortString renders a sort spec as ts desc nulls_last, id asc nulls_first.
func sortString(spec *sortSpec, cols []column) string {
	if spec == nil || len(spec.Fields) == 0 {
		return ""
	}
	paths := fieldPaths(cols)
	parts := make([]string, len(spec.Fields))
	for i, f := range spec.Fields {
		parts[i] = pathOf(paths, f.SourceFieldID) + " " + f.Direction + " " + f.NullOrder
	}
	return strings.Join(parts, ", ")
}

// fieldPaths maps every field id, nested ones included, to its dotted path.
func fieldPaths(cols []column) map[int64]string {
	paths := make(map[int64]string)
	var walk func(prefix string, cols []column)
	walk = func(prefix string, cols []column) {
		for _, c := range cols {
			path := prefix + c.Name
			paths[c.FieldID] = path
			walk(path+".", c.Children)
		}
	}
	walk("", cols)
	return paths
}

func pathOf(paths map[int64]string, id int64) string {
	if p, ok := paths[id]; ok {
		return p
	}
	return "field_" + strconv.FormatInt(id, 10)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
