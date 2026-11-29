package workflow

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/go-images/ocr/lstm"
	"github.com/go-pdfkit/ops"
)

// File is a PDF going into or coming out of a run.
type File struct {
	Name string
	Data []byte
}

// Options bound a run and carry what a workflow file must not hold.
type Options struct {
	// Secrets are the passwords nodes need, by node id and control name
	// ("password" for an input, "userPassword" and "ownerPassword" for
	// Encrypt). The id "*" applies to every node that has no entry of its own
	// for that name.
	Secrets map[string]map[string]string

	// MaxPages bounds the pages the whole run may produce, counted per node
	// output, so a Poster feeding a Poster cannot multiply without end.
	// Zero means DefaultMaxPages.
	MaxPages int
	// MaxInputBytes and MaxOutputBytes bound the bytes read in and written
	// out. Zero means DefaultMaxBytes.
	MaxInputBytes  int
	MaxOutputBytes int

	// Recognizer is the OCR model for an OCRNode. A workflow file cannot make a
	// run fetch one, so a run without it fails at the first OCRNode.
	Recognizer *lstm.Recognizer

	// OCRMaxPixels bounds one page an OCRNode draws (ops.OCROptions.MaxPixels).
	// Zero means that option's own default, sixteen million.
	OCRMaxPixels int

	// Timeout is a deadline for the whole run, drawing and reading included: a
	// caller that is a server or a browser tab says how long a file may keep it.
	// Zero means none beyond the context's own.
	Timeout time.Duration
}

// The default bounds of a run.
const (
	DefaultMaxPages = 20000
	DefaultMaxBytes = 512 << 20
)

// Status is how a node ended.
type Status string

// A node is idle until it runs, then completed or error; a node that cannot
// reach an output stays idle. (BentoPDF's own node states.)
const (
	Idle      Status = "idle"
	Completed Status = "completed"
	Failed    Status = "error"
)

// Result is what a run produced.
type Result struct {
	Files  []File
	Status map[string]Status // by node id
	Issues []Issue           // what Check had to say that was not an error
}

// NodeError is the failure of one node. The run stops there.
type NodeError struct {
	ID, Type, Label string
	Err             error
}

func (e *NodeError) Error() string {
	return fmt.Sprintf("%s (node %q): %v", e.Label, e.ID, e.Err)
}

func (e *NodeError) Unwrap() error { return e.Err }

// ErrRefused is wrapped by the error of a workflow Check found wrong.
var ErrRefused = errors.New("workflow: refused")

// ErrBudget is wrapped by the error of a run that went over a bound.
var ErrBudget = errors.New("workflow: over budget")

// state is the work a run has done, against its bounds.
type state struct {
	maxPages, maxIn, maxOut int
	pages, in, out          int
	// pending is what the running node has reserved so far: a node fed several
	// documents reserves for each, and the sum must fit.
	pending int
}

func (s *state) budget(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBudget, fmt.Sprintf(format, a...))
}

// Every comparison below is written n > max-used, never used+n > max, so that
// a sum cannot wrap on a 32-bit int.

// input charges bytes read.
func (s *state) input(n int) error {
	if n < 0 || n > s.maxIn-s.in {
		return s.budget("more than %d bytes of input", s.maxIn)
	}
	s.in += n
	return nil
}

// output charges bytes written.
func (s *state) output(n int) error {
	if n < 0 || n > s.maxOut-s.out {
		return s.budget("more than %d bytes of output", s.maxOut)
	}
	s.out += n
	return nil
}

// room is the pages the running node may still make.
func (s *state) room() int {
	r := s.maxPages - s.pages - s.pending
	if r < 0 {
		return 0
	}
	return r
}

// check refuses, before the work is done, pages*times pages that would not
// fit in what is left. It reserves nothing.
func (s *state) check(pages, times int) error {
	if pages < 0 || times < 1 || pages > s.room()/times {
		return s.budget("this node would make more than the %d pages allowed in all", s.maxPages)
	}
	return nil
}

// reserve is check, and keeps the pages for the running node: the next
// reserve of the same node sees what this one took.
func (s *state) reserve(pages, times int) error {
	if err := s.check(pages, times); err != nil {
		return err
	}
	s.pending += pages * times
	return nil
}

// charge counts the pages a node produced, and ends its reservation.
func (s *state) charge(n int) error {
	s.pending = 0
	if n < 0 || n > s.maxPages-s.pages {
		return s.budget("more than %d pages in all", s.maxPages)
	}
	s.pages += n
	return nil
}

func orDefault(n, d int) int {
	if n <= 0 {
		return d
	}
	return n
}

