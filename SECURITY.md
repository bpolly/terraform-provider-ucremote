# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[security advisories](https://github.com/bpolly/terraform-provider-ucremote/security/advisories/new)
rather than in a public issue. Include the provider version, the remote's
firmware version (`ucremote_version` data source) and steps to reproduce.

Only the latest release receives fixes.

## Scope and known limitations

- The remote's Core-API is plain HTTP on the local network. The API key
  (`UC_API_KEY`) is sent as a Bearer token without transport encryption; this
  is a property of the device, not the provider. HTTPS hosts are supported if
  you put a TLS proxy in front of the remote.
- The provider never follows redirects, so the Authorization header is only
  sent to the configured host.
- `api_key` is marked sensitive and is not written to state or logs.
- `read_only = true` refuses writes below the generated API client, so no code
  path can bypass it. `ucremote-export` always runs read-only.

Vulnerabilities in the remote firmware itself should go to
[Unfolded Circle](https://github.com/unfoldedcircle/feature-and-bug-tracker).
