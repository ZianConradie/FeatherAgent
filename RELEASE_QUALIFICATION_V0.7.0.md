# FeatherAgent v0.7.0 release qualification

## Status

Qualification candidate. Publication, tagging and merging are excluded. Native results and final checksums are recorded after the qualification runs finish.

## Scope

The embedded FeatherBrowser runtime is based on upstream commit `9ec6349e716a1b5a1adfb219870771b936076278`. The seven registered tools are search, extract, fetch, browse, crawl, recall and capabilities. The audit checked their schemas, permission gates, lifecycle and upstream provenance. Wrapper corrections expose supported arguments and bound browse and recall output.

## Packaging and security

The native workflow builds Linux AMD64, Windows AMD64, macOS AMD64 and macOS ARM64 archives without uploading distribution artifacts. It verifies checksums and runs native installation tests. The upgrade test downloads the existing v0.6.0 release, verifies pinned SHA-256 digests, upgrades an isolated installation and checks external configuration after uninstall. All platforms run the published v0.6.0 installer before upgrading. The legacy Linux installer provisions the optional DDGS environment and requires network access. Installation preserves user-owned paths during upgrades, including on copy failure. Uninstall removes the installation directory, so data stored inside it must be backed up.

## Local evidence

Linux AMD64 package build, checksum, installation, upgrade from the published v0.6.0 payload, uninstall and external configuration preservation passed. Linux mode smoke tests cover full, terminal, desktop routing/headless error and headless operation. Frontend checks, tests, production build and npm audit passed. Full Go verification and native CI evidence follow in the final qualification record.

## Remaining limitations

No paid-provider or live-provider validation is claimed. Public search providers may rate-limit requests. Chromium is optional and not bundled; native Windows/macOS interactive browser qualification remains outstanding. Browser controls are application-level. Document parsing lacks process isolation, SQLite quotas are logical, and crawl pause/resume and background jobs are process-local. macOS remains experimental and interactive qualification is outstanding. Windows and macOS archives are unsigned.
