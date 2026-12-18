#!/usr/bin/env python3
"""Export the Pages documentation as separate GitHub Wiki Markdown files."""

import argparse
from pathlib import Path
import re


ROOT = Path(__file__).resolve().parents[1] / "docs" / "wiki"
WIKI_URL = "https://github.com/asensionacher/modrack/wiki/"
PAGES = ("getting-started", "access", "modules", "providers", "remote-state", "architecture")
SITE_LINK = re.compile(r"\{\{\s*'/wiki/([^']*)'\s*\|\s*relative_url\s*\}\}")


def wiki_link(match):
    path, separator, fragment = match.group(1).partition("#")
    page = path.strip("/") or "Home"
    return WIKI_URL + page + (separator + fragment if separator else "")


def export(source, destination):
    content = source.read_text(encoding="utf-8")
    if not content.startswith("---\n"):
        raise ValueError(f"{source} is missing front matter")
    _, _, body = content.split("---\n", 2)
    destination.write_text(SITE_LINK.sub(wiki_link, body).lstrip(), encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("wiki_directory", type=Path, help="Existing GitHub Wiki checkout")
    args = parser.parse_args()
    if not args.wiki_directory.is_dir():
        parser.error("wiki_directory must be an existing directory")
    export(ROOT / "README.md", args.wiki_directory / "Home.md")
    for page in PAGES:
        export(ROOT / f"{page}.md", args.wiki_directory / f"{page}.md")
    (args.wiki_directory / "_Sidebar.md").write_text(
        (ROOT / "_Sidebar.md").read_text(encoding="utf-8"), encoding="utf-8"
    )


if __name__ == "__main__":
    main()
