#!/bin/sh
set -eu

. /tmp/dialtesting-browsers.env
case "$TARGETARCH" in
  amd64)
    lightpanda_arch=x86_64
    lightpanda_sha256=$LIGHTPANDA_SHA256_AMD64
    chrome_platform=linux64
    chrome_sha256=$CHROME_HEADLESS_SHELL_SHA256_AMD64
    ;;
  arm64)
    lightpanda_arch=aarch64
    lightpanda_sha256=$LIGHTPANDA_SHA256_ARM64
    chrome_platform=linux-arm64
    chrome_sha256=$CHROME_HEADLESS_SHELL_SHA256_ARM64
    ;;
  *) echo "Unsupported browser architecture: $TARGETARCH" >&2; exit 1 ;;
esac

if [ -n "${CC_HTTP_PROXY:-}" ]; then
  export http_proxy="$CC_HTTP_PROXY" https_proxy="$CC_HTTP_PROXY"
fi
mkdir -p /opt/lightpanda /opt/chrome-headless-shell
curl -fL --retry 3 --connect-timeout 10 --max-time 180 \
  "https://github.com/$LIGHTPANDA_RELEASE_REPOSITORY/releases/download/$LIGHTPANDA_VERSION/lightpanda-$lightpanda_arch-linux" \
  -o /opt/lightpanda/lightpanda
echo "$lightpanda_sha256  /opt/lightpanda/lightpanda" | sha256sum -c -
chmod 0755 /opt/lightpanda/lightpanda

# Both endpoints distribute the same Chrome for Testing archive. A slow or
# unavailable Google Storage route can use Microsoft's Playwright mirror.
chrome_path="$CHROME_HEADLESS_SHELL_VERSION/$chrome_platform/chrome-headless-shell-$chrome_platform.zip"
if ! curl -fL --retry 2 --connect-timeout 10 --max-time 180 --speed-limit 65536 --speed-time 20 \
    "https://storage.googleapis.com/chrome-for-testing-public/$chrome_path" -o /tmp/chrome.zip; then
  curl -fL --retry 3 --connect-timeout 10 --max-time 180 \
    "https://cdn.playwright.dev/builds/cft/$chrome_path" -o /tmp/chrome.zip
fi
echo "$chrome_sha256  /tmp/chrome.zip" | sha256sum -c -
unzip -q /tmp/chrome.zip -d /tmp/chrome
cp -a "/tmp/chrome/chrome-headless-shell-$chrome_platform/." /opt/chrome-headless-shell/
chmod 0755 /opt/chrome-headless-shell/chrome-headless-shell
cp /tmp/dialtesting-browsers.env /opt/browser-versions.env
rm -rf /tmp/chrome /tmp/chrome.zip
