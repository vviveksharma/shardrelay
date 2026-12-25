import os
import tempfile

from flask import Flask, jsonify, request

from extract_pdf import extract

app = Flask(__name__)


@app.get("/health")
def health():
    return jsonify({"ok": True})


@app.post("/extract")
def extract_handler():
    upload = request.files.get("file")
    if upload is None:
        return jsonify({"text": "", "extractor": "python-pymupdf", "error": "missing file"}), 400

    fd, path = tempfile.mkstemp(suffix=".pdf")
    os.close(fd)
    try:
        upload.save(path)
        return jsonify(extract(path))
    except Exception as exc:  # noqa: BLE001
        return jsonify({"text": "", "extractor": "python-pymupdf", "error": str(exc)}), 500
    finally:
        os.unlink(path)