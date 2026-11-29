#!/usr/bin/env python3
"""Move regex-valued "format" keys to "pattern" so oapi-codegen can format them."""
import json
import sys

def walk(x):
    if isinstance(x, dict):
        f = x.get("format")
        if isinstance(f, str) and f.startswith("^"):
            x.setdefault("pattern", f)
            del x["format"]
        for v in x.values():
            walk(v)
    elif isinstance(x, list):
        for v in x:
            walk(v)

spec = json.load(open(sys.argv[1]))
walk(spec)
json.dump(spec, sys.stdout)
