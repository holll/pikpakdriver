#!/usr/bin/env bash
# Run from the repository root on Linux with Go, Python 3 and GNU coreutils.
set -euo pipefail

version=${1:?usage: build-release.sh <vX.Y.Z|dev> [output-directory]}
if [[ $version != dev && ! $version =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo 'Expected a stable version tag like v0.1.0' >&2
  exit 1
fi
out=${2:-dist}
mkdir -p "$out"
out=$(realpath "$out")
if [[ -n $(ls -A "$out") ]]; then
  echo "Output directory must be empty: $out" >&2
  exit 1
fi

export CGO_ENABLED=0
ldflags="-s -w -X github.com/holll/pikpakdriver/internal/cli.version=$version"
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name="pikpakdriver_${version}_${os}_${arch}"
    echo "Building $name"
    binary=pikpakdriver
    if [[ $os == windows ]]; then binary+=.exe; fi
    GOOS=$os GOARCH=$arch go build -mod=readonly -trimpath -ldflags "$ldflags" -o "$out/$binary" ./cmd/pikpakdriver
    if [[ $os/$arch == "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" ]]; then
      [[ $("$out/$binary" version) == "pikpakdriver $version" ]]
    fi
    if [[ $os == windows ]]; then
      python3 -m zipfile -c "$out/$name.zip" "$out/$binary" README.md LICENSE
    else
      tar -czf "$out/$name.tar.gz" README.md LICENSE -C "$out" "$binary"
    fi
    rm -- "$out/$binary"
  done
done
(
  cd "$out"
  sha256sum *.tar.gz *.zip > SHA256SUMS
  sha256sum --check SHA256SUMS
)
