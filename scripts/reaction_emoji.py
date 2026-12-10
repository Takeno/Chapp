"""Regenerate the bundled reaction data from an official Unicode emoji-test.txt.

    curl -fsSL https://www.unicode.org/Public/18.0.0/emoji/emoji-test.txt -o /tmp/emoji-test.txt
    python3 scripts/reaction_emoji.py /tmp/emoji-test.txt
"""
from pathlib import Path
import sys

groups = {}
for line in Path(sys.argv[1]).read_text(encoding="utf8").splitlines():
    if not line or line.startswith("#"):
        continue
    codes, status = line.split("#", 1)[0].split(";")
    if status.strip() == "component":
        continue
    glyph = "".join(chr(int(c, 16)) for c in codes.split())
    key = glyph.replace("\ufe0f", "")
    if status.strip() == "fully-qualified":
        assert key not in groups
        groups[key] = [glyph]
    else:
        groups[key].append(glyph)

target = Path(__file__).resolve().parents[1] / "engine/core/internal/emoji/sequences.txt"
target.write_text("".join(" ".join(row) + "\n" for row in groups.values()), encoding="utf8")
