# Security Policy

## Reporting a Vulnerability
Please report suspected security vulnerabilities privately via [GitHub Security Advisories](https://github.com/averzicco/ha-usbkiosk/security/advisories/new) rather than opening a public issue.

## Verifying Published Container Images
All published `ghcr.io/averzicco/ha-usbkiosk-{amd64,aarch64}` images are signed keyless via Sigstore Cosign and include GitHub SLSA Build Provenance attestations and SPDX SBOMs:

```bash
# Verify GitHub SLSA Build Provenance
gh attestation verify oci://ghcr.io/averzicco/ha-usbkiosk-aarch64:latest --owner averzicco

# Verify Sigstore Cosign signature
cosign verify \
  --certificate-identity-regexp '^https://github\.com/averzicco/ha-usbkiosk/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/averzicco/ha-usbkiosk-aarch64:latest
```
