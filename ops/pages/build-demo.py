#!/usr/bin/env python3
"""Turn exported console fixtures into the static demo on GitHub Pages.

Export the fixtures first:
  CLAWCTL_INTERFACE_PREVIEW_DIR=DIR go test ./internal/web -run '^TestInterface(Populated)?Preview$' -count=1
Then:
  python3 ops/pages/build-demo.py --fixtures DIR --out site/demo

Each demo page links to the other demo pages. A link to any other console route
goes to the demo index, and forms do not submit. Where an English fixture
(NAME-en.html) exists it is used instead of NAME.html.
"""
import argparse
import html
import pathlib
import re
import sys

# (file, console route, English title, Chinese title, English summary, Chinese summary)
PAGES = [
    ("dashboard", "/", "Dashboard", "儀表板",
     "Fleet health, devices that need attention, and recent changes.",
     "機隊健康狀態、需要處理的裝置與最近的變更。"),
    ("devices", "/machines", "Devices", "裝置",
     "Every enrolled machine with lifecycle, reporting state and filters.",
     "所有已註冊機器的生命週期、回報狀態與篩選。"),
    ("device", "/machines/{id}", "One machine", "單一機器",
     "Check-ins, reported facts, assigned profile and available actions.",
     "check-in、回報資料、指派的 profile 與可用動作。"),
    ("enrollment", "/machines/enrollment", "Enrollment", "註冊",
     "Register a machine and issue a one-time enrollment ticket.",
     "登記機器並發出一次性的註冊票證。"),
    ("deployments", "/deployments", "Deployments", "部署",
     "Ordered rollouts with canary and stable channels.",
     "依序推出，分 canary 與 stable 通道。"),
    ("compliance", "/machines/compliance", "Compliance", "合規性",
     "Policies judged only on facts the Hub measures itself.",
     "只用 Hub 自己量到的事實來判定的原則。"),
]
MACHINE_ID = re.compile(r"^/machines/[0-9a-f]{32}$")
RAW_TEXT = re.compile(r"(<(style|script)\b[^>]*>.*?</\2>)", re.S | re.I)
URL_ATTR = re.compile(r'(\s(?:href|action|formaction|src)=")([^"]*)(")', re.I)
FORM_TAG = re.compile(r"<form\b[^>]*>", re.I)
BODY_TAG = re.compile(r"<body\b[^>]*>", re.I)
HEAD_END = re.compile(r"</head>", re.I)
ID_ATTR = re.compile(r'\sid="([^"]+)"')

BANNER = """<div role="note" style="position:relative;z-index:1000;display:flex;flex-wrap:wrap;gap:8px 16px;align-items:center;padding:8px 16px;background:#eff6fc;border-bottom:1px solid #006fc9;color:#201f1e;font:13px/1.5 -apple-system,BlinkMacSystemFont,'Segoe UI','Noto Sans TC','PingFang TC','Microsoft JhengHei',Arial,sans-serif" lang="en">
<strong>Static preview with sample data.</strong>
<span>Forms do not submit. Links outside the demo open the demo index.</span>
<a href="index.html" style="color:#006fc9">Demo index</a>
<a href="../" style="color:#006fc9">AI-Intune home</a>
</div>"""
INERT_FORMS = (
    "<script>document.addEventListener('submit',function(e){e.preventDefault();});</script>"
)


def route_target(path):
    """Return the demo file for a console path, or None when it is not exported."""
    for name, route, *_ in PAGES:
        if route == path or (route == "/machines/{id}" and MACHINE_ID.match(path)):
            return name + ".html"
    return None


def rewrite_url(url, ids_by_file):
    if not url.startswith("/") or url.startswith("//"):
        return url  # in-page, external, or already relative
    path, _, fragment = url.partition("#")
    path = path.split("?", 1)[0]
    target = route_target(path)
    if target is None:
        return "index.html"
    if fragment and fragment in ids_by_file.get(target, set()):
        return f"{target}#{fragment}"
    return target


