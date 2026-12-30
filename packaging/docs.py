"""Keep links to source files usable outside the repository."""

import re
from pathlib import Path

root = Path(__file__).resolve().parent.parent


def on_page_markdown(markdown, page, config, **kwargs):
    docs = Path(config.docs_dir)
    source = Path(page.file.abs_src_path)

    def source_link(match):
        path = (source.parent / match[1]).resolve()
        if path.is_relative_to(docs):
            return match[0]
        if not path.is_file():
            raise FileNotFoundError(path)
        return f"]({config.repo_url}/blob/main/{path.relative_to(root).as_posix()})"

    return re.sub(r"\]\((\.\./[^ )#]+)\)", source_link, markdown)

def on_pre_build(config):
    for name in ("README.md", "CONTRIBUTING.md", "SECURITY.md"):
        for target in re.findall(r"\]\(([^ )]+)\)", (root / name).read_text()):
            if "://" in target:
                continue
            file, _, anchor = target.partition("#")
            path = root / (file or name)
            if not path.is_file():
                raise FileNotFoundError(f"{name} links to {target}")
            if anchor:
                headings = re.findall(r"^#+ (.+)$", path.read_text(), re.MULTILINE)
                if not any(re.sub(r"[^\w -]", "", h.lower()).strip().replace(" ", "-") == anchor for h in headings):
                    raise ValueError(f"{name} links to missing heading {target}")
