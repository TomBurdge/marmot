#!/usr/bin/env bash
# Throwaway spike: build ducklake + CRoaring as static archives for one
# target against DuckDB's published static libs (no DuckDB source build).
# Usage: CC=.. CXX=.. AR=.. RANLIB=.. build2.sh <duckdb-src> <ducklake-src> <croaring-src> <prebuilt-libdir> <out-dir>
set -euo pipefail
DUCKDB=$1 DUCKLAKE=$2 ROAR=$3 PREBUILT=$4 OUT=$5
: "${CC:?}" "${CXX:?}" "${AR:?}" "${RANLIB:?}"
JOBS=$(nproc)
rm -rf "$OUT" && mkdir -p "$OUT/obj/roaring" "$OUT/obj/ducklake" "$OUT/lib"
echo "CC=$CC CXX=$CXX ($($CXX --version | head -1))"

echo "== roaring"
export CC CXX OUT
find "$ROAR/src" -name '*.c' | xargs -P "$JOBS" -I{} sh -c \
  '$CC -O2 -DNDEBUG -I"$0/include" -I"$0/src" -c "$1" -o "$OUT/obj/roaring/$(echo "$1" | md5sum | cut -c1-12).o"' "$ROAR" {}
$AR rcs "$OUT/lib/libroaring.a" "$OUT"/obj/roaring/*.o && $RANLIB "$OUT/lib/libroaring.a"

echo "== ducklake ($(find "$DUCKLAKE/src" -name '*.cpp' | wc -l) files)"
CXXFLAGS="-std=c++17 -O2 -DNDEBUG -DDUCKDB_MAJOR_VERSION=2 -DDUCKDB_MINOR_VERSION=0 -DDUCKDB_PATCH_VERSION=0 \
  -DEXT_VERSION_DUCKLAKE=\"417a911\" ${EXTRA_CXXFLAGS:-} \
  -I$DUCKLAKE/src/include -I$DUCKDB/src/include -I$DUCKDB/third_party/fmt/include -I$DUCKDB/third_party/miniz \
  -I$ROAR/include -I$ROAR/cpp"
export CXXFLAGS
find "$DUCKLAKE/src" -name '*.cpp' | xargs -P "$JOBS" -I{} sh -c \
  '$CXX $CXXFLAGS -w -c "$0" -o "$OUT/obj/ducklake/$(echo "$0" | md5sum | cut -c1-12).o" || { echo "COMPILE FAIL: $0"; exit 255; }' {}

# What extension/loader/extension_describe.c.in renders for a CPP extension.
cat > "$OUT/obj/ducklake_describe.c" <<'EOF'
#include "duckdb_static_extension.h"
void ducklake_duckdb_cpp_init(void *loader);
int32_t duckdb_extension_ducklake_describe(duckdb_extension_descriptor *descriptor) {
	if (descriptor->version < 1) {
		descriptor->set_error(descriptor, "extension ducklake needs descriptor layout 1");
		return 1;
	}
	descriptor->version = 1;
	descriptor->name = "ducklake";
	descriptor->extension_version = "417a911";
	descriptor->api_version = "v2.0.0";
	descriptor->entry_cpp = (void (*)(void))ducklake_duckdb_cpp_init;
	return 0;
}
EOF
$CC -O2 -I"$PREBUILT" -c "$OUT/obj/ducklake_describe.c" -o "$OUT/obj/ducklake_describe.o"
$AR rcs "$OUT/lib/libducklake_extension.a" "$OUT"/obj/ducklake/*.o "$OUT/obj/ducklake_describe.o"
$RANLIB "$OUT/lib/libducklake_extension.a"

echo "== loader (prebuilt loader + one ducklake line)"
sed -e 's/^int32_t duckdb_register_static_extensions(void) {/int32_t duckdb_extension_ducklake_describe(duckdb_extension_descriptor *descriptor);\n&/' \
    -e 's/^\treturn result;/\tresult |= duckdb_register_static_extension(duckdb_extension_ducklake_describe) != 0;\n&/' \
    "$PREBUILT/static_extension_loader.c" > "$OUT/obj/static_extension_loader.c"
grep -c ducklake "$OUT/obj/static_extension_loader.c"
$CC -O2 -I"$PREBUILT" -c "$OUT/obj/static_extension_loader.c" -o "$OUT/obj/static_extension_loader.o"
$AR rcs "$OUT/lib/libduckdb_static_extension_loader.a" "$OUT/obj/static_extension_loader.o"
$RANLIB "$OUT/lib/libduckdb_static_extension_loader.a"

cp "$PREBUILT"/*.a "$OUT/lib/"
echo "== done"; ls "$OUT/lib"
