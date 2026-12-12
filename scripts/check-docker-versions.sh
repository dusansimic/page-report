#!/bin/sh
# Fail if the Dockerfile base images drift from the versions pinned in mise.toml.
#   node:<major>        must equal the node major in mise.toml
#   golang:<major.minor> must equal the go major.minor in mise.toml
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
mise_toml="$root/mise.toml"
dockerfile="$root/Dockerfile"

# Value of `<key> = "<value>"` inside mise.toml, first match.
tool_version() {
	sed -n "s/^$1[[:space:]]*=[[:space:]]*\"\\([^\"]*\\)\".*/\\1/p" "$mise_toml" | head -n 1
}

want_node=$(tool_version node | cut -d. -f1)
want_go=$(tool_version go | cut -d. -f1,2)

# Image tags of every FROM line, e.g. `node:24-alpine` -> `24-alpine`.
image_tag() {
	sed -n "s/^FROM[[:space:]][[:space:]]*$1:\\([^[:space:]]*\\).*/\\1/p" "$dockerfile"
}

fail=0

check() {
	name=$1
	want=$2
	pattern=$3
	if [ -z "$want" ]; then
		echo "error: no $name version found in mise.toml" >&2
		fail=1
		return
	fi
	tags=$(image_tag "$name")
	if [ -z "$tags" ]; then
		echo "error: no $name base image found in Dockerfile" >&2
		fail=1
		return
	fi
	for tag in $tags; do
		got=$(printf '%s\n' "$tag" | sed -n "s/^\\($pattern\\)\\([^0-9.].*\\)\\{0,1\\}$/\\1/p")
		if [ "$got" != "$want" ]; then
			echo "error: Dockerfile $name:$tag does not match mise.toml ($name $want)" >&2
			fail=1
		fi
	done
}

check node "$want_node" '[0-9][0-9]*'
check golang "$want_go" '[0-9][0-9]*\.[0-9][0-9]*'

exit "$fail"
