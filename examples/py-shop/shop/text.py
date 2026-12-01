"""String helpers."""

from pathlib import Path

STOPWORDS = set(Path(__file__).with_name("stopwords.txt").read_text().split())


def slugify(s):
    """Turn a title into a URL slug, dropping the stop words."""
    return "-".join(w for w in s.strip().lower().split() if w not in STOPWORDS)
