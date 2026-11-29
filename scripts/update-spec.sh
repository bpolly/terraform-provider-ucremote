#!/bin/sh
# Re-vendor the UC Core-API specification and regenerate the client types.
#
#   scripts/update-spec.sh [<core-api commit>]
#
# Default: the latest commit on unfoldedcircle/core-api main that touched the REST spec.
# Steps: fetch core-api/rest/UCR-core-openapi.yaml at that commit, convert YAML to JSON
# (no semantic changes; compact, like the committed file), update the pinned commit and
# version in api/README.md, then `make generate` and `make docs`.
# Prints one line: `spec <old version> @ <old sha> -> <new version> @ <new sha>`.
# Needs: curl, ruby (YAML), python3, go; terraform for `make docs`.
set -eu
cd "$(dirname "$0")/.."

SPEC_PATH=core-api/rest/UCR-core-openapi.yaml
ref=${1:-}
if [ -z "$ref" ]; then
  ref=$(curl -fsSL "https://api.github.com/repos/unfoldedcircle/core-api/commits?path=$SPEC_PATH&per_page=1" |
    python3 -c 'import json,sys; print(json.load(sys.stdin)[0]["sha"])')
fi
case $ref in
  *[!0-9a-f]* | "") echo "update-spec: ref must be a full commit SHA, got '$ref'" >&2; exit 2 ;;
esac
[ ${#ref} -eq 40 ] || { echo "update-spec: ref must be a full 40-character SHA" >&2; exit 2; }

old_sha=$(sed -n 's#.*core-api/blob/\([0-9a-f]\{40\}\)/.*#\1#p' api/README.md | head -1)
old_ver=$(python3 -c 'import json; print(json.load(open("api/core-api.json"))["info"]["version"])')

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://raw.githubusercontent.com/unfoldedcircle/core-api/$ref/$SPEC_PATH" -o "$tmp/spec.yaml"
ruby -rdate -ryaml -rjson -e \
  'puts JSON.generate(YAML.safe_load(File.read(ARGV[0]), permitted_classes: [Date, Time], aliases: true))' \
  "$tmp/spec.yaml" >"$tmp/spec.json"
# Same layout as the committed file (Python's default separators, key order preserved).
python3 -c 'import json,sys; json.dump(json.load(open(sys.argv[1])), sys.stdout)' "$tmp/spec.json" >api/core-api.json
new_ver=$(python3 -c 'import json; print(json.load(open("api/core-api.json"))["info"]["version"])')

python3 - "$old_sha" "$ref" "$old_ver" "$new_ver" <<'EOF'
import sys
old_sha, new_sha, old_ver, new_ver = sys.argv[1:]
p = "api/README.md"
s = open(p).read()
if old_sha:
    s = s.replace(old_sha, new_sha)
s = s.replace(f"Specification version: {old_ver}.", f"Specification version: {new_ver}.")
open(p, "w").write(s)
EOF

make generate >/dev/null
make docs >/dev/null
echo "spec $old_ver @ ${old_sha:-unknown} -> $new_ver @ $ref"
