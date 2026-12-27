"""Raspberry Pi Imager's OS list, for squirrel's image (task 0009).

  image-entry.py base OS_LIST_JSON
      Prints the newest Raspberry Pi OS Lite (64-bit) entry from Imager's own list: the image squirrel's is built on.

  image-entry.py facts NAME VERSION BASE_NAME BASE_DATE EXTRACT_SIZE EXTRACT_SHA DOWNLOAD_SIZE DOWNLOAD_SHA < BASE_ENTRY
      Prints image.json: what the release and Imager's repository list need to know about a built image.

  image-entry.py list IMAGE_JSON DOWNLOAD_URL
      Prints an Imager repository list (os_list) offering the image, for squirrel's Pages site. It keeps the base's
      init_format, so Imager offers its customisation (user, SSH key, Wi-Fi) exactly as it does for the stock image.
"""

import json
import sys


def base(path):
    with open(path) as f:
        data = json.load(f)
    found = []

    def walk(items):
        for item in items:
            if "subitems" in item:
                walk(item["subitems"])
            elif item.get("name") == "Raspberry Pi OS Lite (64-bit)" and item.get("url", "").endswith(".img.xz"):
                found.append(item)

    walk(data.get("os_list", []))
    if not found:
        sys.exit("no Raspberry Pi OS Lite (64-bit) entry")
    newest = max(found, key=lambda i: i.get("release_date", ""))
    for key in ("url", "extract_sha256", "release_date"):
        if not newest.get(key):
            sys.exit(f"the entry has no {key}")
    print(json.dumps(newest))


def facts(name, version, base_name, base_date, extract_size, extract_sha, download_size, download_sha):
    entry = json.load(sys.stdin)
    print(json.dumps({
        "name": name,
        "file": name + ".img.xz",
        "squirrel_version": version,
        "base": base_name,
        "base_release_date": base_date,
        "init_format": entry.get("init_format", ""),
        "devices": entry.get("devices", ["pi5-64bit", "pi4-64bit", "pi3-64bit"]),
        "extract_size": int(extract_size),
        "extract_sha256": extract_sha,
        "image_download_size": int(download_size),
        "image_download_sha256": download_sha,
    }, indent=2))


def os_list(path, url):
    with open(path) as f:
        img = json.load(f)
    entry = {
        "name": "Squirrel (Raspberry Pi OS Lite, 64-bit)",
        "description": "Your own sync hub and backup target: Raspberry Pi OS Lite with squirrel "
                       f"{img['squirrel_version']} installed (base {img['base_release_date']}).",
        "url": url,
        "extract_size": img["extract_size"],
        "extract_sha256": img["extract_sha256"],
        "image_download_size": img["image_download_size"],
        "image_download_sha256": img["image_download_sha256"],
        "release_date": img["base_release_date"],
        "devices": img["devices"],
        "website": "https://github.com/wymp/squirrel",
    }
    if img.get("init_format"):
        entry["init_format"] = img["init_format"]
    print(json.dumps({"os_list": [entry]}, indent=2))


if __name__ == "__main__":
    cmd, args = sys.argv[1], sys.argv[2:]
    {"base": base, "facts": facts, "list": os_list}[cmd](*args)