// Run checks the workflow and runs it. inputs gives the files of each input
// node by id. A refused workflow returns an error wrapping ErrRefused, naming
// every error; a failing node stops the run with a *NodeError and its Status
// is Failed in the Result returned beside it.
func Run(ctx context.Context, w *Workflow, inputs map[string][]File, opt Options) (*Result, error) {
	if opt.OCRMaxPixels < 0 || opt.Timeout < 0 {
		return nil, errors.New("workflow: OCRMaxPixels and Timeout cannot be negative")
	}
	if opt.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opt.Timeout)
		defer cancel()
	}
	issues := Check(w)
	if HasError(issues) {
		var msgs []string
		for _, i := range issues {
			if i.Level == Error {
				msgs = append(msgs, i.String())
			}
		}
		return nil, fmt.Errorf("%w: %s", ErrRefused, strings.Join(msgs, "; "))
	}
	g := graph{byID: map[string]int{}}
	for _, n := range w.Nodes {
		g.byID[n.ID] = len(g.nodes)
		g.nodes = append(g.nodes, n)
	}
	g.conns = w.Connections
	order, _ := g.order()
	reach := g.reaching()

	res := &Result{Status: map[string]Status{}, Issues: issues}
	for _, n := range g.nodes {
		res.Status[n.ID] = Idle
	}
	st := &state{
		maxPages: orDefault(opt.MaxPages, DefaultMaxPages),
		maxIn:    orDefault(opt.MaxInputBytes, DefaultMaxBytes),
		maxOut:   orDefault(opt.MaxOutputBytes, DefaultMaxBytes),
	}
	consumers := map[string]int{} // how many connections read each node
	for _, c := range g.conns {
		if reach[c.Target] {
			consumers[c.Source]++
		}
	}
	outs := map[string][]item{}
	for _, id := range order {
		if !reach[id] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		n := g.nodes[g.byID[id]]
		s := nodes[n.Type]
		in := map[string][]item{}
		for _, c := range g.conns {
			if c.Target != id {
				continue
			}
			got := outs[c.Source]
			if consumers[c.Source] > 1 && s.category != Output {
				// Another node reads this too, and this one will change what
				// it gets: it gets its own copy.
				var err error
				if got, err = clone(got, st); err != nil {
					return fail(res, n, s, err)
				}
			}
			in[c.TargetInput] = append(in[c.TargetInput], got...)
		}
		x := &exec{node: n, in: in, st: st, files: inputs[id], sec: secretsFor(opt.Secrets, id), res: res, ctx: ctx, rec: opt.Recognizer, ocrMaxPixels: opt.OCRMaxPixels}
		st.pending = 0
		made, err := s.run(x)
		if err == nil && s.category != Output {
			err = nonEmpty(made)
		}
		if err == nil {
			err = st.charge(pagesOf(made))
		}
		if err != nil {
			return fail(res, n, s, err)
		}
		outs[id] = made
		res.Status[id] = Completed
	}
	res.name()
	return res, nil
}

func fail(res *Result, n Node, s *spec, err error) (*Result, error) {
	res.Status[n.ID] = Failed
	return res, &NodeError{ID: n.ID, Type: n.Type, Label: s.label, Err: err}
}

// nonEmpty refuses what a node made when it is no document, or a document
// with no page: "even" on a one-page file selects nothing, and what follows
// would have nothing to work on. BentoPDF's nodes fail the same way, with
// "no PDF" or a page-count error, and a ZIP of nothing is no output.
func nonEmpty(items []item) error {
	if len(items) == 0 {
		return errors.New("the node made no document")
	}
	for _, it := range items {
		if it.doc.PageCount() == 0 {
			return fmt.Errorf("the node made a document with no pages (%s)", cleanName(it.name))
		}
	}
	return nil
}

func pagesOf(items []item) int {
	n := 0
	for _, it := range items {
		n += it.doc.PageCount()
	}
	return n
}

// clone copies documents by writing and reading them again, which is the one
// way a Doc is duplicated that shares nothing.
func clone(items []item, st *state) ([]item, error) {
	out := make([]item, len(items))
	for i, it := range items {
		if err := st.check(it.doc.PageCount(), 1); err != nil {
			return nil, err
		}
		b, err := it.doc.Bytes()
		if err == nil {
			err = st.input(len(b))
		}
		var d *ops.Doc
		if err == nil {
			d, err = ops.Open(b)
		}
		if err != nil {
			return nil, err
		}
		out[i] = item{it.name, d}
	}
	return out, nil
}

// secretsFor merges the "*" secrets under the node's own.
func secretsFor(all map[string]map[string]string, id string) map[string]string {
	m := map[string]string{}
	for k, v := range all["*"] {
		m[k] = v
	}
	for k, v := range all[id] {
		m[k] = v
	}
	return m
}

// Encode writes the outputs the way BentoPDF's Download does: the PDF itself
// when there is one, a ZIP of them when there are several. It reports whether
// what it wrote is a ZIP.
func (r *Result) Encode(w io.Writer) (zipped bool, err error) {
	switch len(r.Files) {
	case 0:
		return false, errors.New("workflow: the run produced no file")
	case 1:
		_, err = w.Write(r.Files[0].Data)
		return false, err
	}
	zw := zip.NewWriter(w)
	for _, f := range r.Files {
		if err == nil {
			var fw io.Writer
			if fw, err = zw.Create(f.Name); err == nil {
				_, err = fw.Write(f.Data)
			}
		}
	}
	if cerr := zw.Close(); err == nil {
		err = cerr
	}
	return true, err
}
