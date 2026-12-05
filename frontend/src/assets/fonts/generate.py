# After updating the text below, run: uv run --with fonttools --with brotli <this file>
"""Generate the small, self-hosted font faces for the fixed first-screen titles."""

from pathlib import Path
from tempfile import TemporaryDirectory

from fontTools import subset
from fontTools.merge import Merger
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

OUTPUT = Path(__file__).resolve().parent
PACKAGES = OUTPUT.parents[2] / "node_modules"
LATIN = "MagicPodcastDiscovery"
CJK = "最近更新精选报告我的播客"


def keep_characters(font: TTFont, text: str) -> None:
    options = subset.Options()
    options.name_IDs = ["*"]
    font.recalcTimestamp = False
    crop = subset.Subsetter(options)
    crop.populate(text=text)
    crop.subset(font)


def save_face(font: TTFont, title: str, filename: str) -> None:
    names = font["name"]
    preserved_name_ids = {0, 7, 8, 9, 11, 12, 13, 14}
    names.names = [record for record in names.names if record.nameID in preserved_name_ids]
    for name_id, value in (
        (1, title),
        (2, "Regular"),
        (3, title),
        (4, title),
        (6, title.replace(" ", "")),
    ):
        names.setName(value, name_id, 3, 1, 0x409)
    font.recalcTimestamp = False
    font.flavor = "woff2"
    font.save(OUTPUT / filename)


def generate_latin() -> None:
    sources = PACKAGES / "@fontsource-variable/newsreader/files"
    source = sources / "newsreader-latin-wght-normal.woff2"
    with TTFont(source) as font:
        instance = instantiateVariableFont(font, {"wght": 650}, updateFontNames=False)
        keep_characters(instance, LATIN)
        assert set(instance.getBestCmap()) == set(map(ord, LATIN))
        save_face(instance, "MagicPodcast Display", "fixed-latin.woff2")


def generate_cjk() -> None:
    sources = PACKAGES / "lxgw-wenkai-screen-webfont/files"
    shards = sorted(
        sources.glob("lxgwwenkaigbscreen-subset-*.woff2"),
        key=lambda path: int(path.stem.rsplit("-", 1)[1]),
    )
    pending = set(CJK)
    with TemporaryDirectory() as directory:
        parts = []
        source_dates = []
        for source in shards:
            with TTFont(source) as font:
                cmap = font.getBestCmap()
                text = "".join(char for char in CJK if char in pending and ord(char) in cmap)
                if not text:
                    continue
                keep_characters(font, text)
                part = Path(directory) / f"{source.stem}.ttf"
                font.flavor = None
                font.save(part)
                parts.append(str(part))
                source_dates.append((font["head"].created, font["head"].modified))
                pending.difference_update(text)
                if not pending:
                    break
        assert not pending, f"Missing WenKai glyphs: {''.join(sorted(pending))}"
        options = Merger().options
        options.drop_tables = ["vhea", "vmtx"]
        font = Merger(options).merge(parts)
        font["head"].created = min(created for created, _ in source_dates)
        font["head"].modified = max(modified for _, modified in source_dates)
        assert set(font.getBestCmap()) == set(map(ord, CJK))
        save_face(font, "MagicPodcast Han Display", "fixed-cjk.woff2")


if __name__ == "__main__":
    generate_latin()
    generate_cjk()
