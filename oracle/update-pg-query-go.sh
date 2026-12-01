#!/usr/bin/env bash
# Populates oracle/pg_query_go/ — the cgo oracle's pg_query_go dependency —
# because no pg_query_go release ships libpg_query 18 yet. This reproduces
# pg_query_go's own `make update_source` against the pinned libpg_query tag:
# pg_query_go (Go wrapper, at PG_QUERY_GO_COMMIT) + libpg_query 18.1.0
# (vendored C sources, protobuf definitions, testdata).
#
# oracle/go.mod points at the output with a `replace` directive; run this
# script before building the oracle (cmd/regenerate, cmd/difftest, oracle
# benchmarks). Requires: git, go, protoc on PATH.
#
# Usage: update-pg-query-go.sh [libpg_query-checkout] [pg_query_go-checkout]
#   Optional args reuse existing checkouts (at the pins below) instead of
#   cloning.
set -euo pipefail

LIBPG_QUERY_TAG=18.1.0
# pg_query_go main as of 2026-08-17 (last commit before this script was
# written; there is no PG 18 release tag to pin yet).
PG_QUERY_GO_COMMIT=41be2fe356797a0034247dc46a72a7aa3e7bbe92

cd "$(dirname "$0")"
DEST=$PWD/pg_query_go
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

LIBDIR=${1:-}
if [[ -z $LIBDIR ]]; then
  git clone --depth 1 --branch "$LIBPG_QUERY_TAG" \
    https://github.com/pganalyze/libpg_query "$TMP/libpg_query"
  LIBDIR=$TMP/libpg_query
fi

rm -rf "$DEST"
if [[ -n ${2:-} ]]; then
  cp -a "$2" "$DEST"
  rm -rf "$DEST/.git"
else
  git clone https://github.com/pganalyze/pg_query_go "$DEST"
  git -C "$DEST" checkout --quiet "$PG_QUERY_GO_COMMIT"
  rm -rf "$DEST/.git"
fi

# The steps of pg_query_go's `make update_source` (its curl of the release
# tarball replaced by the git checkout above). libpg_query 18.1.0 replaced
# protobuf-c with upb, so the "Protobuf library code" step copies the vendored
# upb runtime and the upb-generated pg_query minitables instead — the same
# files libpg_query's own Makefile compiles (UPB_SRC_FILES, UPB_INCLUDES).
cd "$DEST"
rm -f parser/*.c parser/*.h
rm -rf parser/include
cp -a "$LIBDIR"/src/* parser/
mv parser/postgres/include parser/include/postgres
rm parser/pg_query_outfuncs_protobuf_cpp.cc
mv parser/postgres/* parser/
rmdir parser/postgres
cp -a "$LIBDIR"/pg_query.h "$LIBDIR"/postgres_deparse.h parser/include
# New in 18.1.0: pg_query.h includes pg_query_scan_tokens.h.
if [[ -f "$LIBDIR"/pg_query_scan_tokens.h ]]; then
  cp -a "$LIBDIR"/pg_query_scan_tokens.h parser/include
fi
mkdir -p bin
GOBIN=$PWD/bin go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
PATH="$PWD/bin:$PATH" protoc --proto_path="$LIBDIR"/protobuf \
  --go_out=. --go_opt=Mpg_query.proto=/pg_query --go_opt=paths=source_relative \
  "$LIBDIR"/protobuf/pg_query.proto
mkdir -p parser/include/protobuf
cp -a "$LIBDIR"/protobuf/*.h parser/include/protobuf
cp -a "$LIBDIR"/protobuf/pg_query.upb_minitable.c parser/
cp -a "$LIBDIR"/vendor/upb/upb.c parser/
cp -a "$LIBDIR"/vendor/upb/upb parser/include/upb
cp -a "$LIBDIR"/vendor/upb/third_party/utf8_range/utf8_range.c \
  "$LIBDIR"/vendor/upb/third_party/utf8_range/*.inc parser/
cp -a "$LIBDIR"/vendor/upb/third_party/utf8_range/*.h parser/include
mkdir -p parser/include/xxhash
cp -a "$LIBDIR"/vendor/xxhash/*.h parser/include
cp -a "$LIBDIR"/vendor/xxhash/*.h parser/include/xxhash
cp -a "$LIBDIR"/vendor/xxhash/*.c parser/
# libpg_query 18.1.0 dropped testdata/ (fingerprint.json now lives only as
# test/fingerprint_tests.c, which cmd/regenerate's inline tier already reads),
# so keep pg_query_go's own testdata at PG_QUERY_GO_COMMIT when the tag has
# none. cmd/regenerate's pg_query_go tier only reads its inputs.
if [[ -d "$LIBDIR"/testdata ]]; then
  rm -rf testdata
  cp -a "$LIBDIR"/testdata testdata
fi
bash scripts/gokeep.sh

echo "oracle/pg_query_go ready: pg_query_go@$PG_QUERY_GO_COMMIT + libpg_query $LIBPG_QUERY_TAG"
