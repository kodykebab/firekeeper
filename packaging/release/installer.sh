#!/bin/sh
# Render the installer for one release from the repository root.
set -eu
version=${1#v}
case "$version" in
    ''|*[!A-Za-z0-9.-]*) echo 'Invalid release version' >&2; exit 1 ;;
esac
sed -e "s/@VERSION@/$version/g" -e '/^@PUBLIC_KEY@$/{
r cmd/firekeeper/release.pub
d
}' packaging/install.sh
