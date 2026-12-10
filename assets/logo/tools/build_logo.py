#!/usr/bin/env python3
"""Сборка набора логотипа Walrus.

Полные логотипы (горизонтальный, вертикальный, dark) собираются из мастер-арта
`файлы для распределения/Walrus Laptop Mascot Logo.png`.

Иконки головы взяты из готовых векторных обводок (Head Only), которые лежат
в `файлы для распределения/`:

  blue_head.svg                     голова, primary
  black_head_center.svg             голова по центру, чёрная (моно/фавикон)
  white_on_blue_square.svg          белая голова на primary-squircle
  Gemini_Generated_Image_*.svg      белая голова на фоне #0D0D0D

Скрипт только раскрашивает их по палитре, заливает «бумагу» и обрезает холст:
формы не перерисовываются.

  walrus-logo-horizontal.svg       маскот + «Walrus» в строку
  walrus-logo-vertical.svg         мастер-компоновка: текст под иконкой
  walrus-logo-dark.svg             инверсия на тёмном фоне (canvas walrus-web)
  walrus-mascot-icon.svg           голова без ноутбука (Head Only)
  walrus-app-icon.svg/.png         squircle: белая голова на primary-фоне
  walrus-mono-positive.svg         голова одним тоном, бумага прозрачная
  walrus-mono-negative.svg         белая голова на фоне #0D0D0D
  favicon/favicon-NN.png/.ico      голова, тёмно-синяя версия

Плюс копии для веба в cmd/walrus-web/web/.

Запуск:
  python3 assets/logo/tools/build_logo.py
"""

import os
import re
import shutil
import subprocess
import sys

import numpy as np
from PIL import Image

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from trace_master import ELEPHANT_BBOX, ROOT, WORK, extract_paths, load_masks, save_pbm, trace  # noqa: E402

OUT = os.path.join(ROOT, "assets", "logo")
FAVICON = os.path.join(OUT, "favicon")
WEB = os.path.join(ROOT, "cmd", "walrus-web", "web")
SRC = os.path.join(ROOT, "файлы для распределения")

# Измеренный цвет краски мастер-арта (см. README).
PRIMARY = "#184A7D"
WHITE = "#FFFFFF"
# Фон тёмных версий: --canvas из cmd/walrus-web/web/index.html.
DARK = "#0D0D0D"
# Моно-позитив — один тон, как в исходной обводке black_head_center.svg.
MONO = "#000000"

# Горизонтальный лок-ап.
TEXT_RATIO = 0.37   # высота «Walrus» = 37 % высоты маскота
GAP_RATIO = 0.275   # зазор до надписи = 27,5 % ширины маскота
TEXT_CENTER = 0.56  # зрительный центр надписи по высоте маскота

# Поля фавиконки: голова занимает ~92,6 % стороны квадрата.
FAVICON_PAD = 1.08

H_MASTER = 1024

# Готовые обводки головы.
HEAD_SRC = {
    "mascot": os.path.join(SRC, "blue_head.svg"),
    "mono": os.path.join(SRC, "black_head_center.svg"),
    "app": os.path.join(SRC, "white_on_blue_square.svg"),
    "negative": os.path.join(SRC, "Gemini_Generated_Image_flall9flall9flal.svg"),
}


# --------------------------------------------------------------------------
# трассировка полных логотипов
# --------------------------------------------------------------------------

def build_paths():
    os.makedirs(WORK, exist_ok=True)
    ink, white = load_masks()

    x, y, w, h = ELEPHANT_BBOX
    elephant = np.zeros_like(ink)
    elephant[y:y + h, x:x + w] = white[y:y + h, x:x + w]
    mark = ink | elephant

    split = 620
    mascot = mark.copy()
    mascot[split:] = False
    word = mark.copy()
    word[:split] = False

    paths = {}
    for name, mask in (("mascot", mascot), ("word", word), ("elephant", elephant)):
        paths[name] = trace_mask(mask, name)
    return paths, (mascot, word, elephant)