def rewrite_page(source, ids_by_file):
    parts = RAW_TEXT.split(source)
    out = []
    # split() with two groups yields: text, whole raw block, tag name, text, ...
    for i in range(0, len(parts), 3):
        text = parts[i]
        text = FORM_TAG.sub(
            lambda m: re.sub(r'\smethod="[^"]*"', ' method="get"', m.group(0), flags=re.I), text)
        text = URL_ATTR.sub(lambda m: m.group(1) + html.escape(
            rewrite_url(html.unescape(m.group(2)), ids_by_file), quote=True) + m.group(3), text)
        out.append(text)
        if i + 1 < len(parts):
            out.append(parts[i + 1])
    page = "".join(out)
    page = HEAD_END.sub('<meta name="robots" content="noindex">\n</head>', page, count=1)
    page = BODY_TAG.sub(lambda m: m.group(0) + "\n" + BANNER, page, count=1)
    return page.replace("</body>", INERT_FORMS + "\n</body>", 1)


def index_page(chosen):
    items = []
    for name, _route, en, zh, en_sum, zh_sum in PAGES:
        lang_note = "English" if chosen[name].endswith("-en.html") else "Traditional Chinese"
        items.append(f"""      <li>
        <a href="{name}.html"><span class="lang-en">{en}</span><span class="lang-zh">{zh}</span></a>
        <p class="lang-en">{en_sum} <small>Screen language: {lang_note}.</small></p>
        <p class="lang-zh">{zh_sum}</p>
      </li>""")
    return f"""<!doctype html>
<html lang="en" data-lang="en">
  <head>
    <meta charset="utf-8">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <meta name="description" content="Static preview of the AI-Intune web console with sample data.">
    <link rel="canonical" href="https://ted-h-com.github.io/AI-Intune/demo/">
    <link rel="icon" href="../favicon.svg" type="image/svg+xml">
    <link rel="stylesheet" href="../styles.css">
    <title>AI-Intune console demo</title>
  </head>
  <body>
    <header class="site-header">
      <div class="header-inner">
        <a class="brand" href="../"><img src="../logo.svg" alt=""><span>AI-Intune</span></a>
        <nav class="site-nav is-static" aria-label="Demo navigation">
          <a href="../#install"><span class="lang-en">Install</span><span class="lang-zh">安裝</span></a>
          <div class="language-switch" aria-label="Language">
            <button type="button" data-language="en" aria-pressed="true">EN</button>
            <button type="button" data-language="zh" aria-pressed="false">繁中</button>
          </div>
        </nav>
      </div>
    </header>
    <main id="main" class="section demo-index">
      <p class="notice" role="note">
        <strong class="lang-en">Static preview with sample data.</strong>
        <strong class="lang-zh">靜態預覽，內容是範例資料。</strong>
        <span class="lang-en">These pages are rendered by the console's own templates from a test database. Forms do not submit.</span>
        <span class="lang-zh">這些頁面由主控台自己的範本，從測試資料庫產生。表單不會送出。</span>
      </p>
      <h1><span class="lang-en">Console demo</span><span class="lang-zh">主控台展示</span></h1>
      <ul class="demo-list">
{chr(10).join(items)}
      </ul>
    </main>
    <script src="../app.js"></script>
  </body>
</html>
"""


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--fixtures", required=True, type=pathlib.Path)
    parser.add_argument("--out", required=True, type=pathlib.Path)
    args = parser.parse_args()

    chosen = {}
    for name, *_ in PAGES:
        for candidate in (f"{name}-en.html", f"{name}.html"):
            if (args.fixtures / candidate).is_file():
                chosen[name] = candidate
                break
        else:
            sys.exit(f"missing fixture {name}.html in {args.fixtures}")

    sources = {name: (args.fixtures / file).read_text(encoding="utf-8") for name, file in chosen.items()}
    ids_by_file = {name + ".html": set(ID_ATTR.findall(src)) for name, src in sources.items()}

    args.out.mkdir(parents=True, exist_ok=True)
    for name, src in sources.items():
        (args.out / f"{name}.html").write_text(rewrite_page(src, ids_by_file), encoding="utf-8")
        print(f"{args.out / (name + '.html')} <- {chosen[name]}")
    (args.out / "index.html").write_text(index_page(chosen), encoding="utf-8")
    print(f"{args.out / 'index.html'}")


if __name__ == "__main__":
    main()
