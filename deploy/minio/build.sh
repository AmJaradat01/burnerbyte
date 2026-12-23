#!/bin/sh
# Builds minio or mc from upstream source at a pinned commit, against the
# patched dependency set committed next to this script (<name>.go.mod and
# <name>.go.sum), with the -X flags MinIO's own build sets.
#
#   build.sh <minio|mc> <commit> <commit time, UTC, e.g. 2026-02-12T20:18:48Z>
#
# Every download is checked against the Go checksum database: the module
# itself because no go.sum names it, and its dependencies because the build
# starts from an empty go.sum and lets Go fetch and verify each checksum. The
# result must then match what is committed: go.mod unchanged (nothing was
# re-resolved) and every checksum Go fetched present in <name>.go.sum.
set -eu

name=$1
commit=$2
time=$3
overlay=${OVERLAY:-/overlay}
out=${OUT:-/go/bin}
mod=github.com/minio/$name

die() {
	echo "build.sh: $*" >&2
	exit 1
}

case $time in
[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z) ;;
*) die "commit time '$time' is not YYYY-MM-DDTHH:MM:SSZ" ;;
esac
[ "$(go env GOSUMDB)" != off ] || die "GOSUMDB is off"
for v in GONOSUMDB GONOSUMCHECK GOPRIVATE GOINSECURE; do
	[ -z "$(go env "$v" 2>/dev/null)" ] || die "$v must be empty"
done
case $(go env GOFLAGS) in *-mod=* | *-insecure*) die "GOFLAGS must not set -mod or -insecure" ;; esac

short=$(echo "$commit" | cut -c1-12)
version="v0.0.0-$(echo "$time" | tr -d ':TZ-')-$short"
dir=$(go mod download -json "$mod@$version" | sed -n 's/^[[:space:]]*"Dir": "\(.*\)",*$/\1/p')
[ -n "$dir" ] && [ -f "$dir/go.mod" ] || die "could not download $mod@$version"

src=$(mktemp -d)
cp -R "$dir/." "$src"
chmod -R u+w "$src"
cp "$overlay/$name.go.mod" "$src/go.mod"
: >"$src/go.sum"
cd "$src"

# What upstream's buildscripts/gen-ldflags.go produces for a build of a
# commit with no release tag.
tag="DEVELOPMENT.$(echo "$time" | tr ':' '-')"
go build -mod=mod -ldflags "-s -w \
	-X $mod/cmd.Version=$time \
	-X $mod/cmd.CopyrightYear=$(echo "$time" | cut -c1-4) \
	-X $mod/cmd.ReleaseTag=$tag \
	-X $mod/cmd.CommitID=$commit \
	-X $mod/cmd.ShortCommitID=$short" -o "$out/$name" .

cmp -s go.mod "$overlay/$name.go.mod" || die "go.mod changed during the build: regenerate $name.go.mod"
sort -u go.sum >"$src/.fetched"
sort -u "$overlay/$name.go.sum" >"$src/.pinned"
extra=$(comm -23 "$src/.fetched" "$src/.pinned")
[ -z "$extra" ] || die "checksums not in $name.go.sum: $extra"

if [ "$name" = minio ]; then
	mkdir -p /licenses
	cp LICENSE CREDITS /licenses/
fi
cd /
rm -rf "$src"
"$out/$name" --version
