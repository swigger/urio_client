#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
dist=${1:-${IPSEL_DIST:-}}
case "$(go env GOOS)" in
  darwin) library=libipsel.dylib ;;
  linux) library=libipsel.so ;;
  windows) library=ipsel.dll ;;
  *) echo 'Unsupported operating system' >&2; exit 1 ;;
esac
if [ -n "$dist" ]; then
  [ -f "$dist/$library" ] || { echo "Missing $dist/$library" >&2; exit 1; }
elif [ ! -f "bin/$library" ]; then
  echo "Usage: sh scripts/build.sh /path/to/ip-sel/dist/<target> (or set IPSEL_DIST)" >&2
  exit 1
fi
mkdir -p bin
CGO_ENABLED=1 go build -trimpath -o bin/urio.new ./cmd/urio
if [ -n "$dist" ]; then
  cp "$dist/$library" "bin/$library.new"
  mv "bin/$library.new" "bin/$library"
  for file in README.md THIRD_PARTY.md update_openasn.py; do
    [ ! -f "$dist/$file" ] || cp "$dist/$file" "bin/ipsel-$file"
  done
fi
mv bin/urio.new bin/urio
printf '%s\n' "Built bin/urio with bin/$library"