def trace_mask(mask, name):
    pbm = os.path.join(WORK, name + ".pbm")
    svg = os.path.join(WORK, name + ".svg")
    save_pbm(mask, pbm)
    trace(pbm, svg)
    ds, _ = extract_paths(svg)
    if len(ds) != 1:
        raise SystemExit(f"potrace вернул {len(ds)} путей для {name}")
    return ds[0]


def bbox(mask):
    ys, xs = np.where(mask)
    return int(xs.min()), int(ys.min()), int(xs.max() + 1 - xs.min()), int(ys.max() + 1 - ys.min())


def centroid_y(mask):
    ys, _ = np.where(mask)
    return float(ys.mean())


# --------------------------------------------------------------------------
# SVG-примитивы
# --------------------------------------------------------------------------

def num(v):
    s = f"{v:.3f}".rstrip("0").rstrip(".")
    return "0" if s in ("", "-0") else s


def piece(d, fill, s=1.0, dx=0.0, dy=0.0, rule="nonzero"):
    """Путь potrace в координатах мастер-файла, масштаб s и сдвиг (dx, dy)."""
    inner = f"translate(0 {H_MASTER}) scale(0.1 -0.1)"
    parts = []
    if dx or dy:
        parts.append(f"translate({num(dx)} {num(dy)})")
    if s != 1.0:
        parts.append(f"scale({num(s)})")
    attr = f' transform="{" ".join(parts)}"' if parts else ""
    return (
        f"<g{attr}><g transform=\"{inner}\">"
        f'<path d="{d}" fill="{fill}" fill-rule="{rule}"/></g></g>'
    )


def svg_doc(vb, body, title, width=None, height=None):
    x, y, w, h = vb
    width = num(w) if width is None else num(width)
    height = num(h) if height is None else num(height)
    lines = [
        '<?xml version="1.0" encoding="UTF-8"?>',
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="{num(x)} {num(y)} {num(w)} {num(h)}" '
        f'width="{width}" height="{height}">',
        f"  <title>{title}</title>",
    ]
    lines += ["  " + b for b in body]
    lines += ["</svg>", ""]
    return "\n".join(lines)


def write(path, text):
    with open(path, "w") as f:
        f.write(text)
    print(f"  {os.path.relpath(path, ROOT):<54} {os.path.getsize(path):>6} Б")


# --------------------------------------------------------------------------
# готовые обводки головы
# --------------------------------------------------------------------------

def read_paths(path):
    """Два пути обводки: силуэт с «бумажными» отверстиями и глаз."""
    with open(path) as f:
        text = f.read()
    ds = re.findall(r'<path[^>]*\sd="([^"]+)"', text, re.S)
    if len(ds) != 2:
        raise SystemExit(f"{os.path.basename(path)}: ожидались 2 пути, найдено {len(ds)}")
    return ds


def split_subpaths(d):
    """Разбить путь на подпути, приведя каждый начальный m к абсолютному M."""
    out = []
    prev = (0.0, 0.0)
    for chunk in re.findall(r"[Mm][^Mm]*", d):
        nums = re.findall(r"-?\d+(?:\.\d+)?", chunk)
        dx, dy = float(nums[0]), float(nums[1])
        start = (dx, dy) if chunk[0] == "M" else (prev[0] + dx, prev[1] + dy)
        body = re.sub(r"^\s*-?\d+(?:\.\d+)?\s*-?\d+(?:\.\d+)?", "", chunk[1:])
        out.append(f"M{num(start[0])} {num(start[1])}{body}")
        prev = start
    return out


def icon_svg(path, vb, title, ink, paper=None, width=None, height=None):
    """Иконка из готовой обводки: силуэт + бумага + глаз, всё в цветах палитры."""
    ds = read_paths(path)
    sub = split_subpaths(ds[0])
    parts = []
    if paper is not None:
        # Подпути после первого — это «бумага» (морда, усы, бивни).
        parts.append((" ".join(sub[1:]), paper))
    parts.append((ds[0], ink))
    parts.append((ds[1], ink))
    body = (
        '<g transform="translate(0 1024) scale(0.1 -0.1)">'
        + "".join(f'<path d="{d}" fill="{c}"/>' for d, c in parts)
        + "</g>"
    )
    return svg_doc(vb, [body], title, width, height)


