#!/usr/bin/env python3
"""Draw the 1200x630 social card for the GitHub Pages site.

Usage: python3 ops/pages/og-image.py [--out site/og-image.png] [--font-dir DIR]
Colors are the console tokens in DESIGN.md. Needs Pillow and the Inter font.
"""
import argparse
import pathlib

from PIL import Image, ImageDraw, ImageFont

W, H = 1200, 630
TOPBAR, CANVAS, SURFACE = "#323130", "#faf9f8", "#ffffff"
INK, DIM, LINE, ACCENT, GREEN = "#201f1e", "#605e5c", "#e1dfdd", "#006fc9", "#107c10"
# Brand mark from site/logo.svg (48x48 viewBox).
MARK_BG, MARK_FG, MARK_DOT = "#111d19", "#e9f66f", "#ff6b4a"
MARK_PATH = [(13, 12), (36, 12), (36, 19), (20, 19), (20, 36), (36, 36), (36, 43), (13, 43)]

HEADLINE = ["Know which AI machines", "actually work."]
SUBTEXT = [
    "A self-hosted control plane for Linux, macOS and Windows",
    "machines that run AI agents and AI coding tools.",
]
EVIDENCE = [("Check-in received", "Online"), ("Exact version", "Verified"), ("Every change", "Audited")]
FOOTER = "Open source · Apache 2.0 · ted-h-com.github.io/AI-Intune"


def font(font_dir, name, size):
    return ImageFont.truetype(str(pathlib.Path(font_dir) / name), size)


def mark(draw, x, y, size):
    s = size / 48
    draw.rounded_rectangle([x, y, x + size, y + size], radius=13 * s, fill=MARK_BG)
    draw.polygon([(x + px * s, y + py * s) for px, py in MARK_PATH], fill=MARK_FG)
    draw.ellipse([x + 30 * s, y + 29 * s, x + 40 * s, y + 39 * s], fill=MARK_DOT)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", default="site/og-image.png")
    parser.add_argument("--font-dir", default="/usr/share/fonts/opentype/inter")
    args = parser.parse_args()

    bold = font(args.font_dir, "Inter-Bold.otf", 66)
    semi = font(args.font_dir, "Inter-SemiBold.otf", 30)
    body = font(args.font_dir, "Inter-Regular.otf", 28)
    small = font(args.font_dir, "Inter-Medium.otf", 22)

    img = Image.new("RGB", (W, H), CANVAS)
    d = ImageDraw.Draw(img)

    # Product bar, as in the console.
    d.rectangle([0, 0, W, 88], fill=TOPBAR)
    mark(d, 64, 20, 48)
    d.text((128, 44), "AI-Intune", font=semi, fill="#ffffff", anchor="lm")

    y = 150
    for line in HEADLINE:
        d.text((64, y), line, font=bold, fill=INK)
        y += 80
    y += 18
    for line in SUBTEXT:
        d.text((64, y), line, font=body, fill=DIM)
        y += 40

    # Evidence panel: a bordered surface with labelled status rows.
    px, py, pw = 64, 452, 1072
    d.rectangle([px, py, px + pw, py + 72], fill=SURFACE, outline=LINE, width=2)
    col = pw // len(EVIDENCE)
    for i, (label, state) in enumerate(EVIDENCE):
        cx = px + i * col + 28
        if i:
            d.line([px + i * col, py + 14, px + i * col, py + 58], fill=LINE, width=2)
        d.ellipse([cx, py + 29, cx + 14, py + 43], fill=GREEN)
        d.text((cx + 26, py + 36), label, font=small, fill=INK, anchor="lm")
        d.text((px + (i + 1) * col - 28, py + 36), state, font=small, fill=GREEN, anchor="rm")

    d.rectangle([0, H - 8, W, H], fill=ACCENT)
    d.text((64, 572), FOOTER, font=small, fill=DIM, anchor="lm")

    out = pathlib.Path(args.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    img.save(out, optimize=True)
    print(f"wrote {out} {img.size[0]}x{img.size[1]}")


if __name__ == "__main__":
    main()
