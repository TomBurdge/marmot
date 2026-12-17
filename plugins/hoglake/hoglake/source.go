// Package hoglake discovers catalogs, namespaces, tables and views from a
// hoglake server's REST API.
package hoglake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
)

// Config for the Hoglake plugin.
type Config struct {
	pluginsdk.BaseConfig `json:",inline"`

	Host string `json:"host" description:"Hoglake server URL, without /v1, for example http://localhost:8080" validate:"required,url"`

	Token        string `json:"token" group:"Authentication" description:"Bearer token, for example one minted with hoglake token mint. Leave empty when hoglake auth is off" sensitive:"true"`
	TokenURI     string `json:"token_uri" group:"Authentication" description:"OAuth2 token endpoint, for client credentials"`
	ClientID     string `json:"client_id" group:"Authentication" description:"OAuth2 client id, for client credentials"`
	ClientSecret string `json:"client_secret" group:"Authentication" description:"OAuth2 client secret, for client credentials" sensitive:"true"`
	Audience     string `json:"audience" group:"Authentication" description:"Audience to request the token for, when the identity provider needs one"`
	VerifySSL    bool   `json:"verify_ssl" group:"Authentication" label:"Verify SSL" description:"Whether to verify the server's TLS certificate" default:"true"`

	Catalogs     []string `json:"catalogs" group:"Discovery" description:"Catalogs to discover (all the token can list when empty)"`
	IncludeViews bool     `json:"include_views" group:"Discovery" description:"Whether to discover views" default:"true"`
}

// Example configuration for the plugin
var _ = `
host: "http://lake-api.hoglake.svc.cluster.local:8080"
token: "eyJhbGciOiJFUzI1NiIs..."
catalogs:
  - "prod"
include_views: true
tags:
  - "hoglake"
`

// Meta describes the plugin to the Marmot host.
func Meta() pluginsdk.Meta {
	return pluginsdk.Meta{
		ID:            "hoglake",
		MarmotVersion: ">=0.13.0",
		Name:          "Hoglake",
		Description:   "Discover catalogs, namespaces, tables and views from Hoglake servers",
		Icon:          "data-lake",
		Category:      "data-lake",
		Status:        "experimental",
		Features:      []string{"Assets", "Lineage"},
		ConfigSpec:    pluginsdk.GenerateConfigSpec(Config{}),
		AssetSchemas: []pluginsdk.AssetSchema{
			pluginsdk.AssetSchemaOf(HoglakeCatalogFields{}, "Catalog",
				"The metadata fields emitted for catalog assets."),
			pluginsdk.AssetSchemaOf(HoglakeNamespaceFields{}, "Namespace",
				"The metadata fields emitted for namespace assets."),
			pluginsdk.AssetSchemaOf(HoglakeTableFields{}, "Table",
				"The metadata fields emitted for table assets."),
			pluginsdk.AssetSchemaOf(HoglakeViewFields{}, "View",
				"The metadata fields emitted for view assets."),
		},
	}
}

// Source represents the Hoglake plugin.
type Source struct {
	config *Config
}

// Validate validates and normalises the plugin configuration.
func (s *Source) Validate(rawConfig pluginsdk.RawConfig) (pluginsdk.RawConfig, error) {
	config, err := pluginsdk.UnmarshalConfig[Config](rawConfig)
	if err != nil {
		return nil, fmt.Errorf("unmarshalling config: %w", err)
	}
	pluginsdk.ApplyDefaults(config, rawConfig)

	config.Host = strings.TrimSuffix(config.Host, "/")

	if err := pluginsdk.ValidateStruct(config); err != nil {
		return nil, err
	}

	usesClientCredentials := config.TokenURI != "" || config.ClientID != "" || config.ClientSecret != ""
	if config.Token != "" && usesClientCredentials {
		return nil, errors.New("set either token or client credentials (token_uri, client_id, client_secret), not both")
	}
	if usesClientCredentials && (config.TokenURI == "" || config.ClientID == "" || config.ClientSecret == "") {
		return nil, errors.New("client credentials need all of token_uri, client_id and client_secret")
	}

	s.config = config
	return rawConfig, nil
}

// tableConcurrency bounds the per-table reads in flight in one namespace.
const tableConcurrency = 8

// Discover walks catalogs → namespaces → tables and views.
//
// Marmot withdraws every asset a successful run did not report, so any failed
// read fails the whole run (R-PLUGIN-8); only an object hoglake says is gone
// (its own 404) is left out. A partial result would withdraw what the run
// didn't reach.
func (s *Source) Discover(ctx context.Context, rawConfig pluginsdk.RawConfig) (*pluginsdk.DiscoveryResult, error) {
	// The host spawns a fresh plugin process per call, so Discover cannot
	// rely on state set by an earlier Validate call.
	if _, err := s.Validate(rawConfig); err != nil {
		return nil, fmt.Errorf("validating config: %w", err)
	}

	d := &discovery{config: s.config, client: newClient(ctx, s.config)}
	log.Debug().Str("host", s.config.Host).Msg("Starting Hoglake discovery")

	catalogs, err := d.client.listCatalogs(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing catalogs: %w", err)
	}

	selected, err := s.selectCatalogs(catalogs)
	if err != nil {
		return nil, err
	}
	for _, c := range selected {
		if err := d.discoverCatalog(ctx, c); err != nil {
			return nil, err
		}
	}

	log.Info().
		Int("assets", len(d.assets)).
		Int("lineages", len(d.lineage)).
		Msg("Hoglake discovery completed")

	return &pluginsdk.DiscoveryResult{Assets: d.assets, Lineage: d.lineage, Statistics: d.statistics}, nil
}

