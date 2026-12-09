---
title: From a release
description: "Run a released build: the binary and images, with nothing to compile."
weight: 2
---

A release carries the built binary and the two images, so this replaces step 1. You need Docker running, `curl` and Claude Code. Run this in a new terminal:

```bash
v=$(curl -fsSLo /dev/null -w '%{url_effective}' https://github.com/enes-alatas/rulo/releases/latest); v=${v##*/}
p=$(uname -s | tr A-Z a-z)_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')   # this machine's: linux_amd64, linux_arm64, darwin_arm64 or darwin_amd64
mkdir -p ~/rulo/bin && cd ~/rulo
base=https://github.com/enes-alatas/rulo/releases/download/$v
curl -fsSLO "$base/rulo_${v}_${p}.tar.gz" -O "$base/SHA256SUMS"
grep " rulo_${v}_${p}.tar.gz\$" SHA256SUMS | $(command -v shasum >/dev/null && echo shasum -a 256 || echo sha256sum) -c   # the file is the release's
tar -xzf "rulo_${v}_${p}.tar.gz" && install -m 755 "rulo_${v}_${p}"/rulo* bin/
./bin/rulo images                            # read it: two pulls by digest, two tags
./bin/rulo images | sh
```

For the release's own README, open the address this prints: `echo "https://github.com/enes-alatas/rulo/blob/$v/README.md"`.
Then go on from [step 2](../quick-start/) of the quick start with `./bin/rulo`. If you have `gh`, you can also check that the release workflow built the file:
`gh attestation verify "rulo_${v}_${p}.tar.gz" --repo enes-alatas/rulo`.
v0.10.0 and older were signed as `enes-alatas/spool`: name that instead. To upgrade later, see [Upgrade](../../run-a-hub/upgrade/).
