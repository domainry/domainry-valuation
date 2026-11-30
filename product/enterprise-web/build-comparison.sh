#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
	echo "usage: build-comparison.sh OUTPUT_DIRECTORY" >&2
	exit 2
fi

source_directory=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$source_directory/../.." && pwd)
case "$1" in
	/*) output_directory=$1 ;;
	*) output_directory=$(pwd)/$1 ;;
esac

build_root=$(mktemp -d "${TMPDIR:-/tmp}/domainry-enterprise-comparison.XXXXXX")
trap 'rm -rf "$build_root"' EXIT HUP INT TERM
previous_source=$build_root/previous-source
mkdir -p "$previous_source" "$output_directory"

(
	cd "$source_directory"
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_root/domainry-enterprise-current" .
)

cp "$source_directory"/*.go "$source_directory/go.mod" "$source_directory/go.sum" "$source_directory/model.json" "$previous_source/"
(
	cd "$previous_source"
	go mod edit \
		-require=github.com/domainry/domainry-agent@v0.1.113-0.20261129141459-8617368a7863 \
		-require=github.com/domainry/domainry-agent-sdk@v0.1.66-0.20261129203738-a0a63a42c004 \
		-require=github.com/domainry/domainry-audit@v0.1.47 \
		-require=github.com/domainry/domainry-connector-sdk@v0.1.25 \
		-require=github.com/domainry/domainry-identity@v0.2.96 \
		-require=github.com/domainry/domainry-lifecycle@v0.1.46 \
		-require=github.com/domainry/domainry-metadata@v0.1.41 \
		-require=github.com/domainry/domainry-runtime@v0.1.316-0.20261129141638-85384e6e26a5 \
		-require=github.com/domainry/domainry-tools@v0.1.36-0.20261129120455-cccff43bcd85 \
		-require=github.com/domainry/domainry-foundation@v0.2.30 \
		-require=github.com/domainry/domainry-monitoring-sdk@v0.1.19 \
		-require=github.com/domainry/domainry-orm@v0.1.34
	go mod tidy
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_root/domainry-enterprise-previous" .
)

(
	cd "$repository_root"
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_root/domainry-enterprise-web-verifier" ./cmd/domainry-enterprise-web-verifier
)

install -m 0755 "$build_root/domainry-enterprise-current" "$output_directory/domainry-enterprise-current"
install -m 0755 "$build_root/domainry-enterprise-previous" "$output_directory/domainry-enterprise-previous"
install -m 0755 "$build_root/domainry-enterprise-web-verifier" "$output_directory/domainry-enterprise-web-verifier"
