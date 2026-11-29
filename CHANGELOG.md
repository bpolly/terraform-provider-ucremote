# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-11-29

First public release.

### Added

- Resources: `ucremote_activity`, `ucremote_macro`, `ucremote_activity_button`, `ucremote_activity_page`, all importable.
- Data sources: `ucremote_version`, `ucremote_integrations`, `ucremote_entities`, `ucremote_entity`.
- Plan-time validation of commands and parameters against the remote's advertised command metadata.
- `read_only` provider mode (`UC_READ_ONLY`) that refuses all writes at the HTTP layer.
- `ucremote-export`: generates configuration and `import {}` blocks from a live remote (read-only).

### Security

- An unparseable `UC_READ_ONLY` value (for example `yes`) is now an error instead of silently allowing writes; an unknown `read_only` value is treated as `true`.
- `ucremote-export` validates every generated file as HCL and slugs button names, so names returned by the remote cannot inject configuration.
- Dependencies updated to clear reachable advisories in `golang.org/x/net`, `golang.org/x/text` and `google.golang.org/grpc`.

### Fixed

- `ucremote_activity_page` updates no longer reset the `show_name` / `show_label` / `show_unit` flags of select and sensor items.
- `params` that are valid JSON but not an object (`"null"`, `"[1]"`) are rejected at plan time instead of failing during apply.
- Setting only one of `grid_width` / `grid_height` is rejected at plan time.
- `ucremote-export` no longer produces duplicate or invalid resource names (for example "TV", "TV", "TV 2", macros starting with a digit, or page names that collide across activities), and checks for existing files before writing any.
- A transient failure while loading command metadata is no longer cached for the rest of the run.
- A firmware update between `plan` and `apply` now reliably stops the apply. The remote's firmware is recorded in a new computed `firmware` attribute; the previous check compared against a value Terraform re-planned moments before the write.
- Removing `icon` or `description` (activities, macros) or `name` (pages) from configuration now clears it on the remote instead of keeping the old value. Removing `prevent_sleep` / `ready_check` resets them to `false` / `true`. Empty values (`icon = ""`, `description = {}`) are rejected; omit the attribute instead.

[Unreleased]: https://github.com/bpolly/terraform-provider-ucremote/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/bpolly/terraform-provider-ucremote/releases/tag/v0.1.0
