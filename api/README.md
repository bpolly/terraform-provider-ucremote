# Upstream specification

`core-api.json` is a YAML-to-JSON conversion (no semantic changes) of
https://github.com/unfoldedcircle/core-api/blob/04b0d08ccc59f3f146aa9ad031d0c87a0502fce7/core-api/rest/UCR-core-openapi.yaml

Copyright Unfolded Circle and contributors. Specification licensed CC-BY-SA-4.0:
https://creativecommons.org/licenses/by-sa/4.0/

Specification version: 0.46.0. This is not the same version identifier as the device's public `api` field. Generated wire types are derived from this specification. Hardware compatibility must be checked separately.

To update: `make update-spec` (latest spec commit) or `make update-spec REF=<sha>`. It fetches the YAML, converts it, updates the pinned commit and version above, and runs `make generate` and `make docs`.
