"""生成两页纯矢量 PDF；第二页 MediaBox 不同且 /Rotate 90。"""
from pathlib import Path


def content(page: int) -> bytes:
    if page == 1:
        return b"""0.90 0.94 1 rg 8 8 304 404 re f
0.10 0.25 0.65 rg 18 330 284 72 re f
0.15 0.15 0.20 RG 3 w 30 60 m 285 290 l S
BT /F1 22 Tf 1 1 1 rg 34 368 Td (INK PAGE ONE) Tj ET
BT /F1 13 Tf 0.1 0.1 0.1 rg 34 35 Td (320 x 420 points) Tj ET
"""
    return b"""0.95 0.98 0.91 rg 8 8 284 344 re f
0.10 0.48 0.28 rg 18 268 264 66 re f
0.75 0.18 0.12 RG 4 w 32 62 m 265 230 l S
BT /F1 20 Tf 1 1 1 rg 34 298 Td (PAGE TWO) Tj ET
BT /F1 12 Tf 0.1 0.1 0.1 rg 34 35 Td (300 x 360 / Rotate 90) Tj ET
"""


def fixture() -> bytes:
    objects = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [4 0 R 6 0 R] /Count 2 >>",
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 320 420] /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>",
        content(1),
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 360] /Rotate 90 /Resources << /Font << /F1 3 0 R >> >> /Contents 7 0 R >>",
        content(2),
    ]
    result = bytearray(b"%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
    offsets = [0]
    for number, obj in enumerate(objects, 1):
        offsets.append(len(result))
        if number in (5, 7):
            obj = b"<< /Length %d >>\nstream\n" % len(obj) + obj + b"endstream"
        result += b"%d 0 obj\n" % number + obj + b"\nendobj\n"
    xref = len(result)
    result += b"xref\n0 8\n0000000000 65535 f \n"
    for offset in offsets[1:]:
        result += b"%010d 00000 n \n" % offset
    result += b"trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n" % xref
    return bytes(result)


if __name__ == "__main__":
    Path(__file__).with_name("ink-smoke.pdf").write_bytes(fixture())
