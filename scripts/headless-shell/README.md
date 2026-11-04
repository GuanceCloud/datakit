# Official Chrome Headless Shell

DataKit defaults to Lightpanda. The optional `chrome` engine uses the unmodified
official Chrome for Testing Headless Shell. No Chromium source build or custom
browser patch is part of this runtime or its release process.

The regular Ubuntu 24.04 DataKit image bundles both engines and defaults to
Lightpanda.
See the [browser deployment guide](../../internal/export/doc/en/inputs/dialtesting_browser.md)
for host dependencies, container sandbox requirements, and engine selection.

## Browser artifact

The installer downloads the official Linux amd64 or arm64 archive and verifies
its pinned SHA-256. The version and hashes live in
[`dialtesting-browsers.env`](../../dockerfiles/dialtesting-browsers.env).
The Microsoft Playwright download mirror supplies the same archive when the
primary download fails; the same checksum is required for either source.

## Runtime flags

`launch-low-memory.sh` runs that official binary with these additional flags:

- Disable `SpareRendererForSitePerProcess`.
- Disable `PartitionAllocLargeThreadCacheSize`.
- Set `--num-raster-threads=1`.

The wrapper merges the caller's disabled-feature list. It retains JIT, Wasm,
sandbox, site isolation, and CDP screenshots. It does not change browser source
or enforce a fixed memory limit.

In the DK image, `/usr/local/bin/chrome-headless-shell` selects the wrapper.
`/usr/local/bin/chrome-headless-shell-standard` selects the same official binary
without this flag profile. `DATAKIT_HEADLESS_SHELL_BINARY` can set the wrapper's
binary path; the default is `/opt/chrome-headless-shell/chrome-headless-shell`.
