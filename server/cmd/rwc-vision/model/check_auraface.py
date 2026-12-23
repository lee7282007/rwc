"""Parity gate for the AuraFace-v1 Core ML build, and the pattern reference.

usage: check_auraface.py <glintr100.onnx> <AuraFace-v1.mlmodelc> (--check-ref | --write-ref) <auraface_pattern_ref.json>

1. Parity: the compiled Core ML model (fp16, compute units ALL) against
   onnxruntime (CPU, fp32) on 40 fixed synthetic inputs. Fails (exit 1) unless
   every cosine is >= 0.9995 and every |diff| of the L2-normalised vectors
   is <= 0.005; a NaN fails.
2. Pattern reference: the onnxruntime fp32 embedding of the deterministic
   "rwc-v1" pattern, the same tensor rwc-vision's faces-selftest
   embeds. --write-ref writes it to the reference file; --check-ref fails
   unless its cosine with the file's embedding is >= 0.9999.
"""
import json, os, sys
import numpy as np, onnxruntime as ort, coremltools as ct

SHA = "a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60"
USAGE = ("usage: check_auraface.py <glintr100.onnx> <AuraFace-v1.mlmodelc> "
         "(--check-ref | --write-ref) <auraface_pattern_ref.json>")


def unit(v):
    v = np.asarray(v, dtype=np.float64).reshape(-1)
    return v / np.linalg.norm(v)


def pattern():
    """[1,3,112,112] float32; (u - 127.5) / 127.5 at index c*112*112 + y*112 + x."""
    x = np.arange(112)[None, None, :]
    y = np.arange(112)[None, :, None]
    c = np.arange(3)[:, None, None]
    u = (x * 37 + y * 101 + c * 59 + ((x ^ y) & 31) * 13) % 256
    return ((u.astype(np.float32) - np.float32(127.5)) / np.float32(127.5))[None].copy()


if len(sys.argv) != 5 or sys.argv[3] not in ("--check-ref", "--write-ref"):
    sys.exit(USAGE)
onnx_path, mlc, ref_mode, ref_path = sys.argv[1:]

sess = ort.InferenceSession(onnx_path, providers=["CPUExecutionProvider"])
model = ct.models.CompiledMLModel(mlc, compute_units=ct.ComputeUnit.ALL)
rng = np.random.default_rng(20261004)
cos, diff = [], []
for i in range(40):
    if i < 20:   # uniform noise
        img = rng.integers(0, 256, size=(112, 112, 3)).astype(np.float32)
    else:        # smooth images: low-res noise upsampled 16x
        img = np.kron(rng.integers(0, 256, size=(7, 7, 3)), np.ones((16, 16, 1))).astype(np.float32)
    x = ((img - 127.5) / 127.5).transpose(2, 0, 1)[None].astype(np.float32).copy()
    a = sess.run(None, {"data": x})[0][0]
    b = model.predict({"data": x})["embedding"].reshape(-1)
    assert b.shape == (512,), b.shape
    a, b = a / np.linalg.norm(a), b / np.linalg.norm(b)
    cos.append(float(a @ b)); diff.append(float(np.abs(a - b).max()))
ca, da = np.array(cos), np.array(diff)
print(f"parity n={ca.size} min_cos={ca.min():.6f} mean_cos={ca.mean():.6f} max_abs_diff_normed={da.max():.6f}")
# Each value must pass. A NaN fails every comparison, so NaN output fails the gate.
if not (np.all(ca >= 0.9995) and np.all(da <= 0.005)):
    sys.exit("parity check FAILED")
print("parity OK")

p = pattern()
ref = unit(sess.run(None, {"data": p})[0][0])
mine = unit(model.predict({"data": p})["embedding"])
print(f"pattern cos core ml vs onnxruntime={float(ref @ mine):.6f}")
if ref_mode == "--write-ref":
    os.makedirs(os.path.dirname(os.path.abspath(ref_path)), exist_ok=True)
    doc = {"model": "auraface-v1", "source_sha256": SHA, "pattern": "rwc-v1",
           "embedding": [round(float(v), 7) for v in ref]}
    with open(ref_path, "w") as f:
        json.dump(doc, f)
        f.write("\n")
    print(f"pattern reference written: {ref_path}")
else:
    if not os.path.isfile(ref_path):
        sys.exit(f"no pattern reference at {ref_path}; run once with RWC_MODEL_WRITE_REF=1")
    with open(ref_path) as f:
        want = json.load(f).get("embedding") or []
    if len(want) != 512:
        sys.exit(f"pattern reference at {ref_path} has {len(want)} values, want 512")
    c = float(ref @ unit(want))
    if not c >= 0.9999:  # also fails on NaN (an all-zero reference)
        sys.exit(f"pattern reference mismatch: cos {c:.6f}")
    print(f"pattern reference OK: cos {c:.6f}")
