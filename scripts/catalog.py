#!/usr/bin/env python3
"""Write catalog.json, the plugin repository index Silo reads.

Usage: scripts/catalog.py MANIFEST SHA256SUMS VERSION > catalog.json

Add the repository in Silo under Settings > Plugins with the raw address of
catalog.json on main. The release workflow rewrites it after each release.
"""
import json
import sys

REPO = "https://github.com/jonatronnn/silo-extra-ratings"

# Silo decodes the catalog with Go's encoding/json, which reads protobuf enums
# as numbers only, while manifest.json (read with protojson) spells them out.
CONTROLS = ["UNSPECIFIED", "TEXT", "TEXTAREA", "PASSWORD", "NUMBER", "SWITCH", "SELECT", "MULTI_SELECT"]


def numeric_enums(value):
    if isinstance(value, dict):
        for key, item in value.items():
            if key == "control" and isinstance(item, str):
                value[key] = CONTROLS.index(item.removeprefix("ADMIN_FORM_CONTROL_"))
            else:
                numeric_enums(item)
    elif isinstance(value, list):
        for item in value:
            numeric_enums(item)


def main(manifest_path, sums_path, version):
    manifest = json.load(open(manifest_path))
    if manifest.get("version") != version:
        sys.exit(f"manifest.json is version {manifest.get('version')}, not {version}")
    manifest.pop("checksum", None)  # Silo works it out from the binary
    numeric_enums(manifest)
    sums = {}
    for line in open(sums_path):
        digest, name = line.split()
        sums[name.lstrip("*")] = digest
    tag = "v" + version
    binaries = {}
    for platform in manifest["supported_platforms"]:
        key = f"{platform['os']}/{platform['arch']}"
        name = f"silo-extra-ratings-{platform['os']}-{platform['arch']}"
        if name not in sums:
            sys.exit(f"SHA256SUMS has no {name}")
        binaries[key] = {"url": f"{REPO}/releases/download/{tag}/{name}", "checksum": sums[name]}
    entry = {"manifest": manifest, "repo_url": REPO, "tag": tag, "binaries": binaries}
    json.dump({"plugins": [entry]}, sys.stdout, indent=2)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main(*sys.argv[1:4])
