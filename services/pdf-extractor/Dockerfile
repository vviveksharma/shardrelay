FROM python:3.12-slim

RUN apt-get update \
  && apt-get install -y --no-install-recommends tesseract-ocr \
  && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY services/pdf-extractor/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY scripts/extract_pdf.py .
COPY services/pdf-extractor/app.py .

EXPOSE 8000
CMD ["python", "-m", "flask", "--app", "app", "run", "--host", "0.0.0.0", "--port", "8000"]