import sys

import numpy as np
from avmosaic import create_detector

frames = np.frombuffer(sys.stdin.buffer.read(), dtype=np.uint8).reshape(-1, 320, 320, 3)
if not len(frames):
    sys.exit(1)
detector = create_detector(
    "320n",
    classes=[
        "ANUS_EXPOSED",
        "BUTTOCKS_EXPOSED",
        "FEMALE_BREAST_EXPOSED",
        "FEMALE_GENITALIA_EXPOSED",
        "MALE_GENITALIA_EXPOSED",
    ],
    threshold=0.60,
    device="cpu",
    channels="bgr",
)
print("true" if any(detector.detect(frame) for frame in frames) else "false")
