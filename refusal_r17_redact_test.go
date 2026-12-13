package ops

import (
	"bytes"
	"compress/zlib"
	"testing"

	"github.com/go-pdfkit/reader"
)

func r17Deflate(b []byte) []byte {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(b)
	zw.Close()
	return z.Bytes()
}

// r17PaddedPicture: one page painting a 64x64 gray picture (every sample 0xAA)
// through a flate content stream padded with `pad` spaces.
func r17PaddedPicture(t *testing.T, pad int) []byte {
	t.Helper()
	return r17Picture(t, pad, true)
}

// r17Picture is r17PaddedPicture with the content stream Flate-compressed or
// stored as it is. A stored stream costs the reader's decode budget nothing,
// so a test that refuses every decode refuses the PICTURE only, and the one
// thing standing between the redaction and a leak is the write's fail-closed.
func r17Picture(t *testing.T, pad int, flateContent bool) []byte {
	t.Helper()
	wr := reader.NewWriter("1.7")
	pagesRef := wr.Reserve()
	im := wr.Add(&reader.Stream{Dict: reader.Dict{"Type": reader.Name("XObject"),
		"Subtype": reader.Name("Image"), "Width": reader.Integer(64), "Height": reader.Integer(64),
		"BitsPerComponent": reader.Integer(8), "ColorSpace": reader.Name("DeviceGray"),
		"Filter": reader.Name("FlateDecode")}, Raw: r17Deflate(bytes.Repeat([]byte{0xAA}, 64*64))})
	body := append([]byte("q 200 0 0 200 0 0 cm /Im1 Do Q\n"), bytes.Repeat([]byte(" "), pad)...)
	contents := &reader.Stream{Dict: reader.Dict{}, Raw: body}
	if flateContent {
		contents = &reader.Stream{Dict: reader.Dict{"Filter": reader.Name("FlateDecode")}, Raw: r17Deflate(body)}
	}
	page := wr.Add(reader.Dict{"Type": reader.Name("Page"), "Parent": pagesRef,
		"Resources": reader.Dict{"XObject": reader.Dict{"Im1": im}},
		"Contents":  wr.Add(contents)})
	wr.Put(pagesRef, reader.Dict{"Type": reader.Name("Pages"), "Kids": reader.Array{page},
		"Count":    reader.Integer(1),
		"MediaBox": reader.Array{reader.Integer(0), reader.Integer(0), reader.Integer(200), reader.Integer(200)}})
	root := wr.Add(reader.Dict{"Type": reader.Name("Catalog"), "Pages": pagesRef})
	out, err := wr.Finish(reader.Dict{"Root": root})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// r17Samples counts the original picture samples that survive in out.
func r17Samples(t *testing.T, out []byte) (int, error) {
	t.Helper()
	rd, err := reader.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	images, ierr := extractImages(rd, 1)
	kept := 0
	for _, im := range images {
		kept += bytes.Count(im.Data, []byte{0xAA})
	}
	return kept, ierr
}

// ⛔ CONFIDENTIALITY. A redacted picture is written blanked or not at all. When
// the write cannot plan the picture (the reader refuses), the answer is an
// error; it is never the original samples with err=nil.
func TestZZR17RedactedPictureSweep(t *testing.T) {
	leaked, clean, refused := 0, 0, 0
	for pad := 0; pad <= 9<<20; pad += 512 << 10 {
		file := r17PaddedPicture(t, pad)
		d, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		if rerr := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 200, 200)}}); rerr != nil {
			refused++
			continue
		}
		out, werr := d.Bytes()
		if werr != nil {
			refused++
			continue
		}
		kept, ierr := r17Samples(t, out)
		if kept > 0 || ierr != nil {
			leaked++
			t.Errorf("pad=%d: written with err=nil and %d original samples (images err=%v)", pad, kept, ierr)
			continue
		}
		clean++
	}
	if leaked != 0 || clean == 0 {
		t.Fatalf("clean=%d refused=%d LEAKED=%d", clean, refused, leaked)
	}
}

// refuseAll makes the reader refuse every stream a document decodes, the
// deterministic stand-in for "the budget ran out".
func refuseAll(d *Doc) {
	for _, p := range d.pages {
		if p.src != nil {
			p.src.SetDecodeBudget(reader.DecodeBudget{Limit: 1})
		}
	}
}

// The deterministic form of the sweep: Redact succeeds, THEN the reader refuses
// every decode. The write must fail closed, with no output at all.
//
// ⛔ THE CONTENT STREAM IS STORED, NOT FLATE: with a Flate one, refusing every
// decode also refuses the content, the redaction fails there, and the test
// passed with the picture's own fail-closed (write.go, plannedImages) deleted.
func TestZZR17RedactedPictureFailsClosedAtTheWrite(t *testing.T) {
	d, err := Open(r17Picture(t, 0, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 200, 200)}}); err != nil {
		t.Fatal(err)
	}
	refuseAll(d)
	out, werr := d.Bytes()
	if werr == nil {
		// Measured in the BYTES: extractImages is refused too, under refuseAll,
		// and counts nothing in a picture it cannot decode.
		// Nothing can be blanked that cannot be decoded, so the only right answer
		// to a reader that refuses the picture is no file at all.
		raw, inflated := r18Holds(out, string(bytes.Repeat([]byte{0xAA}, 64)))
		t.Fatalf("a redacted picture the reader refuses was written with err=nil (original samples: raw=%v inflated=%v)", raw, inflated)
	} else if out != nil {
		t.Errorf("%d bytes were returned beside the error", len(out))
	}
	// And the same document under the shipped budget writes blanked.
	d2, err := Open(r17PaddedPicture(t, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := d2.Redact(Redaction{Page: 1, Quads: []Quad{QuadOf(0, 0, 200, 200)}}); err != nil {
		t.Fatal(err)
	}
	out, err = d2.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if kept, _ := r17Samples(t, out); kept != 0 {
		t.Errorf("%d original samples survived the redaction", kept)
	}
}
