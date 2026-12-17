package hoglake

// HoglakeCatalogFields describes the metadata fields emitted for catalog
// assets. It is documentation-only, so tooling can introspect the shape of
// the metadata map.
type HoglakeCatalogFields struct {
	DataPath string `json:"data_path" metadata:"data_path" description:"Object store prefix that holds the catalog's data"`
}

// HoglakeNamespaceFields describes the metadata fields emitted for
// namespace assets.
type HoglakeNamespaceFields struct {
	Catalog   string `json:"catalog" metadata:"catalog" description:"Catalog the namespace belongs to"`
	Namespace string `json:"namespace" metadata:"namespace" description:"Name of the namespace"`
}

// HoglakeTableFields describes the metadata fields emitted for table assets.
// Each of the table's custom properties is also emitted as its own key.
type HoglakeTableFields struct {
	Catalog       string `json:"catalog" metadata:"catalog" description:"Catalog the table belongs to"`
	Namespace     string `json:"namespace" metadata:"namespace" description:"Namespace the table belongs to"`
	TableUUID     string `json:"table_uuid" metadata:"table_uuid" description:"UUID of this incarnation of the table"`
	PartitionSpec string `json:"partition_spec" metadata:"partition_spec" description:"How the table is partitioned, such as day(ts)"`
	SortSpec      string `json:"sort_spec" metadata:"sort_spec" description:"How the table is sorted, such as ts desc nulls_last"`
}

// HoglakeViewFields describes the metadata fields emitted for view assets.
// The view's SQL is the asset's query.
type HoglakeViewFields struct {
	Catalog   string `json:"catalog" metadata:"catalog" description:"Catalog the view belongs to"`
	Namespace string `json:"namespace" metadata:"namespace" description:"Namespace the view belongs to"`
	ViewUUID  string `json:"view_uuid" metadata:"view_uuid" description:"UUID of the view"`
	Dialect   string `json:"dialect" metadata:"dialect" description:"SQL dialect the view is written in"`
}
