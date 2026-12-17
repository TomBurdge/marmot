# hoglake

`compose.yml` starts Postgres 18 and the hoglake server built from hoglake commit `d510e91b` (hoglake 1.4.12), both pinned by digest, with hoglake's auth off. The plugin reads only catalog metadata over hoglake's REST API, and hoglake creates catalogs, namespaces, tables and views without touching object storage, so no object store runs. Its S3 settings name an address it never contacts.

`fixture/seed.json` is the list of REST requests the test sends: catalog `shop`, namespace `shop.sales`, tables `orders` (a non-null key with a comment, a decimal, a list and a timestamp) and `customers`, and a trino-dialect view `big_orders`.

Removal: `fixture/remove.json` drops `shop.sales.customers`; its asset and CONTAINS edge must go (web/docs/docs/MRNs/index.md).

Break: `fixture/break.json` drops `big_orders` and creates it again as a spark-dialect view, which changes its `dialect` metadata. The pinned server has no in-place view replace.

Limits: auth off, PostgreSQL-backed catalogs only (no Hoglite), and no partitioned or sorted tables, whose rendering the plugin's unit tests cover.
