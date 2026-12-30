#!/usr/bin/env bash
# The release workflow fills in the version and the public verification key.
set -euo pipefail

install_firekeeper() (
    local version='@VERSION@' arch file url answer installed
    if (( EUID == 0 )); then
        echo 'Run this as your own user. Firekeeper uses sudo when needed.' >&2
        return 1
    fi
    if [[ ! -t 1 || ! -t 2 ]] || ! exec 3<>/dev/tty; then
        echo 'Open an interactive terminal or connect with ssh -t.' >&2
        return 1
    fi
    exec <&3 3>&-
    if [[ ! -r /etc/os-release ]]; then
        echo 'Use the manual installation guide for this system.' >&2
        return 1
    fi
    . /etc/os-release
    case "$ID:$VERSION_ID" in
        debian:12|debian:13|ubuntu:24.04) ;;
        *) echo 'Guided setup supports Debian 12 or 13 and Ubuntu 24.04.' >&2; return 1 ;;
    esac
    for tool in sudo dpkg dpkg-query apt-get curl openssl sha256sum awk timeout; do
        command -v "$tool" >/dev/null || { echo "Install $tool first." >&2; return 1; }
    done
    arch=$(dpkg --print-architecture)
    case "$arch" in
        arm64|amd64) ;;
        *) echo "Unsupported architecture: $arch" >&2; return 1 ;;
    esac
    echo "Firekeeper $version on $PRETTY_NAME ($arch)"
    if [[ -x /usr/bin/fk ]]; then
        installed=$(/usr/bin/fk version)
        if [[ "$installed" != "$version" ]]; then
            echo "Found fk $installed. Read the upgrade guide before replacing the CLI." >&2
            return 1
        fi
    else
        for file in /etc/firekeeper/{controller,agent}.yaml /var/lib/firekeeper-{controller,agent} /usr/bin/firekeeper-{controller,agent}; do
            if [[ -e "$file" ]]; then
                echo 'Found an existing installation. Use the upgrade or recovery guide.' >&2
                return 1
            fi
        done
        if command -v fk >/dev/null || dpkg-query -W firekeeper-cli >/dev/null 2>&1; then
            echo 'Found another fk installation. Check it before continuing.' >&2
            return 1
        fi
        printf 'Install the Firekeeper CLI and open guided setup? [y/N] '
        read -r answer
        case "$answer" in y|Y|yes|YES) ;; *) return 0 ;; esac
        work=$(mktemp -d)
        trap 'rm -rf -- "$work"' EXIT
        url="https://github.com/kodykebab/firekeeper/releases/download/v$version"
        file="firekeeper-cli_${version}_linux_${arch}.deb"
        (
            cd "$work"
            cat >release.pub <<'KEY'
@PUBLIC_KEY@
KEY
            for asset in checksums.txt checksums.txt.sig "$file"; do
                curl -q -fsSL --proto '=https' --connect-timeout 15 --max-time 300 \
                    --max-filesize 536870912 -o "$asset" "$url/$asset"
            done
            openssl pkeyutl -verify -pubin -inkey release.pub -rawin -in checksums.txt -sigfile checksums.txt.sig
            awk -v file="$file" '$2 == file' checksums.txt | sha256sum --check --strict
            sudo timeout 15m apt-get --no-remove --no-upgrade install -y "./$file"
        )
        rm -rf -- "$work"
        trap - EXIT
    fi
    /usr/bin/fk setup
)

# A truncated download must not start an installation.
install_firekeeper
