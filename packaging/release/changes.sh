#!/bin/sh
# Reads what changed since the last release from the subjects of the commits. A test version does not count as a release.
# "changes.sh version" prints the next version, or nothing when no user notices a change. "changes.sh notes" prints the list.
set -eu

last=$(git describe --tags --abbrev=0 --match 'v*' --exclude '*-*')

subjects() {
	git log --reverse --format=%s "$last..HEAD" | sed -nE \
		-e "s/^($1)\(([^)]*)\)!?: (.*)/- **\2:** \3/p" \
		-e "s/^($1)!?: (.*)/- \2/p"
}

section() {
	changes=$(subjects "$2")
	if [ -n "$changes" ]; then
		printf '\n### %s\n\n%s\n' "$1" "$changes"
	fi
}

case ${1:-} in
version)
	old=${last#v}
	major=${old%%.*}
	rest=${old#*.}
	minor=${rest%%.*}
	patch=${rest#*.}
	if [ -n "$(subjects feat)" ]; then
		echo "v$major.$((minor + 1)).0"
	elif [ -n "$(subjects 'fix|perf')" ]; then
		echo "v$major.$minor.$((patch + 1))"
	fi
	;;
notes)
	echo "Read the [upgrade guide](https://github.com/kodykebab/firekeeper/blob/main/docs/guide/upgrade.md) before you upgrade from $last."
	section New feat
	section Fixed fix
	section Faster perf
	;;
*)
	echo "usage: changes.sh version|notes" >&2
	exit 2
	;;
esac
