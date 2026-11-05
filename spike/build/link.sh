#!/usr/bin/env bash
# Throwaway spike: link the test binary for one target against the
# archives build2.sh produced. Usage: link.sh <goos> <goarch> <libdir> <go-src> <out-binary>
set -euo pipefail
GOOS_T=$1 GOARCH_T=$2 L=$3 SRC=$4 BIN=$5
: "${CC:?}" "${CXX:?}"
DEPS="-lduckdb_static_extension_loader -lducklake_extension -lroaring -lduckdb_httplib -lduckdb_loadable_extensions -lautocomplete_extension -lcore_functions_extension -licu_extension -ljson_extension -lparquet_extension -ltpcds_extension -ltpch_extension -lduckdb_static"
if [ "$GOOS_T" = linux ]; then
  LDF="-L$L $DEPS -lstdc++ -lm -ldl"; GOLD='-s -w -extldflags "-static"'; TAGS=duckdb_use_static_lib,netgo,osusergo
else
  LDF="-L$L $DEPS -lc++"; GOLD='-s -w'; TAGS=duckdb_use_static_lib
fi
CGO_ENABLED=1 GOOS=$GOOS_T GOARCH=$GOARCH_T CGO_CPPFLAGS="-DDUCKDB_STATIC_BUILD" CGO_LDFLAGS="$LDF" \
  go -C "$SRC" build -tags="$TAGS" -trimpath -ldflags "$GOLD" -o "$BIN" .
file "$BIN"
