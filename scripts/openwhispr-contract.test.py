import json
import shlex
import sys
from pathlib import PurePosixPath
from urllib.parse import urlsplit

config = json.load(open(sys.argv[1]))
manifest = json.load(open(sys.argv[2]))

for name, port in (("whisper", "8178"), ("cleanup", "8179")):
    service = config["services"].get("openwhispr-" + name, {})
    args = shlex.split(service.get("exec", ""))
    assert "--host" in args, f"{name} must bind explicitly to loopback"
    assert args[args.index("--host") + 1] == "127.0.0.1"
    assert args[args.index("--port") + 1] == port
    assert service["user"] == "openwhispr"
    assert "openwhispr-models.service" in service.get("requisite", []), "Preparation failures must not be restarted through consumers"
    assert service["timeout"] == "11min"

cleanup = shlex.split(config["services"]["openwhispr-cleanup"]["exec"])
assert cleanup[cleanup.index("--sleep-idle-seconds") + 1] == "-1"
model_path = PurePosixPath(cleanup[cleanup.index("--model") + 1])
assert model_path.name == "cleanup.gguf"
model = next(model for model in manifest["models"] if model["name"] == model_path.name)
model_url = urlsplit(model["url"])
assert cleanup.count("--alias") == 1, "The cleanup server must advertise one model ID"
model_id = cleanup[cleanup.index("--alias") + 1]
if model_url.scheme == "file":
    assert model_id and "," not in model_id, "The cleanup server must advertise one model ID"
else:
    expected_id = PurePosixPath(model_url.path).stem
    assert model_id == expected_id, f"Expected cleanup model ID {expected_id!r}, got {model_id!r}"
assert model_path.parent.name == manifest["generation"], "The cleanup server must load the generation prepared by the manifest"
for flag, filename in (("--mmproj", "mmproj.gguf"), ("--model-draft", "mtp.gguf")):
    assert cleanup.count(flag) == 1, f"The cleanup server must set {flag} once"
    assert PurePosixPath(cleanup[cleanup.index(flag) + 1]) == model_path.with_name(filename), (
        f"The cleanup server must load {filename} from the same generation as the model"
    )
    assert any(model["name"] == filename for model in manifest["models"]), f"The manifest must include {filename}"
slots = int(cleanup[cleanup.index("--parallel") + 1])
assert slots == 2, "Dictation must be able to run alongside chat"
assert int(cleanup[cleanup.index("--ctx-size") + 1]) == slots * 32768
assert cleanup[cleanup.index("--spec-type") + 1] == "draft-mtp"
assert cleanup[cleanup.index("--spec-draft-n-min") + 1] == "0"
assert cleanup[cleanup.index("--spec-draft-n-max") + 1] == "4"
assert cleanup[cleanup.index("-fa") + 1] == "on"
assert "--jinja" in cleanup
assert json.loads(cleanup[cleanup.index("--chat-template-kwargs") + 1]) == {"enable_thinking": False}
whisper = shlex.split(config["services"]["openwhispr-whisper"]["exec"])
assert "--vad" in whisper, "Whisper must detect speech before transcribing"
assert "--vad-model" in whisper, "Whisper must load the prepared VAD model"
assert "--vad-min-speech-duration-ms" in whisper, "The default VAD duration drops short replies"
assert whisper[whisper.index("--vad-min-speech-duration-ms") + 1] == "100"
whisper_model = PurePosixPath(whisper[whisper.index("--model") + 1])
vad_model = PurePosixPath(whisper[whisper.index("--vad-model") + 1])
assert vad_model == whisper_model.with_name("vad.bin"), "Whisper must load both models from the same generation"
assert vad_model.parent.name == manifest["generation"], "Whisper must load the generation prepared by the manifest"
assert any(model["name"] == vad_model.name for model in manifest["models"]), "The manifest must include the VAD model"
assert "--convert" in whisper
assert whisper[whisper.index("--language") + 1] == "auto"
assert whisper[whisper.index("--inference-path") + 1] == "/v1/audio/transcriptions"
serve = config["services"]["openwhispr-serve"]
assert all(not dependency.startswith("openwhispr-") for dependency in serve["requires"])
assert "tailscaled-autoconnect.service" in serve["after"]
assert "openwhispr-serve.service" in config["tailscaledWants"]
assert "render" in config["groups"] and config["graphics"]
models = config["services"]["openwhispr-models"]
assert models["state"] == "openwhispr-models"
assert models.get("stopIfChanged", True) is False, "Model preparation must restart before consumers during switch"
assert models["preventRestart"] == [65]
assert {"openwhispr-whisper.service", "openwhispr-cleanup.service"} <= set(models["wants"])
print("OpenWhispr startup, loopback, GPU access and independent publication contracts passed")
