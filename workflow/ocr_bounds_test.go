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
	// A nanosecond is spent before the first node starts, on any machine and at
	// any load, so the run ends on its deadline whatever the clock does. No
	// wall-clock bound is asserted: how long a loaded machine takes to say so
	// is not what the deadline promises, and measuring it made this test fail
	// under load.
	_, err := run(t, ocrLine(), one(t, 1), Options{Recognizer: &lstm.Recognizer{}, Timeout: time.Nanosecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a run past its deadline: %v", err)
	}
}

// A DeskewNode draws every page, so it is inside the run's deadline too.
func TestDeskewNodeHonoursTheRunTimeout(t *testing.T) {
	_, err := run(t, line(N("mid", "DeskewNode")), one(t, 3), Options{Timeout: time.Nanosecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a deskew past the run's deadline: %v", err)
	}
}

func TestRunRefusesANegativeOCRBound(t *testing.T) {
	for name, opt := range map[string]Options{
		"OCRMaxPixels": {OCRMaxPixels: -1},
		"Timeout":      {Timeout: -1},
	} {
		if _, err := run(t, ocrLine(), one(t, 1), opt); err == nil || !strings.Contains(err.Error(), "cannot be negative") {
			t.Errorf("a negative %s: %v", name, err)
		}
	}
}
