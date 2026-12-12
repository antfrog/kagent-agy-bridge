#!/bin/sh
set -eu

MANIFEST_URL='https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_amd64_musl.json'
GCS_PREFIX='https://storage.googleapis.com/antigravity-public/antigravity-cli/'
INSTALL_DIR="${AGY_INSTALL_DIR:-/opt/agy}"

fail() {
    printf 'install-agy: %s\n' "$1" >&2
    exit 1
}

curl_https() {
    curl --fail --silent --show-error --location \
        --proto '=https' --proto-redir '=https' \
        --connect-timeout 15 --retry 3 --max-time 180 "$@"
}

parse_json_string() {
    printf '%s\n' "$1" | sed -n 's/.*"'"$2"'"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1
}

validate_version() {
    case "$1" in
        '' | *[!0-9A-Za-z._-]* | -* | *- | .* | *. | *..* )
            return 1
            ;;
        [0-9]*)
            return 0
            ;;
        *)
            return 1
            ;;
    esac
}

validate_sha512() {
    case "$1" in
        '' | *[!0-9a-fA-F]*)
            return 1
            ;;
    esac
    [ "${#1}" -eq 128 ]
}

normalize_sha512() {
    printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

fetch_latest_manifest() {
    manifest_json=$(curl_https "$MANIFEST_URL")
    manifest_version=$(parse_json_string "$manifest_json" "version")
    manifest_url=$(parse_json_string "$manifest_json" "url")
    manifest_sha512=$(parse_json_string "$manifest_json" "sha512")

    if ! validate_version "$manifest_version"; then
        fail "invalid version in release manifest"
    fi
    case "$manifest_url" in
        "${GCS_PREFIX}"*) ;;
        *) fail "unexpected download URL in release manifest" ;;
    esac
    if ! validate_sha512 "$manifest_sha512"; then
        fail "invalid SHA-512 checksum in release manifest"
    fi
    manifest_sha512=$(normalize_sha512 "$manifest_sha512")
}

installed_version() {
    if [ -x "${INSTALL_DIR}/agy" ]; then
        "${INSTALL_DIR}/agy" --version 2>/dev/null || true
    fi
}

requested_version="${AGY_VERSION:-}"
requested_url="${AGY_URL:-}"
requested_sha512="${AGY_SHA512:-}"

if [ -n "$requested_sha512" ]; then
    if ! validate_sha512 "$requested_sha512"; then
        fail "AGY_SHA512 must be a 128-character hexadecimal SHA-512 digest"
    fi
    requested_sha512=$(normalize_sha512 "$requested_sha512")
fi

if [ -n "$requested_url" ]; then
    case "$requested_url" in
        https://*) ;;
        *) fail "AGY_URL must use https://" ;;
    esac
fi

if [ -z "$requested_version" ] || [ "$requested_version" = "latest" ]; then
    if [ -n "$requested_url" ] || [ -n "$requested_sha512" ]; then
        fail "AGY_VERSION must be set to a specific version when AGY_URL or AGY_SHA512 is provided"
    fi
    fetch_latest_manifest
    target_version="$manifest_version"
    download_url="$manifest_url"
    expected_sha512="$manifest_sha512"
else
    if ! validate_version "$requested_version"; then
        fail "invalid AGY_VERSION: $requested_version"
    fi
    target_version="${requested_version%%-*}"
    if ! validate_version "$target_version"; then
        fail "invalid AGY_VERSION: $requested_version"
    fi

    current_version=$(installed_version)
    if [ "$current_version" = "$target_version" ]; then
        printf 'install-agy: Antigravity CLI %s is already installed\n' "$target_version"
        exit 0
    fi

    if [ -n "$requested_url" ]; then
        if [ -z "$requested_sha512" ]; then
            fail "AGY_SHA512 is required when AGY_URL is set"
        fi
        download_url="$requested_url"
        expected_sha512="$requested_sha512"
    else
        case "$requested_version" in
            *-*)
                download_url="${GCS_PREFIX}${requested_version}/linux-x64-musl/cli_linux_x64_musl.tar.gz"
                if [ -n "$requested_sha512" ]; then
                    expected_sha512="$requested_sha512"
                else
                    fetch_latest_manifest
                    if [ "$manifest_url" = "$download_url" ]; then
                        expected_sha512="$manifest_sha512"
                    else
                        fail "AGY_SHA512 is required when pinning AGY_VERSION=${requested_version} (latest is ${manifest_version})"
                    fi
                fi
                ;;
            *)
                fetch_latest_manifest
                if [ "$manifest_version" != "$target_version" ]; then
                    fail "requested AGY_VERSION=${target_version} does not match latest release (${manifest_version}); set AGY_VERSION=<version>-<build-id> (or AGY_URL) and AGY_SHA512 to pin an older release"
                fi
                download_url="$manifest_url"
                expected_sha512="${requested_sha512:-$manifest_sha512}"
                ;;
        esac
    fi
fi

current_version=$(installed_version)
if [ "$current_version" = "$target_version" ]; then
    printf 'install-agy: Antigravity CLI %s is already installed\n' "$target_version"
    exit 0
fi

staging_dir=$(mktemp -d "${INSTALL_DIR}/.install-agy.XXXXXX")
trap 'rm -rf "$staging_dir"' EXIT

archive="${staging_dir}/cli.tar.gz"
curl_https "$download_url" --output "$archive"
printf '%s  %s\n' "$expected_sha512" "$archive" | sha512sum -c - >/dev/null

tar -xzf "$archive" -C "$staging_dir" antigravity
chmod 0555 "${staging_dir}/antigravity"

actual_version=$("${staging_dir}/antigravity" --version)
if [ "$actual_version" != "$target_version" ]; then
    fail "downloaded binary reported version '${actual_version}', expected '${target_version}'"
fi

ln -s antigravity "${staging_dir}/agy"
mv -f "${staging_dir}/antigravity" "${INSTALL_DIR}/antigravity"
mv -f "${staging_dir}/agy" "${INSTALL_DIR}/agy"

test "$("${INSTALL_DIR}/agy" --version)" = "$target_version"
printf 'install-agy: installed Antigravity CLI %s\n' "$target_version"
