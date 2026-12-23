"""The end-to-end alignment fixture for rwc-vision faces-align.

testdata/align_fixture.jpg is a drawn face, rolled and off centre, whose five points are known by
construction. The reference embedding is the insightface way of reading it: PIL decode to RGB,
skimage SimilarityTransform onto arcface_dst, cv2.warpAffine (bilinear, border 0), (x - 127.5) / 127.5
NCHW, the AuraFace-v1 ONNX on ONNX Runtime CPU fp32, L2-normalised. The real-helper test in
server/vision embeds the same file at the same points and wants cos >= the JSON's min_cos, which catches
a decode, colour, channel-order or warp regression that the pattern self-test cannot.

Usage (Python 3.12 with numpy, pillow, opencv-python-headless, scikit-image, onnxruntime; the reference was
written with numpy 2.5.3, pillow 12.3.0, opencv 5.0.0, scikit-image 0.26.0 and onnxruntime 1.30.0):
  align_fixture.py --make-fixture testdata/align_fixture.jpg          # draws the JPEG (done once)
  align_fixture.py --write-ref <glintr100.onnx> testdata/align_fixture.jpg testdata/align_fixture_ref.json
"""
import hashlib
import json
import math
import sys

import numpy as np

ARC = np.array([[38.2946, 51.6963], [73.5318, 51.5014], [56.0252, 71.7366],
                [41.5493, 92.3655], [70.7299, 92.2041]], np.float64)
W, H = 320, 240
ROLL, SCALE, CENTRE = 25.0, 1.6, (171.0, 128.0)  # the face: degrees, template px -> image px, eye-nose centre


def place(p):
    """A point of the 112x112 template frame in the fixture image."""
    t = math.radians(ROLL)
    x, y = (p[0] - 56.0) * SCALE, (p[1] - 66.0) * SCALE
    return (CENTRE[0] + math.cos(t) * x - math.sin(t) * y, CENTRE[1] + math.sin(t) * x + math.cos(t) * y)


def landmarks():
    """The five points in the image, template order (top-left pixel coordinates)."""
    return [list(place(p)) for p in ARC]


def make_fixture(path):
    from PIL import Image, ImageDraw
    img = Image.new("RGB", (W, H))
    px = img.load()
    for y in range(H):  # a background that differs in every channel and direction
        for x in range(W):
            px[x, y] = (40 + x * 150 // W, 60 + y * 120 // H, 170 - (x + y) * 90 // (W + H))
    d = ImageDraw.Draw(img)
    d.rectangle([8, 150, 70, 228], fill=(30, 140, 60))
    d.ellipse([250, 12, 310, 60], fill=(230, 200, 40))

    def poly(points, **kw):
        d.polygon([place(p) for p in points], **kw)

    def blob(cx, cy, rx, ry, n=36, **kw):
        poly([(cx + rx * math.cos(2 * math.pi * i / n), cy + ry * math.sin(2 * math.pi * i / n)) for i in range(n)], **kw)

    blob(56, 62, 44, 56, fill=(224, 172, 140))  # face
    blob(56, 8, 46, 18, fill=(70, 45, 30))  # hair
    for e, iris in ((ARC[0], (60, 110, 200)), (ARC[1], (90, 150, 70))):  # the two eyes differ in colour
        blob(e[0], e[1], 9, 5, fill=(245, 245, 240))
        blob(e[0], e[1], 4, 4, fill=iris)
        blob(e[0], e[1], 1.6, 1.6, fill=(15, 15, 15))
        poly([(e[0] - 10, e[1] - 10), (e[0] + 10, e[1] - 11), (e[0] + 10, e[1] - 8), (e[0] - 10, e[1] - 7)], fill=(80, 55, 35))
    n = ARC[2]
    poly([(n[0], n[1] - 18), (n[0] + 6, n[1] + 1), (n[0] - 6, n[1] + 1)], fill=(200, 140, 115))
    m1, m2 = ARC[3], ARC[4]
    poly([tuple(m1), ((m1[0] + m2[0]) / 2, m1[1] - 4), tuple(m2), ((m1[0] + m2[0]) / 2, m1[1] + 6)], fill=(190, 50, 60))
    img.save(path, quality=92, subsampling=0)


def reference(onnx_path, jpg, variant="ref"):
    """The embedding (normalised) and its norm, as insightface reads the fixture; variants for the sensitivity table."""
    import cv2
    import onnxruntime as ort
    from PIL import Image
    from skimage import transform as trans
    rgb = np.asarray(Image.open(jpg).convert("RGB"))
    lm = np.array(landmarks())
    if variant == "image-x eye order":
        lm = lm[[1, 0, 2, 4, 3]]
    t = trans.SimilarityTransform()
    t.estimate(lm, ARC)
    M = t.params[0:2, :].copy()
    if variant == "half-pixel shift":
        M[:, 2] += 0.5
    src = rgb[:, :, ::-1] if variant == "BGR" else rgb
    flags = cv2.INTER_NEAREST if variant == "nearest" else cv2.INTER_LINEAR
    crop = cv2.warpAffine(np.ascontiguousarray(src), M, (112, 112), flags=flags, borderValue=0.0)
    if variant == "no colour":
        crop = np.repeat(crop.mean(axis=2, keepdims=True), 3, axis=2)
    blob = ((crop.astype(np.float32) - 127.5) / 127.5).transpose(2, 0, 1)[None].copy()
    so = ort.SessionOptions()
    so.log_severity_level = 3
    sess = ort.InferenceSession(onnx_path, so, providers=["CPUExecutionProvider"])
    e = sess.run(None, {sess.get_inputs()[0].name: blob})[0][0].astype(np.float64)
    norm = float(np.linalg.norm(e))
    return e / norm, norm


def write_ref(onnx_path, jpg, out):
    ref, norm = reference(onnx_path, jpg)
    sens = {}
    for v in ("BGR", "image-x eye order", "half-pixel shift", "nearest", "no colour"):
        e, _ = reference(onnx_path, jpg, v)
        sens[v] = round(float(e @ ref), 4)
    sha = lambda p: hashlib.sha256(open(p, "rb").read()).hexdigest()
    doc = {"model": "auraface-v1", "source_sha256": sha(onnx_path), "fixture": "align_fixture.jpg",
           "fixture_sha256": sha(jpg), "landmarks": [[round(c, 6) for c in p] for p in landmarks()],
           "min_cos": 0.995, "sensitivity_cos": sens, "norm": round(norm, 4),
           "embedding": [round(float(v), 7) for v in ref]}
    with open(out, "w") as f:
        json.dump(doc, f, indent=None, separators=(",", ":"))
        f.write("\n")
    print("norm %.4f; cos to the reference: %s" % (norm, ", ".join("%s %.4f" % kv for kv in sens.items())))


if __name__ == "__main__":
    if sys.argv[1:2] == ["--make-fixture"] and len(sys.argv) == 3:
        make_fixture(sys.argv[2])
    elif sys.argv[1:2] == ["--write-ref"] and len(sys.argv) == 5:
        write_ref(*sys.argv[2:5])
    else:
        sys.exit(__doc__)
