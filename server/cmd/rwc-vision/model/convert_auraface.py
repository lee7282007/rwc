"""Convert AuraFace-v1 glintr100.onnx to a Core ML mlprogram (fp16).

usage: convert_auraface.py <glintr100.onnx> <out.mlpackage>
Path: ONNX -> torch.fx (onnx2torch) -> TorchScript trace -> coremltools mlprogram.
Input  "data":      float32 [1,3,112,112], NCHW, RGB, (pixel-127.5)/127.5, ArcFace 5-point aligned 112x112.
Output "embedding": float32 [1,512], not L2-normalised.
"""
import hashlib, sys
import numpy as np, onnx, torch, coremltools as ct
from onnx2torch import convert

REV = "af6d057c9b0ec4071d4c49c80e3539258798b609"
SHA = "a7933ea5330113b01c9b60351d8f4c33003f145d8470ac5f0e52ee2effe25c60"
src, out = sys.argv[1], sys.argv[2]
digest = hashlib.sha256(open(src, "rb").read()).hexdigest()
if digest != SHA:
    sys.exit(f"checksum mismatch: {digest}")

torch.manual_seed(0)
module = convert(onnx.load(src)).eval()
with torch.no_grad():
    traced = torch.jit.trace(module, torch.rand(1, 3, 112, 112) * 2 - 1)

m = ct.convert(
    traced, source="pytorch",
    inputs=[ct.TensorType(name="data", shape=(1, 3, 112, 112), dtype=np.float32)],
    outputs=[ct.TensorType(name="embedding", dtype=np.float32)],
    convert_to="mlprogram", compute_precision=ct.precision.FLOAT16,
    minimum_deployment_target=ct.target.macOS13)
m.author = "fal.ai AuraFace-v1 (glintr100.onnx), converted for RWC"
m.license = "Apache-2.0"
m.version = "auraface-v1"
m.short_description = "ArcFace-R100 face embedding, 512-d, not normalised; L2-normalise before cosine."
m.user_defined_metadata.update({
    "model_id": "auraface-v1",
    "precision": "fp16",
    "source": f"https://huggingface.co/fal/AuraFace-v1/resolve/{REV}/glintr100.onnx",
    "source_sha256": SHA,
    "preprocess": "data: float32 [1,3,112,112] NCHW RGB, (pixel-127.5)/127.5, ArcFace 5-point aligned 112x112",
})
m.save(out)
print("saved", out)
