The Hoglake plugin discovers catalogs, namespaces, tables and views from a [hoglake](https://github.com/PostHog/hoglake) server through its REST API. Marmot connects to the server's API port and sends only read requests. Tables come with their columns, comments, custom properties, partitioning and sort order, and views come with their SQL. Each catalog contains its namespaces, and each namespace contains its tables and views.

Assets are identified in their MRN by `catalog.namespace.object`, for example `mrn://asset/table/hoglake/prod.analytics.events`. Set `zone` to a short name such as `prod-eu` when you run two hoglake servers, and it becomes part of every MRN. The name is one you choose, not a cloud availability zone.

Row counts, sizes and column counts are recorded as the `asset.row_count`, `asset.size_bytes` and `asset.column_count` statistics rather than as metadata, because they change whenever data is written. Hoglake reports catalog totals only once its sampler has run, and never for Hoglite catalogs, so those catalogs have no statistics.

## Required permissions

The token needs the `read` scope on every catalog you want in Marmot. Under hoglake's own `local` issuer, mint one of these tokens.

A read-only operator token sees every PostgreSQL catalog, including catalogs created later, and cannot write. It needs `HOGLAKE_AUTH_READ_ONLY_OPERATOR_AUDIENCE` set on the server, to a value that differs from `HOGLAKE_AUTH_AUDIENCE`. Mint it with:

```sh
hoglake-server token mint --operator --scope read --ttl 365d
```

A tenant read token works without any server change, but you mint a new one when you add a catalog. Mint it with:

```sh
hoglake-server token mint --catalog prod --catalog staging --scope read --ttl 365d
```

Never give Marmot a full `--operator` token, because it is admin over every catalog. With [hoglake-operator](https://github.com/TomBurdge/hoglake-operator), run the command in the server pod, which already holds the signing key:

```sh
kubectl exec -n warehouse deploy/lake-api -- \
  /app/bin/hoglake-server token mint --operator --scope read --ttl 365d
```

A minted token is not rotated for you. Mint a new one before its `--ttl` runs out, or runs start to fail with a 401.

## Authentication

When hoglake runs with auth off, set only `host`:

```yaml
host: "http://lake-api.warehouse.svc.cluster.local:8080"
```

To send a token, set `token`:

```yaml
host: "http://lake-api.warehouse.svc.cluster.local:8080"
token: "${HOGLAKE_TOKEN}"
```

When an identity provider issues hoglake's tokens, set the client credentials, which are the settings hoglake's Trino connector uses too. Marmot fetches a fresh token for each run:

```yaml
host: "https://hoglake.example.com"
token_uri: "https://idp.example.com/oauth/token"
client_id: "marmot"
client_secret: "${HOGLAKE_CLIENT_SECRET}"
audience: "hoglake"
```

Marmot always checks the identity provider's TLS certificate. `verify_ssl` applies only to the hoglake server.

## Hoglite catalogs

A hoglake token reaches at most one Hoglite catalog, and read-only operator tokens do not list Hoglite catalogs. Create one pipeline per Hoglite catalog, with a token for that catalog and `catalogs` set to its name.

## Failed runs

A run fails, and withdraws nothing, when a read fails: a 403, a 401, or a 429 or 5xx that persists after 3 retries. The plugin waits for hoglake's `Retry-After`, up to 30 seconds. An object hoglake answers 404 for is gone, so it is left out, and Marmot withdraws its asset as [MRNs](https://marmotdata.io/docs/MRNs) describes.

Hoglake leaves catalogs a token cannot read out of its listing, so a catalog the token loses looks dropped and Marmot withdraws it. Set `catalogs` to the catalogs you expect, and a catalog missing from the listing fails the run instead.

## Trino

Trino's `hoglake` connector reads one hoglake catalog per Trino catalog. To make its tables the same assets this plugin discovers, map the Trino catalog in the Trino plugin's `catalog_map`, with `database` set to the hoglake catalog and `zone` set to this plugin's zone.

## Limits

Namespaces that another hoglake serves (remote namespaces) are skipped; catalog them from the server that serves them. Hoglake's table listing is not paged, so a namespace with tens of thousands of tables returns a large response. The plugin reads 8 tables at a time.
