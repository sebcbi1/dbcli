#!/bin/sh
# Prints the license text of every module compiled into dbcli, for
# THIRD_PARTY_LICENSES.txt in a release archive (MIT and BSD need the notice
# shipped with the binary; Apache-2.0 needs a NOTICE file passed on too). Run from the repository root after `go mod download`.
set -eu
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./... | sort -uf |
while read -r path version; do
	dir=$(go list -m -f '{{.Dir}}' "$path")
	file=$(ls "$dir" | grep -i -m1 '^licen[cs]e\|^copying' || true)
	if [ -z "$file" ]; then
		echo "licenses.sh: no license file in $path $version" >&2
		exit 1
	fi
	printf '================================================================\n%s %s\n================================================================\n\n' "$path" "$version"
	cat "$dir/$file"
	printf '\n'
	for notice in $(ls "$dir" | grep -i '^notice' || true); do
		printf -- '---- %s ----\n\n' "$notice"
		cat "$dir/$notice"
		printf '\n'
	done
done
