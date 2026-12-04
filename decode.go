package ops

import "github.com/go-pdfkit/reader"

// decodeWithin decodes a stream of src under the document's budget, and refuses
// to produce more than limit bytes from any one filter of its chain. A caller
// that keeps what it decodes passes what it has left of its own bound, so the
// refusal comes in flight, before the bytes are made, and not once they are
// held. A limit under one byte is no room at all and is refused with
// reader.ErrOverBudget without decoding anything.
func decodeWithin(src *reader.Document, s *reader.Stream, limit int64) ([]byte, reader.Name, error) {
	if limit < 1 {
		return nil, "", reader.ErrOverBudget
	}
	b := src.DecodeBudget()
	if b.Limit < 1 || limit < b.Limit {
		b.Limit = limit
	}
	return reader.DecodeBudgeted(s.Dict, s.Raw, src.Get, b)
}
