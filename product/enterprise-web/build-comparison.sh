#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
	echo "usage: build-comparison.sh OUTPUT_DIRECTORY" >&2
	exit 2
fi

source_directory=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repository_root=$(CDPATH= cd -- "$source_directory/../.." && pwd)
# Keep the product, Runtime and SDK identical so the comparison isolates the
# released Agent Harness change instead of mixing package-graph differences.
previous_agent_version=v0.1.141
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
		-require=github.com/domainry/domainry-agent@$previous_agent_version
	go mod tidy
	resolved_agent_version=$(go list -m -f '{{.Version}}' github.com/domainry/domainry-agent)
	if [ "$resolved_agent_version" != "$previous_agent_version" ]; then
		echo "baseline Agent resolved to $resolved_agent_version, want $previous_agent_version" >&2
		exit 1
	fi
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_root/domainry-enterprise-previous" .
)

(
	cd "$repository_root"
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$build_root/domainry-enterprise-web-verifier" ./cmd/domainry-enterprise-web-verifier
)

install -m 0755 "$build_root/domainry-enterprise-current" "$output_directory/domainry-enterprise-current"
install -m 0755 "$build_root/domainry-enterprise-previous" "$output_directory/domainry-enterprise-previous"
install -m 0755 "$build_root/domainry-enterprise-web-verifier" "$output_directory/domainry-enterprise-web-verifier"
