#!/bin/sh
set -eu

root=/opt/alice-chromium
playwright=/opt/alice-playwright
script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
if [ "$(id -u)" != 0 ] || [ "$(uname -m)" != aarch64 ] || [ ! -f /etc/openwrt_release ]; then
    printf '%s\n' 'Run as root on the ARM64 OpenWrt router with Entware mounted at /opt.' >&2
    exit 1
fi

/opt/bin/opkg install node ffmpeg

stage=$(mktemp -d /opt/.alice-runtime.XXXXXX)
trap 'rm -rf "$stage"' EXIT

if [ ! -x "$root/usr/bin/chromium-browser" ]; then
    if [ -e "$root" ]; then
        printf '%s\n' "$root exists without Chromium; finish that installation first." >&2
        exit 1
    fi
    alpine=https://dl-cdn.alpinelinux.org/alpine/v3.22
    archive="$stage/alpine.tar.gz"
    curl -fLSs --retry 2 --connect-timeout 10 --max-time 180 \
        "$alpine/releases/aarch64/alpine-minirootfs-3.22.8-aarch64.tar.gz" -o "$archive"
    digest=$(openssl dgst -sha256 -r "$archive" | cut -d ' ' -f 1)
    [ "$digest" = 36091efacd083c1cf5a8c837272530bff4fc72db1fbfdef559f52de0d890bca4 ]
    mkdir "$stage/root"
    tar xzf "$archive" -C "$stage/root"
    cp -L /etc/resolv.conf "$stage/root/etc/resolv.conf"
    printf '%s\n' "$alpine/main" "$alpine/community" >"$stage/root/etc/apk/repositories"
    mknod -m 666 "$stage/root/dev/null" c 1 3
    mknod -m 666 "$stage/root/dev/zero" c 1 5
    mknod -m 666 "$stage/root/dev/random" c 1 8
    mknod -m 666 "$stage/root/dev/urandom" c 1 9
    chroot "$stage/root" /sbin/apk add --no-cache chromium font-noto-cjk
    mv "$stage/root" "$root"
fi

if [ ! -f "$playwright/package/package.json" ]; then
    if [ -e "$playwright" ]; then
        printf '%s\n' "$playwright exists without Playwright Core; finish that installation first." >&2
        exit 1
    fi
    archive="$stage/playwright.tgz"
    curl -fLSs --retry 2 --connect-timeout 10 --max-time 180 \
        https://registry.npmjs.org/playwright-core/-/playwright-core-1.56.1.tgz -o "$archive"
    digest=$(openssl dgst -sha512 -binary "$archive" | openssl base64 -A)
    [ "$digest" = 'hutraynyn31F+Bifme+Ps9Vq59hKuUCz7H1kDOcBs+2oGguKkWTU50bBWrtz34OUWmIwpBTWDxaRPXrIXkgvmQ==' ]
    mkdir "$stage/playwright"
    tar xzf "$archive" -C "$stage/playwright"
    mv "$stage/playwright" "$playwright"
fi

cp "$script_dir/alice-chromium.init" /etc/init.d/alice-chromium
chmod 755 /etc/init.d/alice-chromium
/etc/init.d/alice-chromium enable
/etc/init.d/alice-chromium start
