#!/usr/bin/env python3
"""
Definition:
  Fail when repository files contain local machine path literals that can leak
  workstation-specific information into the public repo.

Parameters:
  Positional paths   Files to scan. Usually provided by pre-commit.
  -h, --help         Show usage.

Outputs:
  - stdout: offending file:line entries plus the matched snippet
  - exit code 0: no forbidden local paths found
  - exit code 1: at least one forbidden local path found

Examples:
  python3 scripts/check_no_local_paths.py README.md
  python3 scripts/check_no_local_paths.py docs/*.md specs/**/*.go
"""

from __future__ import annotations

import argparse
import pathlib
import re
import sys
from typing import Iterable


FORBIDDEN_PATTERNS = [
    re.compile(r"/data/code/[^\s\"')]+"),
    re.compile(r"/root/[^\s\"')]+"),
    re.compile(r"/home/[^/\s]+/[^\s\"')]+"),
    re.compile(r"/Users/[^/\s]+/[^\s\"')]+"),
    re.compile(r"[A-Za-z]:\\Users\\[^\\\s]+\\[^\s\"')]+"),
]


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        description="Reject local machine path literals before commit."
    )
    parser.add_argument("paths", nargs="*", help="Files to scan")
    return parser.parse_args()


def iter_lines(path: pathlib.Path) -> Iterable[tuple[int, str]]:
    try:
        text = path.read_text(encoding="utf-8")
    except UnicodeDecodeError:
        return []
    return enumerate(text.splitlines(), start=1)


def main() -> int:
    args = parse_args()
    if not args.paths:
      return 0

    failures: list[str] = []
    for raw_path in args.paths:
        path = pathlib.Path(raw_path)
        if not path.is_file():
            continue
        for line_no, line in iter_lines(path):
            for pattern in FORBIDDEN_PATTERNS:
                match = pattern.search(line)
                if not match:
                    continue
                failures.append(f"{path}:{line_no}: forbidden local path: {match.group(0)}")

    if failures:
        print("Found forbidden local machine paths:")
        for failure in failures:
            print(failure)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
