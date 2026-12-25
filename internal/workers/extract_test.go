package workers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	applogger "github.com/vviveksharma/shardrelay/internal/logger"
	"github.com/vviveksharma/shardrelay/internal/mocks"
)

const cleanText = "This is a clean document with enough readable words to pass all extraction checks. It has multiple sentences."

var testDocID = "11111111-1111-1111-1111-111111111111"

func TestLooksGarbled(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"empty", "   \n\t ", true},
		{"too short", "hello world", true},
		{"null byte", strings.Repeat("clean words here ", 5) + "\x00", true},
		{"replacement chars", strings.Repeat("\uFFFD", 40), true},
		{"shifted glyphs", "!@#$%^&*()_+[]{}|;:'\",.<>/?`~!@#$%^&*()_+[]{}|;:'\",.<>/?`~", true},
		{"clean", cleanText, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LooksGarbled(tc.text); got != tc.want {
				t.Fatalf("LooksGarbled(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestExtractCleanPDFToTextSkipsPython(t *testing.T) {
	var calls []string
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext", PythonPath: "python3", PythonScript: "script.py"})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, name)
		if name == "pdftotext" {
			return []byte(cleanText), nil
		}
		t.Fatalf("python fallback must not be called")
		return nil, nil
	}

	res, err := ex.Extract(context.Background(), "doc.pdf")
	if err != nil {
		t.Fatalf("Extract error: %v", err)
	}
	if res.Extractor != ExtractorPDFToText {
		t.Fatalf("extractor = %q, want %q", res.Extractor, ExtractorPDFToText)
	}
	if strings.TrimSpace(res.Text) != cleanText {
		t.Fatalf("unexpected text: %q", res.Text)
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 command call, got %v", calls)
	}
}

func TestExtractGarbledPDFToTextFallsBackToPython(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
	}{
		{"garbled", "!@#$%^&*()_+[]{}|;:'\",.<>/?`~!@#$%^&*()_+[]{}|;:'\",.<>/?`~"},
		{"empty", "   \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext", PythonPath: "python3", PythonScript: "script.py"})
			ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				calls = append(calls, name)
				if name == "pdftotext" {
					return []byte(tc.output), nil
				}
				out, _ := json.Marshal(pythonResult{Text: cleanText, Extractor: ExtractorPyMuPDF})
				return out, nil
			}

			res, err := ex.Extract(context.Background(), "doc.pdf")
			if err != nil {
				t.Fatalf("Extract error: %v", err)
			}
			if res.Extractor != ExtractorPyMuPDF {
				t.Fatalf("extractor = %q, want %q", res.Extractor, ExtractorPyMuPDF)
			}
			if len(calls) != 2 || calls[0] != "pdftotext" || calls[1] != "python3" {
				t.Fatalf("unexpected call sequence: %v", calls)
			}
		})
	}
}

func TestExtractStillGarbledReturnsErrTextUnusable(t *testing.T) {
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext", PythonPath: "python3", PythonScript: "script.py"})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out, _ := json.Marshal(pythonResult{Text: "!!!???###", Extractor: ExtractorOCRPython})
		return out, nil
	}

	_, err := ex.Extract(context.Background(), "doc.pdf")
	if !errors.Is(err, ErrTextUnusable) {
		t.Fatalf("expected ErrTextUnusable, got %v", err)
	}
}

func nopLogger() *applogger.Logger { return applogger.Nop() }