def alpha_bbox(path):
    """Границы краски обводки в её системе координат (viewBox 0 0 1024 1024)."""
    png = os.path.join(WORK, "_bbox.png")
    subprocess.run(["rsvg-convert", "-w", "1024", "-h", "1024", path, "-o", png], check=True)
    return Image.open(png).getchannel("A").getbbox()


def crop_to_ink(path, pad=0.0):
    """Квадратный viewBox вокруг краски: pad — доля стороны квадрата."""
    x0, y0, x1, y1 = alpha_bbox(path)
    side = max(x1 - x0, y1 - y0) * (1 + 2 * pad)
    cx, cy = (x0 + x1) / 2, (y0 + y1) / 2
    return (round(cx - side / 2), round(cy - side / 2), round(side), round(side))


# --------------------------------------------------------------------------
# компоновки
# --------------------------------------------------------------------------

def layout_vertical(mb, wb):
    """Мастер-компоновка: координаты как в мастер-файле, меняется только обрезка."""
    mx, my, mw, mh = mb
    wx, wy, ww, wh = wb
    left, right = min(mx, wx), max(mx + mw, wx + ww)
    top, bottom = my, wy + wh
    pad = 0.05 * (bottom - top)
    return ((0.0, 0.0, right - left + 2 * pad, bottom - top + 2 * pad),
            (1.0, pad - left, pad - top), (1.0, pad - left, pad - top))


def layout_horizontal(mb, wb, wcy, target=TEXT_CENTER):
    """Маскот слева, надпись справа: масштаб 37 % и оптический центр."""
    mx, my, mw, mh = mb
    wx, wy, ww, wh = wb
    s = TEXT_RATIO * mh / wh
    gap = GAP_RATIO * mw
    pad = 0.04 * mh
    vb = (0.0, 0.0, mw + gap + ww * s + 2 * pad, mh + 2 * pad)
    icon = (1.0, pad - mx, pad - my)
    word = (s, pad + (mw + gap) - wx * s, pad + target * mh - wcy * s)
    return vb, icon, word


def build_layout(paths, layout, ink, inner, bg=None, with_word=True):
    vb, (s_i, dx_i, dy_i), (s_w, dx_w, dy_w) = layout
    body = []
    if bg:
        x, y, w, h = vb
        body.append(f'<rect x="{num(x)}" y="{num(y)}" width="{num(w)}" height="{num(h)}" fill="{bg}"/>')
    body.append(piece(paths["mascot"], ink, s_i, dx_i, dy_i))
    body.append(piece(paths["elephant"], inner, s_i, dx_i, dy_i))
    if with_word:
        body.append(piece(paths["word"], ink, s_w, dx_w, dy_w))
    return vb, body


# --------------------------------------------------------------------------
# main
# --------------------------------------------------------------------------

