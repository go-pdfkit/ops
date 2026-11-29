package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-images/ocr/lstm"
)

func ocrLine() *Workflow { return line(N("mid", "OCRNode")) }

// OCRMaxPixels bounds the page an OCRNode draws, which a workflow cannot say
// itself: a page that cannot fit even at 36 DPI is refused, not drawn.
func TestOCRNodeHonoursOCRMaxPixels(t *testing.T) {
	// 100 x 200 points is 50 x 100 pixels at 36 DPI: 5000, over 1000.
	_, err := run(t, ocrLine(), one(t, 1), Options{Recognizer: &lstm.Recognizer{}, OCRMaxPixels: 1000})
	if err == nil || !strings.Contains(err.Error(), "even at 36 DPI") {
		t.Fatalf("a page over the pixel limit: %v", err)
	}
}

// Options.Timeout is a deadline for the whole run.
func TestRunTimeoutIsADeadline(t *testing.T) {
	start := time.Now()
	_, err := run(t, ocrLine(), one(t, 1), Options{Recognizer: &lstm.Recognizer{}, Timeout: time.Nanosecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a run past its deadline: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestRunRefusesANegativeOCRBound(t *testing.T) {
	if _, err := run(t, ocrLine(), one(t, 1), Options{Recognizer: &lstm.Recognizer{}, OCRMaxPixels: -1}); err == nil {
		t.Error("a negative OCRMaxPixels was accepted")
	}
	if _, err := run(t, ocrLine(), one(t, 1), Options{Timeout: -1}); err == nil {
		t.Error("a negative Timeout was accepted")
	}
}
