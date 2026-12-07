# Orchard security policy

## Report a vulnerability privately

Open a private report in the repository's Security tab. If the reporting form is unavailable, contact an Orchard maintainer privately. [Report a vulnerability](https://github.com/odvcencio/orchard-internal/security/advisories/new)

Include the affected Orchard revision, the component, the impact, and the minimum steps needed to reproduce the issue on a repository you control. Redact credentials, private source, and personal data. Coordinate public disclosure with the maintainers so operators have time to apply a fix.

## Supported stack

Report issues against the current Orchard release or maintained main branch. Include the exact dependency revisions from `go.mod` and `frontend/package-lock.json` when relevant. The Next-Gen stack targets Graft v0.11+, gotreesitter RC3, Canopy v0.19.0, and TurboQuant v0.3.0.

## Security invariants

- Graft HTTP operations follow the target repository's access policy. Ref and object reads and sidecar downloads require read access. Pushes, ref updates, and sidecar uploads require write access.
- Keep validation workloads on the isolated, CPU- and memory-capped stack with its own repository data volume. Use test repositories and credentials scoped to that environment. [Isolated validation](README.md#isolated-validation-container-sandbox-memory-capped)
- Sidecar routes use visible `.gtqv` basenames within the repository's `objects/pack/` directory. Path separators, traversal names, and symbolic links at sidecar paths are rejected.
- GTQV uploads are capped at 64 MiB. Graft validates checksums, format bounds, and vector records before an upload is published atomically. Orchard verifies stored payloads before serving them.
