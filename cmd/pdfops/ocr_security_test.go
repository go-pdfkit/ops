package main

import (
	"bytes"
	stdcontext "context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-pdfkit/reader"
)

// heavyScan is one page of 400 full-page fills: drawing is its whole cost.
func heavyScan(t *testing.T) string {
	t.Helper()
	var c bytes.Buffer
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&c, "%d g 0 0 612 792 re f\n", i%2)
	}
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	stream := wr.Add(&reader.Stream{Dict: reader.Dict{}, Raw: c.Bytes()})
	page := wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef, "Contents": stream,
		"Resources": reader.Dict{}, "MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(612), reader.Integer(792)}})
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page}, "Count": reader.Integer(1)})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return writeTemp(t, "heavy.pdf", string(out))
}

// The whole run has a deadline of its own.
func TestOCRTotalTimeoutEndsTheRun(t *testing.T) {
	model := modelFile(t)
	in := heavyScan(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	start := time.Now()
	code, _, msg := exec("ocr", "-model", model, "-total-timeout", "200ms", in, out)
	if code == 0 {
		t.Fatalf("a run past its deadline succeeded: %s", msg)
	}
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("took %v for a 200ms deadline", took)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a run that timed out wrote an output")
	}
}

// An interrupt cancels the run.
func TestOCRInterruptCancelsTheRun(t *testing.T) {
	model := modelFile(t)
	old := interruptContext
	t.Cleanup(func() { interruptContext = old })
	interruptContext = func() (stdcontext.Context, stdcontext.CancelFunc) {
		ctx, cancel := stdcontext.WithCancel(stdcontext.Background())
		cancel()
		return ctx, cancel
	}
	out := filepath.Join(t.TempDir(), "out.pdf")
	code, _, msg := exec("ocr", "-model", model, scanFixture(t), out)
	if code == 0 || !strings.Contains(msg, "canceled") {
		t.Errorf("an interrupted run: %d %q", code, msg)
	}
}

func TestOCRFlagBoundsAreRefusedBeforeTheModelIsRead(t *testing.T) {
	in := scanFixture(t)
	out := filepath.Join(t.TempDir(), "out.pdf")
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"max-pixels over the ceiling": {[]string{"-max-pixels", "268435457"}, "at most"},
		"max-pixels negative":         {[]string{"-max-pixels", "-1"}, "negative"},
	} {
		// The model does not exist: the flag must be refused first.
		args := append([]string{"ocr", "-model", filepath.Join(t.TempDir(), "none")}, tc.args...)
		code, _, msg := exec(append(args, in, out)...)
		if code == 0 || !strings.Contains(msg, tc.want) {
			t.Errorf("%s: code %d: %q, want %q", name, code, msg, tc.want)
		}
	}
}
