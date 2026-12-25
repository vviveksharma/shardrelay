package workers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// Extraction metadata labels stored with each chunk.
const (
	ExtractorPDFToText = "pdftotext"
	ExtractorPyMuPDF   = "python-pymupdf"
	ExtractorOCRPython = "python-ocr"
)

// ErrTextUnusable means every extractor produced empty or garbled text.
var ErrTextUnusable = errors.New("extracted text is unusable")

// minNonWhitespaceChars is the shortest usable document text.
const minNonWhitespaceChars = 20

// maxBadRuneRatio is the largest tolerated share of punctuation/symbol/control runes.
const maxBadRuneRatio = 0.15

// maxControlRuneRatio is the largest tolerated share of control/replacement runes.
const maxControlRuneRatio = 0.02

// LooksGarbled reports whether text is empty, too short, contains control or
// replacement bytes, or has too many non-word runes (shifted glyph mappings).
func LooksGarbled(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return true
	}

	nonSpace, good, bad, control := 0, 0, 0, 0
	for _, r := range trimmed {
		if r == '\x00' {
			return true
		}
		if unicode.IsSpace(r) {
			continue
		}
		nonSpace++
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			continue
		case r == '\uFFFD' || (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'):
			control++
			bad++
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			good++
		default:
			bad++
		}
	}

	if nonSpace < minNonWhitespaceChars {
		return true
	}
	if float64(control)/float64(nonSpace) > maxControlRuneRatio {
		return true
	}
	if good == 0 {
		return true
	}
	return float64(bad)/float64(nonSpace) > maxBadRuneRatio
}

// StripNullBytes removes NUL bytes from extracted text.
func StripNullBytes(text string) string {
	return strings.ReplaceAll(text, "\x00", "")
}

// ExtractConfig holds binary paths, timeouts and the optional sidecar URL.
type ExtractConfig struct {
	PDFToTextBin     string
	PDFToTextTimeout time.Duration
	PythonPath       string
	PythonScript     string
	PythonTimeout    time.Duration
	SidecarURL       string
	HTTPClient       *http.Client
}

// DefaultExtractConfig reads the extractor settings from the environment.
func DefaultExtractConfig() ExtractConfig {
	return ExtractConfig{
		PDFToTextBin:     envOr("PDFTOTEXT_BIN", "pdftotext"),
		PDFToTextTimeout: envDurationOr("PDFTOTEXT_TIMEOUT", 60*time.Second),
		PythonPath:       envOr("PYTHON_PATH", "python3"),
		PythonScript:     envOr("PYTHON_EXTRACTOR_SCRIPT", "scripts/extract_pdf.py"),
		PythonTimeout:    envDurationOr("PYTHON_EXTRACTOR_TIMEOUT", 120*time.Second),
		SidecarURL:       strings.TrimSpace(os.Getenv("PDF_EXTRACTOR_URL")),
		HTTPClient:       &http.Client{Timeout: 150 * time.Second},
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envDurationOr(key string, fallback time.Duration) time.Duration {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return fallback
}

// ExtractionResult is clean text plus the extractor label that produced it.
type ExtractionResult struct {
	Text      string
	Extractor string
}

// commandRunner runs one subprocess; it is replaceable in tests.
type commandRunner func(ctx context.Context, name string, args ...string) ([]byte, error)

func execRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// Extractor tries pdftotext first, then the Python fallback or HTTP sidecar.
type Extractor struct {
	cfg  ExtractConfig
	run  commandRunner
	http *http.Client
}

// NewExtractor builds an extractor with the given config.
func NewExtractor(cfg ExtractConfig) *Extractor {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 150 * time.Second}
	}
	return &Extractor{cfg: cfg, run: execRunner, http: httpClient}
}

type pythonResult struct {
	Text      string `json:"text"`
	Extractor string `json:"extractor"`
	Error     string `json:"error"`
}

// Extract returns clean text from pdfPath or ErrTextUnusable.
func (e *Extractor) Extract(ctx context.Context, pdfPath string) (ExtractionResult, error) {
	pdftotextReason := "pdftotext failed"
	if text, err := e.runPDFToText(ctx, pdfPath); err == nil {
		text = StripNullBytes(text)
		if !LooksGarbled(text) {
			return ExtractionResult{Text: text, Extractor: ExtractorPDFToText}, nil
		}
		pdftotextReason = "pdftotext output garbled or empty"
	}

	var res ExtractionResult
	var pyErr error
	if e.cfg.SidecarURL != "" {
		res, pyErr = e.runSidecar(ctx, pdfPath)
	} else {
		res, pyErr = e.runPython(ctx, pdfPath)
	}
	if pyErr != nil {
		return ExtractionResult{}, fmt.Errorf("%w: %s; python fallback failed: %v", ErrTextUnusable, pdftotextReason, pyErr)
	}

	res.Text = StripNullBytes(res.Text)
	if LooksGarbled(res.Text) {
		return ExtractionResult{}, fmt.Errorf("%w: %s; %s output still garbled or empty", ErrTextUnusable, pdftotextReason, res.Extractor)
	}
	if res.Extractor == "" {
		res.Extractor = ExtractorPyMuPDF
	}
	return res, nil
}

func (e *Extractor) runPDFToText(ctx context.Context, pdfPath string) (string, error) {
	timeout := e.cfg.PDFToTextTimeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := e.run(cctx, e.cfg.PDFToTextBin, "-enc", "UTF-8", pdfPath, "-")
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (e *Extractor) runPython(ctx context.Context, pdfPath string) (ExtractionResult, error) {
	timeout := e.cfg.PythonTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := e.run(cctx, e.cfg.PythonPath, e.cfg.PythonScript, pdfPath)
	if err != nil {
		return ExtractionResult{}, err
	}
	return parsePythonOutput(out)
}

func parsePythonOutput(out []byte) (ExtractionResult, error) {
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return ExtractionResult{}, nil
	}
	var parsed pythonResult
	if err := json.Unmarshal(trimmed, &parsed); err == nil && (parsed.Text != "" || parsed.Error != "" || parsed.Extractor != "") {
		if parsed.Error != "" {
			return ExtractionResult{}, errors.New(parsed.Error)
		}
		return ExtractionResult{Text: parsed.Text, Extractor: parsed.Extractor}, nil
	}
	// Plain-text sidecar or helper output.
	return ExtractionResult{Text: string(trimmed), Extractor: ExtractorPyMuPDF}, nil
}

func (e *Extractor) runSidecar(ctx context.Context, pdfPath string) (ExtractionResult, error) {
	timeout := e.cfg.PythonTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	f, err := os.Open(pdfPath)
	if err != nil {
		return ExtractionResult{}, err
	}
	defer f.Close()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "document.pdf")
	if err != nil {
		return ExtractionResult{}, err
	}
	if _, err := io.Copy(part, f); err != nil {
		return ExtractionResult{}, err
	}
	if err := mw.Close(); err != nil {
		return ExtractionResult{}, err
	}

	req, err := http.NewRequestWithContext(cctx, http.MethodPost, e.cfg.SidecarURL, &body)
	if err != nil {
		return ExtractionResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := e.http.Do(req)
	if err != nil {
		return ExtractionResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return ExtractionResult{}, fmt.Errorf("sidecar returned %s: %s", resp.Status, strings.TrimSpace(string(snippet)))
	}
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return ExtractionResult{}, err
	}
	return parsePythonOutput(out)
}
