#!/usr/bin/env python3
"""Extract text from a PDF with PyMuPDF, with an OCR fallback per page.

Usage: extract_pdf.py <pdf_path>
Prints JSON: {"text": "...", "extractor": "python-pymupdf" | "python-ocr"}
"""
import json
import sys

MIN_ALNUM_RATIO = 0.65


def looks_garbled(text: str) -> bool:
    stripped = text.strip()
    if len("".join(stripped.split())) < 20:
        return True
    if "\x00" in text or "\ufffd" in text:
        return True
    good = 0
    bad = 0
    for ch in stripped:
        if ch.isspace():
            continue
        if ch.isalnum():
            good += 1
        else:
            bad += 1
    if good == 0:
        return True
    return (bad / (good + bad)) > (1.0 - MIN_ALNUM_RATIO)


def ocr_page(page) -> str:
    try:
        import pytesseract  # type: ignore
    except Exception:
        return ""
    try:
        pix = page.get_pixmap(dpi=200)
        import io
        from PIL import Image  # type: ignore

        img = Image.open(io.BytesIO(pix.tobytes("png")))
        return pytesseract.image_to_string(img)
    except Exception:
        return ""


def extract(path: str):
    import fitz  # type: ignore

    doc = fitz.open(path)
    parts = []
    used_ocr = False
    try:
        for page in doc:
            text = page.get_text("text") or ""
            if looks_garbled(text):
                ocr_text = ocr_page(page)
                if ocr_text and not looks_garbled(ocr_text):
                    text = ocr_text
                    used_ocr = True
            parts.append(text.strip())
    finally:
        doc.close()
    text = "\n\n".join(p for p in parts if p)
    extractor = "python-ocr" if used_ocr else "python-pymupdf"
    return {"text": text, "extractor": extractor}


def main():
    if len(sys.argv) < 2:
        print(json.dumps({"text": "", "extractor": "python-pymupdf", "error": "missing pdf path"}))
        sys.exit(2)
    try:
        result = extract(sys.argv[1])
    except Exception as exc:  # noqa: BLE001
        print(json.dumps({"text": "", "extractor": "python-pymupdf", "error": str(exc)}))
        sys.exit(1)
    print(json.dumps(result))


if __name__ == "__main__":
    main()
