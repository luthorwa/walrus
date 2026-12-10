#!/usr/bin/env python3
"""Трассировка мастер-арта Walrus в SVG (шаг 1).

Разделяет рисунок на два слоя:
  * mark      -- силуэт моржа, ноутбук и надпись "Walrus" (экран ноутбука сплошной);
  * elephant  -- контур слоника Postgres на экране, отдельными белыми фигурами.

Запуск: python3 assets/logo/tools/trace_master.py
"""

import os
import re
import subprocess
import sys

import numpy as np
from PIL import Image

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
SRC = os.path.join(ROOT, "файлы для распределения", "Walrus Laptop Mascot Logo.png")
OUT_DIR = os.path.join(ROOT, "assets", "logo")
WORK = os.path.join(OUT_DIR, "_work")

# bbox и площадь белого компонента-слоника (из connected-components, см. README).
ELEPHANT_BBOX = (956, 464, 108, 107)


def load_masks():
    im = Image.open(SRC).convert("L")
    a = np.asarray(im)
    white = a >= 128          # бумага и белые внутренности
    ink = ~white              # синяя краска
    return ink, white


def save_pbm(mask, path):
    """Чёрное = то, что potrace обведёт."""
    h, w = mask.shape
    img = Image.fromarray(np.where(mask, 0, 255).astype(np.uint8), mode="L").convert("1")
    with open(path, "wb") as f:
        f.write(b"P4\n%d %d\n" % (w, h))
        # PBM: 1 = чёрный
        bits = np.packbits(mask.astype(np.uint8), axis=1)
        f.write(bits.tobytes())


def trace(pbm, svg_out):
    subprocess.run(
        [
            "potrace", pbm,
            "-b", "svg",
            "--flat",
            "-t", "3",        # выкинуть крапинки <=3 px, но не тонкие линии
            "-a", "1.0",      # alphamax: сглаживание углов
            "-O", "0.2",      # opttolerance
            "--unit", "10",
            "-o", svg_out,
        ],
        check=True,
    )


def extract_paths(svg_path):
    text = open(svg_path).read()
    ds = re.findall(r'<path d="([^"]+)"', text)
    view = re.search(r'viewBox="([^"]+)"', text)
    return ds, view.group(1) if view else None


def main():
    os.makedirs(WORK, exist_ok=True)
    ink, white = load_masks()
    print("размер:", ink.shape, "пикселей краски:", int(ink.sum()))

    x, y, w, h = ELEPHANT_BBOX
    elephant = np.zeros_like(ink)
    elephant[y:y + h, x:x + w] = white[y:y + h, x:x + w]
    print("пикселей слоника:", int(elephant.sum()))

    mark = ink | elephant
    print("пикселей слоя mark:", int(mark.sum()))

    save_pbm(mark, os.path.join(WORK, "mark.pbm"))
    save_pbm(elephant, os.path.join(WORK, "elephant.pbm"))
    trace(os.path.join(WORK, "mark.pbm"), os.path.join(WORK, "mark.svg"))
    trace(os.path.join(WORK, "elephant.pbm"), os.path.join(WORK, "elephant.svg"))

    mark_ds, view = extract_paths(os.path.join(WORK, "mark.svg"))
    eleph_ds, _ = extract_paths(os.path.join(WORK, "elephant.svg"))
    print("viewBox:", view, "подпутей mark:", len(mark_ds), "elephant:", len(eleph_ds))

    W, H = ink.shape[1], ink.shape[0]
    # potrace отдаёт координаты в десятых долях пикселя с перевёрнутой осью Y:
    # переносим это преобразование на каждый слой, чтобы viewBox был в пикселях.
    xform = f'transform="translate(0 {H}) scale(0.1 -0.1)"'
    parts = [
        '<?xml version="1.0" encoding="UTF-8"?>',
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}">',
        '  <!-- Слой 1: силуэт моржа + ноутбук + надпись. Экран ноутбука сплошной. -->',
        f'  <g id="layer-mark" {xform} fill="#184A7D" fill-rule="nonzero">',
    ]
    for d in mark_ds:
        parts.append(f'    <path d="{d}"/>')
    parts += [
        "  </g>",
        '  <!-- Слой 2: контур слоника Postgres на экране. Перекрашивается независимо. -->',
        f'  <g id="layer-elephant" {xform} fill="#FFFFFF" fill-rule="nonzero">',
    ]
    for d in eleph_ds:
        parts.append(f'    <path d="{d}"/>')
    parts += ["  </g>", "</svg>", ""]

    dst = os.path.join(OUT_DIR, "_trace-raw.svg")
    with open(dst, "w") as f:
        f.write("\n".join(parts))
    print("записано:", dst, os.path.getsize(dst), "байт")


if __name__ == "__main__":
    sys.exit(main())
