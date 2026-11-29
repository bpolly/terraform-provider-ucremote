# terraform-provider-ucremote

Terraform provider for the [Unfolded Circle](https://www.unfoldedcircle.com/) Remote 3 (and Remote Two), using the remote's local REST Core-API.

It manages the parts of the remote that change most: **activities, macros, physical button mappings and activity pages**. Integrations, entities, docks and backups are out of scope; use the web configurator or a separate tool for those.

> Unofficial; not affiliated with Unfolded Circle. Not yet published to the Terraform Registry. The layout (goreleaser, `terraform-registry-manifest.json`, `docs/`) is ready for that.

## Resources and data sources

| Type | Name | Notes |
| --- | --- | --- |
| resource | `ucremote_activity` | Name, icon, description, entity membership (set), `prevent_sleep`, `ready_check`, `touch_slider`, on/off sequences |
| resource | `ucremote_macro` | Name, icon, description, entity membership (set), sequence |
| resource | `ucremote_activity_button` | One physical button of an activity (short and long press) |
| resource | `ucremote_activity_page` | One activity UI page with its grid items |
| data | `ucremote_version` | Model and firmware versions |
| data | `ucremote_integrations` | Integration instances and connection state |
| data | `ucremote_entities` | Entities (filter by type, integration or name), with supported commands and source lists |
| data | `ucremote_entity` | One entity, with supported commands and source list |

All resources support `terraform import` and `import {}` blocks. See [`docs/`](docs/) for every attribute.

## Quick start

```hcl
terraform {
  required_providers {
    ucremote = { source = "bpolly/ucremote" }
  }
}

provider "ucremote" {
  # host    = "http://192.0.2.10"   # or UC_HOST
  # api_key = "..."                 # or UC_API_KEY
}
```

Create an API key with the Core-API (`POST /api/auth/api_keys`) or your existing tooling, and pass it through `UC_API_KEY`.

### Adopting an existing remote

`ucremote-export` reads the remote (GET requests only; its client refuses writes) and writes `gen_*.tf` files plus `import {}` blocks for every activity, macro, mapped button and page:

```sh
go install github.com/bpolly/terraform-provider-ucremote/cmd/ucremote-export@latest
UC_HOST=http://192.0.2.10 UC_API_KEY=... ucremote-export -out .
terraform plan   # expect: N to import, 0 to add, 0 to change, 0 to destroy
```

Entity IDs are written as a `local.entities` map with a `check` block that warns when an entity no longer exists (for example after a driver update re-keys it). Macros used by activities are referenced by resource address.

### Read-only mode

`read_only = true` (or `UC_READ_ONLY=true`) makes the HTTP client refuse every POST/PUT/PATCH/DELETE. `plan`, `import` and refresh still work. This is useful while adopting a remote, before the first apply.

## Behaviour notes

These follow from how the remote's Core behaves:

- **Membership is a set.** Core canonicalises the order of `entity_ids`, so `entity_ids` is a set and reordering never produces a diff.
- **Sequences are compared exactly**, step by step and index by index, including delays and parameters. Reordering steps is always a change. Nothing is projected away.
- **Read-only fields are stripped** before every activity/macro PATCH (`included_entities`, `editable`, `activity_group`, `button_mapping`, `user_interface`). Options this provider does not model (for example `error_policy` or `voice_assistant`) are read from the remote and sent back unchanged.
- **Commands are validated at plan time** against the commands each entity advertises, and parameters against `/cfg/entity/commands` (ranges, enums, regexes, selection lists). Two exceptions:
  - When an entity publishes no `source_list` (some AVR drivers accept free text), any non-empty `source` is accepted.
  - Commands on entities that are being added to the activity in the same apply never fail the plan. They are checked against metadata from other activities when available, or left for the remote to validate during apply. One apply is enough; no second pass is needed.
  - Commands already stored on the remote are not re-validated, because drivers sometimes accept values outside their advertised lists.
- **Buttons and pages serialise per activity.** They write the same activity document, so writes to one activity are serialised with a per-activity lock. Each resource only reads and writes its own button or page.
- `ucremote_activity_button` owns both presses of its button: a press that is not configured is cleared on apply. Destroying the resource unmaps the button.
- New pages are appended; page order is not managed.
- **Errors.** An unreachable remote produces an error that names the likely cause: the remote is asleep, or on macOS the process running Terraform lacks Local Network permission. Write errors say that the outcome is unknown. Firmware is recorded at plan time. If the remote auto-updated before apply, the apply stops and asks for a new plan.
- Command `params` are a JSON string (use `jsonencode`). Numbers round-trip exactly, so `50` stays `50`. `params = {}` from the remote is treated as no params.

## Development

```sh
make build vet test           # unit tests, no remote needed
make sim-up                   # UC Core Simulator in Docker (unfoldedcircle/core-simulator)
make testacc                  # acceptance tests against the simulator
make docs                     # regenerate docs/ with tfplugindocs
make generate                 # regenerate internal/coreapi from api/core-api.json
```

The acceptance tests refuse to run unless the target reports itself as the UC Core Simulator, so a real remote in `UC_HOST` is never touched.

The Go client in `internal/coreapi` is generated with [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) from the upstream [Core-API OpenAPI spec](https://github.com/unfoldedcircle/core-api) (`api/core-api.json`, CC BY-SA 4.0, see `api/README.md`). `internal/client` is the thin hand-written wrapper: auth, pagination, errors, read-only guard and locks.

Using a local build with Terraform:

```hcl
# ~/.terraformrc or a file referenced by TF_CLI_CONFIG_FILE
provider_installation {
  dev_overrides { "bpolly/ucremote" = "/path/to/bin" }
  direct {}
}
```

## License

MPL-2.0. The bundled OpenAPI specification is CC BY-SA 4.0 (Unfolded Circle and contributors).