func TestIngestGarbledDocumentQuarantined(t *testing.T) {
	repo := &mocks.MockRepository{}
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext", PythonPath: "python3", PythonScript: "script.py"})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		out, _ := json.Marshal(pythonResult{Text: "", Extractor: ExtractorPyMuPDF})
		return out, nil
	}
	embedCalls := 0
	w := &RAGWorker{
		docsRepoLayer: repo,
		log:           nopLogger(),
		extractor:     ex,
		embedFn: func(ctx context.Context, texts []string) ([][]float32, error) {
			embedCalls++
			return nil, nil
		},
	}

	quarantined, err := w.ingestDocument(context.Background(), testDocID, "bad.pdf", []byte("%PDF-1.4"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !quarantined {
		t.Fatalf("expected document to be quarantined")
	}
	if repo.SaveCalls != 0 {
		t.Fatalf("garbled document must not be saved, SaveCalls=%d", repo.SaveCalls)
	}
	if embedCalls != 0 {
		t.Fatalf("garbled document must not be embedded, embedCalls=%d", embedCalls)
	}
	if repo.LastNeedsReviewDocID != testDocID {
		t.Fatalf("expected needs_review for %s, got %q", testDocID, repo.LastNeedsReviewDocID)
	}
}

func TestIngestCleanDocumentStoresMetadataExtractor(t *testing.T) {
	repo := &mocks.MockRepository{}
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext"})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte(cleanText), nil
	}
	w := &RAGWorker{
		docsRepoLayer: repo,
		log:           nopLogger(),
		extractor:     ex,
		embedFn: func(ctx context.Context, texts []string) ([][]float32, error) {
			out := make([][]float32, len(texts))
			for i := range out {
				out[i] = []float32{0.1, 0.2}
			}
			return out, nil
		},
	}

	quarantined, err := w.ingestDocument(context.Background(), testDocID, "good.pdf", []byte("%PDF"))
	if err != nil || quarantined {
		t.Fatalf("ingest failed: quarantined=%v err=%v", quarantined, err)
	}
	if repo.SaveCalls != 1 || len(repo.LastSavedChunks) == 0 {
		t.Fatalf("expected chunks saved, calls=%d", repo.SaveCalls)
	}
	for _, ch := range repo.LastSavedChunks {
		if ch.DocID != testDocID {
			t.Fatalf("chunk doc_id = %q, want %q", ch.DocID, testDocID)
		}
		var meta map[string]any
		if err := json.Unmarshal(ch.Metadata, &meta); err != nil {
			t.Fatalf("bad metadata: %v", err)
		}
		if meta["extractor"] != ExtractorPDFToText {
			t.Fatalf("metadata extractor = %v, want %q", meta["extractor"], ExtractorPDFToText)
		}
		if meta["doc_id"] != testDocID {
			t.Fatalf("metadata doc_id = %v, want %q", meta["doc_id"], testDocID)
		}
	}
}

func TestReingestDocumentReplacesChunksWithSameDocID(t *testing.T) {
	repo := &mocks.MockRepository{
		GetByDocIDFn: func(ctx context.Context, docID string) (*dbmodels.Document, error) {
			return &dbmodels.Document{
				DocID:    docID,
				Filename: "good.pdf",
				S3Key:    "uploads/" + docID + "/good.pdf",
			}, nil
		},
	}
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext"})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte(cleanText), nil
	}
	w := &RAGWorker{
		docsRepoLayer: repo,
		log:           nopLogger(),
		extractor:     ex,
		downloadFn: func(ctx context.Context, key string) ([]byte, error) {
			return []byte("%PDF"), nil
		},
		embedFn: func(ctx context.Context, texts []string) ([][]float32, error) {
			out := make([][]float32, len(texts))
			for i := range out {
				out[i] = []float32{0.3, 0.4}
			}
			return out, nil
		},
	}

	if err := w.ReingestDocument(context.Background(), testDocID); err != nil {
		t.Fatalf("ReingestDocument error: %v", err)
	}
	if repo.SaveCalls != 1 || repo.LastSavedDocID != testDocID {
		t.Fatalf("expected SaveIndexedDocument for %s", testDocID)
	}
	for _, ch := range repo.LastSavedChunks {
		if ch.DocID != testDocID {
			t.Fatalf("chunk doc_id = %q, want %q", ch.DocID, testDocID)
		}
	}
}

func TestReingestRejectsInvalidDocID(t *testing.T) {
	w := &RAGWorker{docsRepoLayer: &mocks.MockRepository{}, log: nopLogger()}
	err := w.ReingestDocument(context.Background(), "not-a-uuid")
	if err == nil || !strings.Contains(err.Error(), "invalid doc_id") {
		t.Fatalf("expected invalid doc_id error, got %v", err)
	}
}

func TestPythonScriptExists(t *testing.T) {
	// Guard the default script path used in production.
	path := filepath.Join("..", "..", "scripts", "extract_pdf.py")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("missing python extractor script at %s: %v", path, err)
	}
}

func TestExtractTimeoutCancelsCommand(t *testing.T) {
	ex := NewExtractor(ExtractConfig{PDFToTextBin: "pdftotext", PDFToTextTimeout: time.Millisecond, PythonTimeout: time.Millisecond})
	ex.run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
			return []byte(cleanText), nil
		}
	}
	res, err := ex.Extract(context.Background(), "doc.pdf")
	if err == nil {
		t.Fatalf("expected timeout fallback failure, got %+v", res)
	}
}