def main():
    missing = [p for p in HEAD_SRC.values() if not os.path.exists(p)]
    if missing:
        raise SystemExit("нет исходников: " + ", ".join(missing))
    os.makedirs(WORK, exist_ok=True)

    paths, masks_full = build_paths()
    mascot_m, word_m, _ = masks_full
    mb, wb = bbox(mascot_m), bbox(word_m)
    wcy = centroid_y(word_m)
    print(f"маскот bbox {mb}, надпись bbox {wb}")
    print("сборка:")

    # 1. Горизонтальный лок-ап.
    vb, body = build_layout(paths, layout_horizontal(mb, wb, wcy), PRIMARY, WHITE)
    write(os.path.join(OUT, "walrus-logo-horizontal.svg"),
          svg_doc(vb, body, "Walrus — горизонтальный логотип"))

    # 2. Вертикальный лок-ап (мастер-компоновка).
    vb, body = build_layout(paths, layout_vertical(mb, wb), PRIMARY, WHITE)
    write(os.path.join(OUT, "walrus-logo-vertical.svg"),
          svg_doc(vb, body, "Walrus — вертикальный логотип"))

    # 3. Dark mode: белая краска на тёмном фоне, слоник — цветом фона.
    vb, body = build_layout(paths, layout_horizontal(mb, wb, wcy), WHITE, DARK, bg=DARK)
    write(os.path.join(OUT, "walrus-logo-dark.svg"),
          svg_doc(vb, body, "Walrus — инверсия для тёмного фона"))

    # 4. Mascot icon: только голова (Head Only), primary + белая бумага.
    write(os.path.join(OUT, "walrus-mascot-icon.svg"),
          icon_svg(HEAD_SRC["mascot"], (0, 0, H_MASTER, H_MASTER),
                   "Walrus — голова (mascot icon)", PRIMARY, WHITE))

    # 5. App icon: белая голова на primary-squircle, холст обрезан по squircle.
    avb = crop_to_ink(HEAD_SRC["app"])
    write(os.path.join(OUT, "walrus-app-icon.svg"),
          icon_svg(HEAD_SRC["app"], avb, "Walrus — иконка приложения",
                   PRIMARY, WHITE, width=512, height=512))

    # 6. Монохром-позитив: один тон, бумага прозрачная.
    write(os.path.join(OUT, "walrus-mono-positive.svg"),
          icon_svg(HEAD_SRC["mono"], (0, 0, H_MASTER, H_MASTER),
                   "Walrus — монохром, позитив", MONO))

    # 7. Монохром-негатив: белая голова на фоне #0D0D0D.
    write(os.path.join(OUT, "walrus-mono-negative.svg"),
          icon_svg(HEAD_SRC["negative"], (0, 0, H_MASTER, H_MASTER),
                   "Walrus — монохром, негатив", DARK, WHITE))

    # 8. Фавиконки: та же голова, что mascot icon, обрезанная по краске.
    fvb = crop_to_ink(HEAD_SRC["mono"], pad=(FAVICON_PAD - 1) / 2)
    fav_svg = icon_svg(HEAD_SRC["mono"], fvb, "Walrus — фавиконка", PRIMARY, WHITE)
    os.makedirs(FAVICON, exist_ok=True)
    fav_src = os.path.join(FAVICON, "favicon.svg")
    write(fav_src, fav_svg)

    for size in (16, 32, 48, 64, 128, 256):
        dst = os.path.join(FAVICON, f"favicon-{size}.png")
        subprocess.run(["rsvg-convert", "-w", str(size), "-h", str(size), fav_src, "-o", dst], check=True)
        print(f"  {os.path.relpath(dst, ROOT):<54} {os.path.getsize(dst):>6} Б")

    ico = os.path.join(FAVICON, "favicon.ico")
    subprocess.run(
        ["magick",
         os.path.join(FAVICON, "favicon-16.png"),
         os.path.join(FAVICON, "favicon-32.png"),
         os.path.join(FAVICON, "favicon-48.png"),
         ico],
        check=True,
    )
    print(f"  {os.path.relpath(ico, ROOT):<54} {os.path.getsize(ico):>6} Б")

    png = os.path.join(OUT, "walrus-app-icon-512.png")
    subprocess.run(
        ["rsvg-convert", "-w", "512", "-h", "512",
         os.path.join(OUT, "walrus-app-icon.svg"), "-o", png],
        check=True,
    )
    print(f"  {os.path.relpath(png, ROOT):<54} {os.path.getsize(png):>6} Б")

    for name in ("favicon.ico", "favicon-16.png", "favicon-32.png"):
        shutil.copy2(os.path.join(FAVICON, name), os.path.join(WEB, name))
        print(f"  → cmd/walrus-web/web/{name}")


if __name__ == "__main__":
    sys.exit(main())
