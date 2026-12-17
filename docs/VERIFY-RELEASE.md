# Verifying a Mycelium Release Artifact

Before installing a Mycelium binary on a tactical tactical asset, verify
its provenance. This page is the field-card for the verify gesture.

## What you need

- The release artifact you are about to install (e.g. `mycelium-node-linux-amd64`).
- The matching cosign signature (`.sig`) and certificate (`.pem`).
- The matching SHA-256 checksum file (`.sha256`).
- `cosign` v2.4 or newer (or the bundled `verify-release.sh` script).

If any of those four files is missing, **do not install**. Reject the
bundle and report up.

## Step 1 — Checksum

```bash
sha256sum -c mycelium-node-linux-amd64.sha256
```

Expected output: `mycelium-node-linux-amd64: OK`. If the file is
modified or truncated, this fails.

## Step 2 — Signature

```bash
cosign verify-blob \
  --certificate=mycelium-node-linux-amd64.pem \
  --signature=mycelium-node-linux-amd64.sig \
  --certificate-identity-regexp='.*@thornveil\.ai|github\.com/jeranaias/mycelium' \
  --certificate-oidc-issuer-regexp='.*' \
  mycelium-node-linux-amd64
```

Expected output: `Verified OK`. If verification fails, the binary was
re-signed by someone other than the Thornveil release pipeline. **Do
not install.**

## Step 3 — SBOM (optional, for compliance attestation)

```bash
# Inspect the dependency manifest:
jq '.components | length' mycelium-node-linux-amd64.cdx.json
```

The SBOM lists every Go module compiled into the binary. The compliance
pack (`docs/COMPLIANCE-NIST-800-53.md`) maps each component to its
license + CVE posture.

## Step 4 — Install

Follow `docs/INSTALL.md` for the platform-specific install path.

## When verification fails

Treat any verification failure as a supply-chain compromise indicator:

1. Do NOT install the artifact.
2. Quarantine the bundle (don't delete; preserve for forensics).
3. Notify the team admin / S6.
4. Pull a fresh release from the authoritative source (operator runbook
   has the canonical URL).

## Air-gapped sites

For sites without internet access, cosign keyless verification requires
a one-time fetch of the Sigstore root keys. Bundled with each tactical
release tarball is `sigstore-roots.tar.gz`; extract to
`$HOME/.sigstore/root/` before running the verify command.