// selectCatalogs applies the catalogs allow list, case-insensitively. Hoglake leaves out catalogs the token may not read, so a configured catalog that is not listed fails the run instead of being withdrawn.
func (s *Source) selectCatalogs(catalogs []catalogInfo) ([]catalogInfo, error) {
	if len(s.config.Catalogs) == 0 {
		return catalogs, nil
	}
	var selected []catalogInfo
	var missing []string
	for _, wanted := range s.config.Catalogs {
		found := false
		for _, c := range catalogs {
			if strings.EqualFold(wanted, c.Name) {
				selected = append(selected, c)
				found = true
				break
			}
		}
		if !found {
			missing = append(missing, wanted)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("hoglake does not list the configured catalogs %s: check the names and the token's catalogs", strings.Join(missing, ", "))
	}
	return selected, nil
}

// discovery accumulates the result of one Discover call.
type discovery struct {
	config *Config
	client *client

	mu         sync.Mutex
	assets     []pluginsdk.Asset
	lineage    []pluginsdk.LineageEdge
	statistics []pluginsdk.Statistic
}

func (d *discovery) add(a pluginsdk.Asset, stats []pluginsdk.Statistic, edges ...pluginsdk.LineageEdge) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.assets = append(d.assets, a)
	d.statistics = append(d.statistics, stats...)
	d.lineage = append(d.lineage, edges...)
}

func (d *discovery) discoverCatalog(ctx context.Context, c catalogInfo) error {
	namespaces, err := d.client.listNamespaces(ctx, c.Name)
	if err != nil {
		if isGone(err) {
			log.Warn().Err(err).Str("catalog", c.Name).Msg("Catalog is gone; skipping it")
			return nil
		}
		return fmt.Errorf("listing namespaces of catalog %s: %w", c.Name, err)
	}

	catalog, stats := catalogAsset(d.config, c)
	d.add(catalog, stats)

	for _, ns := range namespaces {
		if ns.Remote {
			// Served by another hoglake; that server's pipeline catalogues it.
			log.Debug().Str("catalog", c.Name).Str("namespace", ns.Name).Msg("Skipping remote namespace")
			continue
		}
		if err := d.discoverNamespace(ctx, c.Name, ns, *catalog.MRN); err != nil {
			return err
		}
	}
	return nil
}

func (d *discovery) discoverNamespace(ctx context.Context, catalog string, ns namespaceInfo, catalogMRN string) error {
	tables, err := d.client.listTables(ctx, catalog, ns.Name)
	if err != nil {
		if isGone(err) {
			log.Warn().Err(err).Str("catalog", catalog).Str("namespace", ns.Name).Msg("Namespace is gone; skipping it")
			return nil
		}
		return fmt.Errorf("listing tables of %s.%s: %w", catalog, ns.Name, err)
	}

	namespace := namespaceAsset(d.config, catalog, ns)
	nsMRN := *namespace.MRN
	d.add(namespace, nil, containsEdge(catalogMRN, nsMRN))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(tableConcurrency)
	for _, sum := range tables {
		g.Go(func() error {
			t, err := d.client.getTable(gctx, catalog, ns.Name, sum.Name)
			if err != nil {
				if isGone(err) {
					log.Warn().Err(err).Str("table", catalog+"."+ns.Name+"."+sum.Name).Msg("Table is gone; skipping it")
					return nil
				}
				return fmt.Errorf("reading table %s.%s.%s: %w", catalog, ns.Name, sum.Name, err)
			}
			a, stats := tableAsset(d.config, catalog, ns.Name, sum, t)
			d.add(a, stats, containsEdge(nsMRN, *a.MRN))
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	if !d.config.IncludeViews {
		return nil
	}
	views, err := d.client.listViews(ctx, catalog, ns.Name)
	if err != nil {
		if isGone(err) {
			log.Warn().Err(err).Str("catalog", catalog).Str("namespace", ns.Name).Msg("Namespace is gone; skipping its views")
			return nil
		}
		return fmt.Errorf("listing views of %s.%s: %w", catalog, ns.Name, err)
	}
	for _, v := range views {
		a := viewAsset(d.config, catalog, ns.Name, v)
		d.add(a, nil, containsEdge(nsMRN, *a.MRN))
	}
	return nil
}
