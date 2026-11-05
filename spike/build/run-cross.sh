#!/usr/bin/env bash
# Throwaway spike: runs inside goreleaser-cross. Builds the ducklake archives
# and links the test binary for each named target.
# Usage: run-cross.sh <work-dir> <prog-dir> <target>...
set -uo pipefail
W=$1 PROG=$2; shift 2
B=$(dirname "$0")
P=/gomod/go.duckdb.org/libduckdb
mkdir -p "$W/bin"
status=0
for t in "$@"; do
  case $t in
    linux-arm64)  goos=linux  goarch=arm64 cc=aarch64-linux-gnu-gcc cxx=aarch64-linux-gnu-g++ ar=aarch64-linux-gnu-ar ranlib=aarch64-linux-gnu-ranlib ;;
    darwin-amd64) goos=darwin goarch=amd64 cc=o64-clang  cxx=o64-clang++  ar=x86_64-apple-darwin25-ar  ranlib=x86_64-apple-darwin25-ranlib ;;
    darwin-arm64) goos=darwin goarch=arm64 cc=oa64-clang cxx=oa64-clang++ ar=aarch64-apple-darwin25-ar ranlib=aarch64-apple-darwin25-ranlib ;;
    *) echo "unknown target $t"; exit 2 ;;
  esac
  echo "######## $t"
  if CC=$cc CXX=$cxx AR=$ar RANLIB=$ranlib bash "$B/build2.sh" "$W/src-duckdb" "$W/src-ducklake" "$W/src-croaring" "$P/$t@v0.20000.0" "$W/out-$t" \
     && CC=$cc CXX=$cxx bash "$B/link.sh" "$goos" "$goarch" "$W/out-$t/lib" "$PROG" "$W/bin/spike-ducklake-$t"; then
    echo "RESULT $t: LINKED"
  else
    echo "RESULT $t: FAILED"; status=1
  fi
done
exit $status
