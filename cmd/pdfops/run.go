package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/go-pdfkit/extract"
	"github.com/go-pdfkit/ops"
	"github.com/go-pdfkit/reader"
)

// A command is one verb of the tool.
type command struct {
	name  string
	usage string
	about string
	run   func(c *context, args []string) error
}

// A context carries what every command needs: where to write, and the shared
// flags.
type context struct {
	out      io.Writer
	errOut   io.Writer
	password string
}

// commands lists the verbs in the order the help prints them.
var commands = []command{
	{"merge", "<out.pdf> <in.pdf> [in.pdf …]", "join files, in the order given", runMerge},
	{"workflow", "(check <wf.json> | nodes | run [-secrets <file.json>] [-model <file.traineddata> | -fetch-model] -o <out> <wf.json> <in.pdf> …)", "run a BentoPDF workflow file: a graph of these verbs", runWorkflow},
	{"select", "-pages <range> <in.pdf> <out.pdf>", "keep the pages a range names, in its order", runSelect},
	{"delete", "-pages <range> <in.pdf> <out.pdf>", "drop the pages a range names", runDelete},
	{"reverse", "<in.pdf> <out.pdf>", "put the pages in the opposite order", runReverse},
	{"rotate", "-pages <range> -by <degrees> <in.pdf> <out.pdf>", "turn pages by a multiple of ninety", runRotate},
	{"turn", "-pages <range> -by <degrees> <in.pdf> <out.pdf>", "turn pages by any angle, clockwise, growing the paper so no corner is cut off", runTurn},
	{"compare", "<earlier.pdf> <later.pdf>", "say what changed between two versions of a document", runCompare},
	{"crop", "-pages <range> -box <l,b,r,t> <in.pdf> <out.pdf>", "set the visible area, in points", runCrop},
	{"resize", "[-pages <range>] (-box <l,b,r,t> | -to <name> [-landscape]) <in.pdf> <out.pdf>", "set how big the pages are", runResize},
	{"move", "-from <page> -to <page> <in.pdf> <out.pdf>", "take a page out and put it back elsewhere", runMove},
	{"split", "-every <n> <in.pdf> <out-directory>", "cut into files of at most n pages", runSplit},
	{"nup", "-n <count> <in.pdf> <out.pdf>", "lay several pages on each sheet", runNUp},
	{"booklet", "<in.pdf> <out.pdf>", "order and lay out for saddle-stitch printing", runBooklet},
	{"interleave", "<out.pdf> <in.pdf> <in.pdf> [in.pdf …]", "take one page from each in turn", runInterleave},
	{"duplex", "[-split <n>] [-keep-backs] <in.pdf> <out.pdf>", "put a fronts-then-backs scan back in reading order", runDuplex},
	{"onepage", "<in.pdf> <out.pdf>", "put every page onto a single page", runOnePage},
	{"poster", "-across <n> -down <n> <in.pdf> <out.pdf>", "cut each page into tiles, to print larger than the paper", runPoster},
	{"divide", "-across <n> -down <n> <in.pdf> <out.pdf>", "cut each page into smaller pages of its own content", runDivide},
	{"deblank", "[-max-ink <fraction>] [-dpi <n>] [-list] <in.pdf> [out.pdf]", "find the pages that hold nothing, and drop them", runDeblank},
	{"deskew", "[-threshold <degrees>] [-dpi <n>] [-list] <in.pdf> [out.pdf]", "straighten the tilted pages of a scan", runDeskew},
	{"overlay", "-with <mark.pdf> <in.pdf> <out.pdf>", "draw another file over these pages", runOverlay},
	{"underlay", "-with <mark.pdf> <in.pdf> <out.pdf>", "draw another file beneath these pages", runUnderlay},
	{"blank", "-before <page> <in.pdf> <out.pdf>", "insert an empty page", runBlank},
	{"watermark", "-text <words> <in.pdf> <out.pdf>", "draw pale slanted text across the pages", runWatermark},
	{"number", "-format <text> <in.pdf> <out.pdf>", "write page numbers at the foot", runNumber},
	{"bates", "-prefix <text> -start <n> <in.pdf> <out.pdf>", "stamp a running serial, exhibit style", runBates},
	{"stamp", "-text <words> -at <place> <in.pdf> <out.pdf>", "draw a line of text where you say", runStamp},
	{"place", "-image <file> [-at <place> | -x <pt> -y <pt>] <in.pdf> <out.pdf>", "draw a picture where you say: a signature, a logo", runPlace},
	{"sign", "(-key <key.pem> -cert <cert.pem> | -p12 <file.p12> [-p12pass <password file>]) [-chain <file>] [-field <name>] [-reason <text>] [-visible x0,y0,x1,y1 [-image <file>] [-text <text>]] <in.pdf> <out.pdf>", "sign the document, as an update that leaves every earlier byte as it was", runSign},
	{"info", "<in.pdf>", "print what the file says about itself", runInfo},
	{"metadata", "(-set <Key=value> … | -clear) <in.pdf> <out.pdf>", "write what the file says about itself", runMetadata},
	{"version", "-set <version> <in.pdf> <out.pdf>", "set the PDF version the file declares", runVersion},
	{"repair", "[-check] <in.pdf> [out.pdf]", "rebuild a file whose structure is damaged, and say whether it was", runRepair},
	{"layers", "(-list | -show <name> | -hide <name> | -add <name> | -drop <name>) <in.pdf> [out.pdf]", "the optional content a viewer calls layers", runLayers},
	{"labels", "(-list | -clear | -rule <spec> …) <in.pdf> [out.pdf]", "set what a viewer shows in its toolbar: i, ii, iii then 1, 2, 3", runLabels},
	{"textcolour", "-to <#rrggbb> [-pages <range>] <in.pdf> <out.pdf>", "paint the text one colour, leaving the rest of the page alone", runTextColour},
	{"outlinetext", "[-pages <range>] <in.pdf> <out.pdf>", "write the text as vector paths, so no font is left (font to outline)", runOutlineText},
	{"ocrtext", "(-words <words.json> | -hocr <page.hocr>) [-page <n>] <in.pdf> <out.pdf>", "make a scan searchable: draw a recogniser's words over it, invisibly", runOCRText},
	{"ocr", "[-lang eng] [-dpi <n>] [-binarize] [-pages <range>] [-force] [-timeout <d>] [-quality fast|best | -model <file.traineddata>] [-fetch-model] <in.pdf> <out.pdf>", "read a scan and write it searchable: recognise the words and draw them over it, invisibly", runOCR},
	{"strip", "[-annotations] [-bookmarks] <in.pdf> <out.pdf>", "write the file without its metadata", runStrip},
	{"sanitize", "<in.pdf> <out.pdf>", "remove what runs rather than shows: scripts, launching, embedded files", runSanitize},
	{"outline", "(-drop | -from <toc.txt>) <in.pdf> <out.pdf>", "replace or remove the bookmarks", runOutline},
	{"contents", "-from <toc.txt> [-before <page>] [-title <words>] [-size <pt>] [-margin <pt>] [-bookmarks] <in.pdf> <out.pdf>", "write a printed table of contents as a page of the document", runContents},
	{"flatten", "<in.pdf> <out.pdf>", "draw the annotations into the page and drop them", runFlatten},
	{"compress", "<in.pdf> <out.pdf>", "pack the objects into compressed streams", runCompress},
	{"encrypt", "-user <password> [-owner <password>] [-allow <what>] [-aes128] <in.pdf> <out.pdf>", "protect the file with a password", runEncrypt},
	{"decrypt", "<in.pdf> <out.pdf>", "write the file without its protection", runDecrypt},
	{"permissions", "<in.pdf>", "say how the file is protected and what it allows", runPermissions},
	{"text", "[-pages <range>] [-layout] [-json] <in.pdf>", "read the text off the pages", runText},
	{"tables", "[-pages <range>] [-as csv|json|md] [-to <directory>] <in.pdf>", "find the grids the text lines up into", runTables},
	{"markdown", "[-pages <range>] [-json] <in.pdf>", "read the pages back as a document: headings, lists and tables", runMarkdown},
	{"word", "[-pages <range>] <in.pdf> <out.docx>", "write the pages back out as a Word document", runWord},
	{"excel", "[-pages <range>] <in.pdf> <out.xlsx>", "write the pages' tables out as a workbook", runExcel},
	{"html", "[-pages <range>] <in.pdf> <out.html>", "write the pages back out as a web page", runHTML},
	{"objects", "<in.pdf>", "write the object graph as JSON: what the file is made of", runObjects},
	{"fonts", "[-f <page>] [-l <page>] [-json | -set] <in.pdf | directory> …", "list the fonts the pages use, as poppler's pdffonts does", runFonts},
	{"images", "[-pages <range>] <in.pdf> <out-directory>", "write out the pictures the pages place", runImages},
	{"links", "[-pages <range>] <in.pdf>", "list the links the document carries and where each one leads", runLinks},
	{"attachments", "[-to <directory>] <in.pdf>", "list the files the document carries, or write them out", runAttachments},
	{"attach", "-file <path> [-as <name>] [-description <text>] <in.pdf> <out.pdf>", "carry a file inside the document", runAttach},
	{"detach", "-name <name> <in.pdf> <out.pdf>", "drop a file the document carries", runDetach},
	{"fields", "<in.pdf>", "list what a form asks for and what it holds", runFields},
	{"fill", "-set <name>=<value> [-set ...] <in.pdf> <out.pdf>", "fill in a form and save it", runFill},
	{"addfields", "-fields <description.json> <in.pdf> <out.pdf>", "put new form fields into a document", runAddFields},
	{"mark", "-area <page:x0,y0,x1,y1> [-and ...] [-as highlight|underline|strikeout|squiggly] [-colour r,g,b] [-note <text>] <in.pdf> <out.pdf>", "mark text over the pages, leaving what is drawn on them alone", runMark},
	{"xfa", "<in.pdf> <out.pdf>", "draw the form inside a file whose pages are a placeholder", runXFA},
}

// run is the whole program, so that the tests can drive it.
func run(args []string, out, errOut io.Writer) int {
	c := &context{out: out, errOut: errOut}
	rest, err := globalFlags(c, args, errOut)
	if err != nil {
		return usage(errOut, err)
	}
	if len(rest) == 0 {
		return usage(errOut, nil)
	}
	for _, cmd := range commands {
		if cmd.name != rest[0] {
			continue
		}
		if err := cmd.run(c, rest[1:]); err != nil {
			fmt.Fprintf(errOut, "pdfops %s: %v\n", cmd.name, err)
			return 1
		}
		return 0
	}
	return usage(errOut, fmt.Errorf("no such command %q", rest[0]))
}

// globalFlags reads the options every command shares.
func globalFlags(c *context, args []string, errOut io.Writer) ([]string, error) {
	fs := flag.NewFlagSet("pdfops", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.password, "password", "", "the password of an encrypted file")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	return fs.Args(), nil
}

// usage prints what the tool can do.
func usage(w io.Writer, err error) int {
	if err != nil {
		fmt.Fprintf(w, "pdfops: %v\n\n", err)
	}
	fmt.Fprintln(w, "pdfops — do something to a PDF you already have.")
	fmt.Fprint(w, "\nusage: pdfops [-password <password>] <command> [options]\n\n")
	width := 0
	for _, c := range commands {
		if len(c.name) > width {
			width = len(c.name)
		}
	}
	for _, c := range commands {
		fmt.Fprintf(w, "  %-*s  %s\n", width, c.name, c.about)
		fmt.Fprintf(w, "  %-*s    pdfops %s %s\n", width, "", c.name, c.usage)
	}
	fmt.Fprintln(w, "\nA page range is written 1-3,7,10- and may say all, even, odd or last.")
	if err != nil {
		return 2
	}
	return 2
}

// open reads a document from disk.
func (c *context) open(path string) (*ops.Doc, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ops.OpenWithPassword(b, c.password)
}

// save writes a document to disk.
func save(d *ops.Doc, path string) error {
	out, err := d.Bytes()
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// flags builds a flag set that reports its errors rather than printing them.
func flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// wantArgs checks the number of positional arguments left.
func wantArgs(fs *flag.FlagSet, n int, shape string) error {
	if fs.NArg() != n {
		return fmt.Errorf("expected %s", shape)
	}
	return nil
}

func runMerge(c *context, args []string) error {
	fs := flags("merge")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return fmt.Errorf("expected <out.pdf> <in.pdf> [in.pdf …]")
	}
	var docs []*ops.Doc
	for _, in := range fs.Args()[1:] {
		d, err := c.open(in)
		if err != nil {
			return err
		}
		docs = append(docs, d)
	}
	return save(ops.Merge(docs...), fs.Arg(0))
}

func runSelect(c *context, args []string) error {
	fs := flags("select")
	pages := fs.String("pages", "all", "the pages to keep")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Select(*pages); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runDelete(c *context, args []string) error {
	fs := flags("delete")
	pages := fs.String("pages", "", "the pages to drop")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Delete(*pages); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runReverse(c *context, args []string) error {
	fs := flags("reverse")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Reverse()
	return save(d, fs.Arg(1))
}

func runRotate(c *context, args []string) error {
	fs := flags("rotate")
	pages := fs.String("pages", "all", "the pages to turn")
	by := fs.Int("by", 90, "degrees, a multiple of ninety")
	absolute := fs.Bool("absolute", false, "set the angle instead of adding to it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *absolute {
		err = d.SetRotation(*pages, *by)
	} else {
		err = d.Rotate(*pages, *by)
	}
	if err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runTurn is the arbitrary-angle sibling of runRotate. It is a verb of its own
// rather than a flag on that one because the two do different things to the
// document: a quarter turn is a number written on the page, and any other
// angle rewrites the page onto a bigger sheet. A reader who typed -by 30 on
// `rotate` and got a refusal would learn more from a verb that says what it
// does than from a flag that quietly changed the kind of file they get.
func runTurn(c *context, args []string) error {
	fs := flags("turn")
	pages := fs.String("pages", "all", "the pages to turn")
	by := fs.Float64("by", 0, "degrees clockwise; any angle, not only a multiple of ninety")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Turn(*pages, *by); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runCrop(c *context, args []string) error {
	fs := flags("crop")
	pages := fs.String("pages", "all", "the pages to crop")
	boxSpec := fs.String("box", "", "left,bottom,right,top in points")
	media := fs.Bool("media", false, "set the paper size rather than the visible area")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	box, err := parseBox(*boxSpec)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *media {
		err = d.Resize(*pages, box)
	} else {
		err = d.Crop(*pages, box)
	}
	if err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// parseBox reads "l,b,r,t".
func parseBox(s string) ([4]float64, error) {
	var box [4]float64
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return box, fmt.Errorf("a box is four numbers, left,bottom,right,top")
	}
	for i, p := range parts {
		v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil {
			return box, fmt.Errorf("%q is not a number", p)
		}
		box[i] = v
	}
	return box, nil
}

func runSplit(c *context, args []string) error {
	fs := flags("split")
	every := fs.Int("every", 1, "how many pages per file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out-directory>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	parts, err := d.Split(*every)
	if err != nil {
		return err
	}
	dir := fs.Arg(1)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	base := strings.TrimSuffix(filepath.Base(fs.Arg(0)), filepath.Ext(fs.Arg(0)))
	for i, part := range parts {
		name := filepath.Join(dir, fmt.Sprintf("%s-%03d.pdf", base, i+1))
		if err := save(part, name); err != nil {
			return err
		}
		fmt.Fprintln(c.out, name)
	}
	return nil
}

// runCompare prints what changed between two documents.
//
// ⛔ IT EXITS 0 WHETHER OR NOT THEY DIFFER. `diff` exits 1 on a difference and
// this verb deliberately does not: in this command an exit of 1 means the work
// could not be done, and a document that changed is the work being done. A
// caller who wants a yes-or-no reads the last line, which says it in words.
func runCompare(c *context, args []string) error {
	fs := flags("compare")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<earlier.pdf> <later.pdf>"); err != nil {
		return err
	}
	before, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	after, err := os.ReadFile(fs.Arg(1))
	if err != nil {
		return err
	}
	pairs, err := ops.Compare(before, after)
	if err != nil {
		return err
	}
	changed := 0
	for _, p := range pairs {
		if !p.Changed() {
			continue
		}
		changed++
		for _, ch := range p.Changes {
			fmt.Fprintf(c.out, "%-9s %-18s %s\n", pageName(p), ch.Kind, ch.What)
		}
	}
	switch changed {
	case 0:
		fmt.Fprintf(c.out, "the two documents say the same thing on all %d page(s)\n", len(pairs))
	case 1:
		fmt.Fprintf(c.out, "1 of %d page(s) changed\n", len(pairs))
	default:
		fmt.Fprintf(c.out, "%d of %d page(s) changed\n", changed, len(pairs))
	}
	return nil
}

// pageName is how a pair of pages is written in the report: "3 -> 4", with a
// dash for the side that has no page.
func pageName(p ops.PagePair) string {
	side := func(n int) string {
		if n == 0 {
			return "-"
		}
		return strconv.Itoa(n)
	}
	return side(p.Before) + " -> " + side(p.After)
}

func runInfo(c *context, args []string) error {
	fs := flags("info")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "<in.pdf>"); err != nil {
		return err
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	src, err := reader.OpenWithPassword(b, c.password)
	if err != nil {
		return err
	}
	d := ops.FromDocument(src)
	fmt.Fprintf(c.out, "version    %s\n", src.Version())
	fmt.Fprintf(c.out, "pages      %d\n", d.PageCount())
	fmt.Fprintf(c.out, "encrypted  %v\n", src.Encrypted())
	fmt.Fprintf(c.out, "repaired   %v\n", src.Repaired())
	info := d.Info()
	keys := make([]string, 0, len(info))
	for k := range info {
		keys = append(keys, string(k))
	}
	sort.Strings(keys)
	for _, k := range keys {
		// ⛔ TextString and not ToString. This printed
		// "creator \xfe\xffL\x00a\x00T\x00e\x00X" for as long as the verb has
		// existed: the bytes of a text string are not text, and UTF-16 behind
		// a byte order mark is what most producers write.
		if s, ok := reader.TextString(info[reader.Name(k)]); ok {
			fmt.Fprintf(c.out, "%-10s %s\n", strings.ToLower(k), s)
		}
	}
	for i := 1; i <= d.PageCount(); i++ {
		// Every page number here comes from the document itself, so neither
		// of these can fail.
		rot, _ := d.Rotation(i)
		page, _ := src.Page(i)
		mb, _ := src.Resolve(page.Get("MediaBox"))
		fmt.Fprintf(c.out, "page %-5d %s rotate %d\n", i, reader.FormatObject(mb), rot)
	}
	return nil
}

func runStrip(c *context, args []string) error {
	fs := flags("strip")
	metadata := fs.Bool("metadata", true, "drop the information dictionary")
	annotations := fs.Bool("annotations", false, "drop every annotation, links included")
	bookmarks := fs.Bool("bookmarks", false, "drop the bookmarks")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *metadata {
		d.ClearInfo()
	}
	if *annotations {
		d.RemoveAnnotations()
	}
	if *bookmarks {
		d.DropOutlines()
	}
	return save(d, fs.Arg(1))
}

func runSanitize(c *context, args []string) error {
	fs := flags("sanitize")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Sanitize()
	return save(d, fs.Arg(1))
}

func runFlatten(c *context, args []string) error {
	fs := flags("flatten")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Flatten()
	return save(d, fs.Arg(1))
}

func runNUp(c *context, args []string) error {
	fs := flags("nup")
	n := fs.Int("n", 2, "how many pages to a sheet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.NUp(*n); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runBooklet(c *context, args []string) error {
	fs := flags("booklet")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Booklet(); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runOverlay(c *context, args []string) error {
	fs := flags("overlay")
	with := fs.String("with", "", "the file to draw")
	under := fs.Bool("under", false, "draw it underneath rather than on top")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	mark, err := c.open(*with)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *under {
		err = d.Underlay(mark)
	} else {
		err = d.Overlay(mark)
	}
	if err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runBlank(c *context, args []string) error {
	fs := flags("blank")
	before := fs.Int("before", 1, "the page to insert before; one past the end appends")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.InsertBlank(*before); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// positions maps what a person types to where the text goes.
var positions = map[string]ops.Position{
	"center": ops.Center, "centre": ops.Center,
	"top-left": ops.TopLeft, "top": ops.TopCenter, "top-center": ops.TopCenter,
	"top-right": ops.TopRight, "bottom-left": ops.BottomLeft,
	"bottom": ops.BottomCenter, "bottom-center": ops.BottomCenter,
	"bottom-right": ops.BottomRight, "left": ops.MiddleLeft, "right": ops.MiddleRight,
}

// positionNames lists them for the error message.
func positionNames() string {
	names := make([]string, 0, len(positions))
	for k := range positions {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func runWatermark(c *context, args []string) error {
	fs := flags("watermark")
	pages := fs.String("pages", "all", "the pages to mark")
	text := fs.String("text", "", "the words to draw")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Watermark(*pages, *text); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runNumber(c *context, args []string) error {
	fs := flags("number")
	pages := fs.String("pages", "all", "the pages to number")
	format := fs.String("format", "{page}", "the text, where {page} and {pages} are filled in")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.PageNumbers(*pages, *format); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runBates(c *context, args []string) error {
	fs := flags("bates")
	pages := fs.String("pages", "all", "the pages to stamp")
	prefix := fs.String("prefix", "", "what comes before the number")
	start := fs.Int("start", 1, "the first number")
	digits := fs.Int("digits", 6, "how many digits to pad to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Bates(*pages, *prefix, *start, *digits); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

func runStamp(c *context, args []string) error {
	fs := flags("stamp")
	pages := fs.String("pages", "all", "the pages to stamp")
	text := fs.String("text", "", "the words to draw")
	at := fs.String("at", "center", "where to put them: "+positionNames())
	size := fs.Float64("size", 12, "the point size")
	rotate := fs.Float64("rotate", 0, "degrees anticlockwise")
	opacity := fs.Float64("opacity", 1, "from zero to one")
	bold := fs.Bool("bold", false, "use the bold face")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	pos, ok := positions[strings.ToLower(*at)]
	if !ok {
		return fmt.Errorf("%q is not a place; try one of %s", *at, positionNames())
	}
	font := ops.Helvetica
	if *bold {
		font = ops.HelveticaBold
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Stamp(*pages, ops.Stamp{
		Text: *text, Font: font, Size: *size, Rotate: *rotate,
		Opacity: *opacity, Position: pos,
	}); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runPlace draws a picture on the pages a range names: a signature, a logo, a
// stamp that is an image rather than a line of text.
//
// ⛔ -x and -y are an ANCHOR and not a nudge. Giving either one means the
// picture goes exactly there, in the page's own points from its bottom left,
// and -at is then ignored — rather than the two being combined, which is the
// shape that makes a caller guess which one won.
func runPlace(c *context, args []string) error {
	fs := flags("place")
	pages := fs.String("pages", "all", "the pages to draw on")
	image := fs.String("image", "", "the picture to draw: png, jpeg, gif, tiff, bmp, webp or psd")
	at := fs.String("at", "center", "where to put it: "+positionNames())
	x := fs.Float64("x", -1, "points from the left edge, instead of -at")
	y := fs.Float64("y", -1, "points from the bottom edge, instead of -at")
	width := fs.Float64("width", 0, "how wide, in points; the height follows unless given")
	height := fs.Float64("height", 0, "how tall, in points; the width follows unless given")
	dpi := fs.Float64("dpi", 0, "size it from its own pixels instead; 0 means 72")
	margin := fs.Float64("margin", 0, "distance from the edge for -at, in points; 0 means 24")
	opacity := fs.Float64("opacity", 1, "from zero to one, where one is opaque")
	maxPixels := fs.Int("max-pixels", 0, "refuse a picture of more than this many pixels; 0 means 40 million")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	if *image == "" {
		return fmt.Errorf("place needs -image: the picture to draw")
	}
	pos, ok := positions[strings.ToLower(*at)]
	if !ok {
		return fmt.Errorf("%q is not a place; try one of %s", *at, positionNames())
	}
	data, err := os.ReadFile(*image)
	if err != nil {
		return err
	}
	p := ops.Placement{
		Data: data, Position: pos, Margin: *margin,
		Width: *width, Height: *height, DPI: *dpi, Opacity: *opacity,
	}
	if *x >= 0 || *y >= 0 {
		p.Anchored = true
		p.At = [2]float64{max(*x, 0), max(*y, 0)}
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.SetMaxPixels(*maxPixels)
	if err := d.Place(*pages, p); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runCompress packs the file's objects into compressed streams.
func runCompress(c *context, args []string) error {
	fs := flags("compress")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Compress()
	return save(d, fs.Arg(1))
}

// permissionFlags names each permission the way a person would ask for it.
var permissionFlags = []struct {
	name string
	bit  reader.Permissions
}{
	{"print", reader.PermPrint},
	{"print-faithful", reader.PermPrintFaithful},
	{"modify", reader.PermModify},
	{"assemble", reader.PermAssemble},
	{"copy", reader.PermCopy},
	{"extract", reader.PermExtract},
	{"annotate", reader.PermAnnotate},
	{"fill-forms", reader.PermFillForms},
	{"all", reader.AllPermissions},
	{"none", 0},
}

// parsePermissions reads a comma-separated list of what a reader may do.
func parsePermissions(spec string) (reader.Permissions, error) {
	if spec == "" {
		return reader.AllPermissions, nil
	}
	var out reader.Permissions
	for _, word := range strings.Split(spec, ",") {
		word = strings.TrimSpace(word)
		found := false
		for _, p := range permissionFlags {
			if p.name == word {
				out |= p.bit
				found = true
				break
			}
		}
		if !found {
			return 0, fmt.Errorf("no such permission %q; there is %s", word, permissionList())
		}
	}
	return out, nil
}

// permissionList is every permission name, for an error message.
func permissionList() string {
	names := make([]string, 0, len(permissionFlags))
	for _, p := range permissionFlags {
		names = append(names, p.name)
	}
	return strings.Join(names, ", ")
}

// runEncrypt protects a file with a password.
func runEncrypt(c *context, args []string) error {
	fs := flags("encrypt")
	user := fs.String("user", "", "the password that opens the file, subject to the permissions")
	owner := fs.String("owner", "", "the password that opens it subject to nothing")
	allow := fs.String("allow", "", "what a reader may do: "+permissionList())
	aes128 := fs.Bool("aes128", false, "use the older 128-bit method, for readers from before 2008")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	if *user == "" && *owner == "" {
		return fmt.Errorf("encrypt needs a -user or an -owner password")
	}
	perms, err := parsePermissions(*allow)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Encrypt(reader.Encryption{
		UserPassword:  *user,
		OwnerPassword: *owner,
		Permissions:   perms,
		AES128:        *aes128,
	})
	return save(d, fs.Arg(1))
}

// runDecrypt writes the file without its protection. The password to open it
// with is the global -password.
func runDecrypt(c *context, args []string) error {
	fs := flags("decrypt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.Decrypt()
	return save(d, fs.Arg(1))
}

// runPermissions says how a file is protected and what it allows.
func runPermissions(c *context, args []string) error {
	fs := flags("permissions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "<in.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	p, ok := d.Protection()
	if !ok {
		fmt.Fprintln(c.out, "protection none")
		return nil
	}
	fmt.Fprintf(c.out, "protection %s, revision %d\n", p.Method, p.Revision)
	fmt.Fprintf(c.out, "opened as  %s\n", openedAs(p.Owner))
	fmt.Fprintf(c.out, "allows     %s\n", p.Permissions)
	return nil
}

// openedAs says which password the file was opened with.
func openedAs(owner bool) string {
	if owner {
		return "the owner, so the permissions do not apply"
	}
	return "the user"
}

// runText reads the text off a document and prints it.
func runText(c *context, args []string) error {
	fs := flags("text")
	spec := fs.String("pages", "all", "which pages to read")
	layout := fs.Bool("layout", false, "print where each piece of text sits as well as what it says")
	asJSON := fs.Bool("json", false, "write JSON rather than lines, for something that is going to parse it")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "<in.pdf>"); err != nil {
		return err
	}
	src, err := c.read(fs.Arg(0))
	if err != nil {
		return err
	}
	pages, err := ops.ParseRange(*spec, src.PageCount())
	if err != nil {
		return err
	}
	defer src.HoldOperation()() // the pages are one operation, bounded together
	if *asJSON {
		return writeTextJSON(c, src, pages, *layout)
	}
	for _, page := range pages {
		// A page the reader's budget refused is an ERROR, not an empty page:
		// this used to read `text, _ :=` and exit 0 with nine pages of twenty.
		if *layout {
			runs, err := extract.Runs(src, page)
			if err != nil {
				return fmt.Errorf("page %d: %w", page, err)
			}
			for _, r := range runs {
				fmt.Fprintf(c.out, "%d\t%.2f\t%.2f\t%.2f\t%s%s\n",
					page, r.X, r.Y, r.Size, marks(r), r.Text)
			}
			continue
		}
		text, err := extract.Text(src, page)
		if err != nil {
			return fmt.Errorf("page %d: %w", page, err)
		}
		fmt.Fprintln(c.out, text)
	}
	return nil
}

// jsonRun is one piece of text, with where it sits when -layout asked for it.
//
// Invisible and Unreadable are NOT omitted when false. A reader that has to
// tell "this run is readable" from "this tool did not say" would be reading a
// guess, and the whole point of the layout output is that what could not be
// read comes back marked rather than guessed at.
type jsonRun struct {
	Page       int      `json:"page"`
	X          *float64 `json:"x,omitempty"`
	Y          *float64 `json:"y,omitempty"`
	Size       *float64 `json:"size,omitempty"`
	Text       string   `json:"text"`
	Invisible  *bool    `json:"invisible,omitempty"`
	Unreadable *bool    `json:"unreadable,omitempty"`
}

// writeTextJSON writes the same reading as the lines above, in a shape
// something else can parse without splitting on tabs.
func writeTextJSON(c *context, src *reader.Document, pages []int, layout bool) error {
	// An empty result is `[]`, never `null`: a caller testing the length of
	// what came back should not have to test for nothing first.
	out := []jsonRun{}
	// One ceiling for the whole reading, not one per page.
	defer src.HoldOperation()()
	for _, page := range pages {
		if layout {
			runs, err := extract.Runs(src, page)
			if err != nil {
				return fmt.Errorf("page %d: %w", page, err)
			}
			for _, r := range runs {
				x, y, size := r.X, r.Y, r.Size
				invisible, unreadable := r.Invisible, r.Unreadable
				out = append(out, jsonRun{
					Page: page, X: &x, Y: &y, Size: &size, Text: r.Text,
					Invisible: &invisible, Unreadable: &unreadable,
				})
			}
			continue
		}
		text, err := extract.Text(src, page)
		if err != nil {
			return fmt.Errorf("page %d: %w", page, err)
		}
		out = append(out, jsonRun{Page: page, Text: text})
	}
	enc := json.NewEncoder(c.out)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// marks says what is unusual about a run, in front of what it says.
func marks(r extract.Run) string {
	switch {
	case r.Invisible && r.Unreadable:
		return "[invisible, part unreadable] "
	case r.Invisible:
		return "[invisible] "
	case r.Unreadable:
		return "[part unreadable] "
	}
	return ""
}

// runImages writes out the pictures a document places.
func runImages(c *context, args []string) error {
	fs := flags("images")
	spec := fs.String("pages", "all", "which pages to take pictures from")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out-directory>"); err != nil {
		return err
	}
	src, err := c.read(fs.Arg(0))
	if err != nil {
		return err
	}
	pages, err := ops.ParseRange(*spec, src.PageCount())
	if err != nil {
		return err
	}
	// One operation over every page asked for: the delivery ceiling is a
	// document's, not each page's.
	defer src.HoldOperation()()
	dir := fs.Arg(1)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	n := 0
	for _, page := range pages {
		images, err := extract.Images(src, page)
		if err != nil {
			return fmt.Errorf("page %d: %w", page, err)
		}
		for i, im := range images {
			name := fmt.Sprintf("page%03d-%02d%s", page, i+1, imageSuffix(im))
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, im.Data, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(c.out, "%s\t%dx%d\tat %.1f,%.1f\tdrawn %.1fx%.1f\n",
				name, im.Width, im.Height, im.X, im.Y, im.DrawnWidth, im.DrawnHeight)
			n++
		}
	}
	if n == 0 {
		fmt.Fprintln(c.out, "no pictures")
	}
	return nil
}

// imageSuffix names a picture by what it holds. A JPEG is written out as one;
// anything this has unfiltered into plain samples is written as it stands,
// since turning samples into pixels means reading a colour space and that is
// the renderer's work.
func imageSuffix(im extract.Image) string {
	switch im.Filter {
	case "DCTDecode":
		return ".jpg"
	case "JPXDecode":
		return ".jp2"
	case "JBIG2Decode":
		return ".jbig2"
	}
	return ".samples"
}

// read opens a document rather than a document being assembled, which is what
// reading a page back needs.
func (c *context) read(path string) (*reader.Document, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return reader.OpenWithPassword(b, c.password)
}

// runFields lists a form's fields: what each is called, what sort of thing it
// is, and what it holds. A name is what fill takes, so this is how anybody
// finds out what to type.
func runFields(c *context, args []string) error {
	fs := flags("fields")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "<in.pdf>"); err != nil {
		return err
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	filling, ok, err := ops.OpenFormWithPassword(b, c.password)
	if err != nil {
		return err
	}
	if !ok {
		fmt.Fprintln(c.out, "the file has no form in it")
		return nil
	}
	form := filling.Form()
	if form.HasXFA() {
		if form.Dynamic() {
			fmt.Fprintln(c.out, "note: this file's pages are a placeholder and its real form is XFA;")
			fmt.Fprintln(c.out, "      \"pdfops xfa\" draws that one. What follows is the standard form beside it.")
		} else {
			fmt.Fprintln(c.out, "note: the file also carries an XFA form, which is not read; the standard one is.")
		}
	}
	for _, f := range form.Fields() {
		marks := ""
		if f.ReadOnly {
			marks += " read-only"
		}
		if f.Required {
			marks += " required"
		}
		if f.MaxLen > 0 {
			marks += fmt.Sprintf(" max=%d", f.MaxLen)
		}
		fmt.Fprintf(c.out, "%-40s %-9s %q%s\n", f.Name, f.Kind, f.Value, marks)
		for _, o := range f.Options {
			fmt.Fprintf(c.out, "%-40s   row %q\n", "", o.Value)
		}
		if len(f.States()) > 0 {
			fmt.Fprintf(c.out, "%-40s   buttons %v\n", "", f.States())
		}
	}
	return nil
}

// runFill fills a form in and writes the result.
//
// The file it writes is the one it read with the changes appended after it,
// which is how everything that saves a form saves one: nothing already in the
// file is rewritten, so whatever this does not understand survives.
func runFill(c *context, args []string) error {
	fs := flags("fill")
	var set stringList
	fs.Var(&set, "set", "a field to fill, as <name>=<value>; may be given more than once")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	if len(set) == 0 {
		return fmt.Errorf("nothing to fill in: give at least one -set <name>=<value>")
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	filling, ok, err := ops.OpenFormWithPassword(b, c.password)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s has no form in it", fs.Arg(0))
	}
	for _, pair := range set {
		name, value, found := strings.Cut(pair, "=")
		if !found {
			return fmt.Errorf("-set wants <name>=<value>, not %q", pair)
		}
		if err := filling.Fill(name, value); err != nil {
			return err
		}
	}
	out, err := filling.Bytes()
	if err != nil {
		return err
	}
	return os.WriteFile(fs.Arg(1), out, 0o644)
}

// A stringList is a flag that may be given more than once.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// runXFA lays out the form inside a document whose pages are a placeholder,
// and writes those pages drawn.
//
// It says on the way out what it drew and what it could not, because the
// answer "this file is now readable" is only worth having with the size of
// what is missing beside it.
func runXFA(c *context, args []string) error {
	fs := flags("xfa")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	src, err := c.read(fs.Arg(0))
	if err != nil {
		return err
	}
	d, rep, err := ops.FromXFA(src)
	if err != nil {
		return err
	}
	if err := save(d, fs.Arg(1)); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%d sheets, %d elements drawn", rep.Sheets, rep.Drawn)
	if rep.Pictures > 0 {
		fmt.Fprintf(c.out, ", %d of them pictures", rep.Pictures)
	}
	if rep.Hidden > 0 {
		fmt.Fprintf(c.out, ", %d the form hides", rep.Hidden)
	}
	fmt.Fprintln(c.out)
	for _, u := range rep.Unplaced {
		fmt.Fprintf(c.out, "  not drawn: %s\n", u)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Verbs over library functions that already existed and nothing exposed.
//
// ops.Interleave, ops.OnePage, ops.Poster, ops.Attach/Detach/Attachments and
// ops.SetOutline/DropOutlines were written, tested and reachable from Go, and
// a person with a PDF and a terminal could not get at any of them. Each of
// these is a thin wrapper: the work, and the tests that prove it, are in the
// package.
// ---------------------------------------------------------------------------

// runInterleave takes one page from each document in turn.
//
// Shaped like merge — the output first — because it is the same kind of verb,
// several files in and one out, and two different argument orders for that
// shape is a way to lose a file.
func runInterleave(c *context, args []string) error {
	fs := flags("interleave")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 3 {
		return fmt.Errorf("expected <out.pdf> <in.pdf> <in.pdf> [in.pdf …]")
	}
	first, err := c.open(fs.Arg(1))
	if err != nil {
		return err
	}
	var rest []*ops.Doc
	for _, in := range fs.Args()[2:] {
		d, err := c.open(in)
		if err != nil {
			return err
		}
		rest = append(rest, d)
	}
	if err := first.Interleave(rest...); err != nil {
		return err
	}
	return save(first, fs.Arg(0))
}

// runOnePage puts every page of a document onto a single page.
func runOnePage(c *context, args []string) error {
	fs := flags("onepage")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.OnePage(); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runPoster cuts each page into tiles, so a page can be printed larger than
// the paper and assembled.
func runPoster(c *context, args []string) error {
	fs := flags("poster")
	across := fs.Int("across", 2, "how many tiles across each page becomes")
	down := fs.Int("down", 2, "how many tiles down each page becomes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Poster(*across, *down); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runAttachments lists the files a document carries, or writes them out.
//
// Listing is the default because that is the question somebody has first, and
// because writing files to disk should be asked for rather than assumed.
func runAttachments(c *context, args []string) error {
	fs := flags("attachments")
	to := fs.String("to", "", "write the files into this directory instead of listing them")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 1, "[-to <directory>] <in.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	carried := d.Attachments()
	if len(carried) == 0 {
		fmt.Fprintln(c.out, "the file carries nothing")
		return nil
	}
	if *to == "" {
		for _, a := range carried {
			if a.Description != "" {
				fmt.Fprintf(c.out, "%s\t%d bytes\t%s\n", a.Name, len(a.Data), a.Description)
				continue
			}
			fmt.Fprintf(c.out, "%s\t%d bytes\n", a.Name, len(a.Data))
		}
		return nil
	}
	if err := os.MkdirAll(*to, 0o755); err != nil {
		return err
	}
	for _, a := range carried {
		// The name comes out of the document, so it is not ours to trust: a
		// name holding a separator or `..` would write outside the directory
		// that was asked for. Take the last element and nothing else.
		name := filepath.Base(filepath.FromSlash(a.Name))
		if name == "." || name == string(filepath.Separator) || name == ".." {
			return fmt.Errorf("attachment %q has no usable file name", a.Name)
		}
		if err := os.WriteFile(filepath.Join(*to, name), a.Data, 0o644); err != nil {
			return err
		}
		fmt.Fprintln(c.out, filepath.Join(*to, name))
	}
	return nil
}

// runAttach carries a file inside the document.
func runAttach(c *context, args []string) error {
	fs := flags("attach")
	file := fs.String("file", "", "the file to carry")
	as := fs.String("as", "", "what the document should call it (default: the file's own name)")
	description := fs.String("description", "", "what the file is")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return fmt.Errorf("expected -file <path>")
	}
	if err := wantArgs(fs, 2, "-file <path> [-as <name>] [-description <text>] <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	data, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	name := *as
	if name == "" {
		name = filepath.Base(*file)
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Attach(name, data, *description); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runDetach drops a file the document carries.
func runDetach(c *context, args []string) error {
	fs := flags("detach")
	name := fs.String("name", "", "the attachment to drop")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("expected -name <name>")
	}
	if err := wantArgs(fs, 2, "-name <name> <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	// ⛔ Refuse rather than write an unchanged copy. `detach -name typo` that
	// succeeds and removes nothing is the shape of a mistake somebody only
	// finds out about later, when the file they meant to remove is still in
	// what they sent.
	if !d.Detach(*name) {
		return fmt.Errorf("the file carries nothing called %q", *name)
	}
	return save(d, fs.Arg(1))
}

// runOutline replaces or removes a document's bookmarks.
func runOutline(c *context, args []string) error {
	fs := flags("outline")
	drop := fs.Bool("drop", false, "remove the bookmarks instead of replacing them")
	from := fs.String("from", "", "a file of bookmarks: Title, a tab, a page number, two spaces of indent per level")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *drop && *from != "":
		return fmt.Errorf("expected one of -drop or -from, not both")
	case !*drop && *from == "":
		return fmt.Errorf("expected -drop or -from <toc.txt>")
	}
	if err := wantArgs(fs, 2, "(-drop | -from <toc.txt>) <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *drop {
		d.DropOutlines()
		return save(d, fs.Arg(1))
	}
	text, err := os.ReadFile(*from)
	if err != nil {
		return err
	}
	marks, err := ops.ParseOutline(string(text))
	if err != nil {
		return err
	}
	d.SetOutline(marks)
	return save(d, fs.Arg(1))
}

// runContents writes a printed table of contents into the document, from the
// same file `outline -from` reads.
//
// ⛔ -bookmarks writes the /Outlines tree from the same entries AND MOVES THEM
// BY THE PAGE THE CONTENTS ADDED, which is the pair of calls ContentsPage's own
// documentation prescribes. Writing the tree from the unshifted entries would
// put every bookmark one page short of its heading, and this verb is the place
// somebody would most expect to be able to ask for both at once.
func runContents(c *context, args []string) error {
	fs := flags("contents")
	from := fs.String("from", "", "a file of entries: Title, a tab, a page number, two spaces of indent per level")
	before := fs.Int("before", 1, "the page it goes in front of; one past the last appends it")
	title := fs.String("title", "", `the heading, "Contents" by default`)
	size := fs.Float64("size", 0, "the type size of an entry in points; the heading is half as large again")
	margin := fs.Float64("margin", 0, "the room left around the text, in points; 56 is about two centimetres")
	marksToo := fs.Bool("bookmarks", false, "write the bookmarks from the same entries as well")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *from == "" {
		return fmt.Errorf("expected -from <toc.txt>")
	}
	if err := wantArgs(fs, 2, "-from <toc.txt> <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	text, err := os.ReadFile(*from)
	if err != nil {
		return err
	}
	marks, err := ops.ParseOutline(string(text))
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	added, err := d.ContentsPage(marks, ops.ContentsOptions{
		Title:  *title,
		Before: *before,
		Size:   *size,
		Margin: *margin,
	})
	if err != nil {
		return err
	}
	if *marksToo {
		d.SetOutline(ops.ShiftBookmarks(marks, *before, added))
	}
	fmt.Fprintf(c.out, "wrote a table of contents on %d page(s)\n", added)
	return save(d, fs.Arg(1))
}

// paperSizes are the page sizes a person names rather than measures, in
// points, DERIVED from their definitions rather than typed: ISO 216 fixes the
// A series in millimetres, and a point is 1/72 of an inch.
//
// Typing 595.28 x 841.89 would be right until somebody wanted A2.
var paperSizes = func() map[string][2]float64 {
	mm := func(w, h float64) [2]float64 { return [2]float64{w / 25.4 * 72, h / 25.4 * 72} }
	in := func(w, h float64) [2]float64 { return [2]float64{w * 72, h * 72} }
	return map[string][2]float64{
		"a3":      mm(297, 420),
		"a4":      mm(210, 297),
		"a5":      mm(148, 210),
		"letter":  in(8.5, 11),
		"legal":   in(8.5, 14),
		"tabloid": in(11, 17),
	}
}()

// paperNames lists the sizes in a fixed order, so the error that names them
// reads the same every time.
func paperNames() []string {
	names := make([]string, 0, len(paperSizes))
	for n := range paperSizes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// runResize sets the page size: a box in points, or a size by name.
//
// `crop` sets what of the page SHOWS; this sets how big the page IS. Two
// verbs because they are two questions, and a flag on one of them would make
// both harder to read.
func runResize(c *context, args []string) error {
	fs := flags("resize")
	spec := fs.String("pages", "all", "which pages to resize")
	box := fs.String("box", "", "the new page box, in points: l,b,r,t")
	to := fs.String("to", "", "a size by name: "+strings.Join(paperNames(), ", "))
	landscape := fs.Bool("landscape", false, "with -to, turn the named size on its side")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *box != "" && *to != "":
		return fmt.Errorf("expected one of -box or -to, not both")
	case *box == "" && *to == "":
		return fmt.Errorf("expected -box <l,b,r,t> or -to <%s>", strings.Join(paperNames(), "|"))
	case *landscape && *to == "":
		return fmt.Errorf("-landscape says which way round a named size goes, so it needs -to")
	}
	if err := wantArgs(fs, 2, "(-box <l,b,r,t> | -to <name>) <in.pdf> <out.pdf>"); err != nil {
		return err
	}

	var rect [4]float64
	if *box != "" {
		var err error
		rect, err = parseBox(*box)
		if err != nil {
			return err
		}
	} else {
		size, ok := paperSizes[strings.ToLower(*to)]
		if !ok {
			return fmt.Errorf("no size called %q; the ones there are: %s", *to, strings.Join(paperNames(), ", "))
		}
		w, h := size[0], size[1]
		if *landscape {
			w, h = h, w
		}
		rect = [4]float64{0, 0, w, h}
	}

	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Resize(*spec, rect); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runMetadata writes what a document says about itself.
//
// `info` already prints it; this is the other half. A key is given the way the
// PDF names it, with or without the slash, because a person reading `info`
// sees `Title` and should be able to type what they saw.
func runMetadata(c *context, args []string) error {
	fs := flags("metadata")
	var sets stringList
	fs.Var(&sets, "set", "an entry to write, as Key=value; may be given more than once")
	clear := fs.Bool("clear", false, "remove everything the document says about itself")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch {
	case *clear && len(sets) > 0:
		return fmt.Errorf("expected -clear or -set, not both")
	case !*clear && len(sets) == 0:
		return fmt.Errorf("expected -set <Key=value> or -clear")
	}
	if err := wantArgs(fs, 2, "(-set <Key=value> … | -clear) <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *clear {
		d.ClearInfo()
		return save(d, fs.Arg(1))
	}
	for _, s := range sets {
		key, value, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("expected Key=value, got %q", s)
		}
		key = strings.TrimPrefix(strings.TrimSpace(key), "/")
		if key == "" {
			return fmt.Errorf("expected a key before the = in %q", s)
		}
		d.SetInfo(reader.Name(key), value)
	}
	return save(d, fs.Arg(1))
}

// runMove takes one page out and puts it back somewhere else.
func runMove(c *context, args []string) error {
	fs := flags("move")
	from := fs.Int("from", 0, "the page to move")
	to := fs.Int("to", 0, "where it should end up")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *from == 0 || *to == 0 {
		return fmt.Errorf("expected -from <page> -to <page>, counting from 1")
	}
	if err := wantArgs(fs, 2, "-from <page> -to <page> <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Move(*from, *to); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runUnderlay draws another file BENEATH these pages, where overlay draws it
// over. A watermark that belongs behind the text rather than across it is the
// difference, and it is not a flag on overlay because "overlay -under" is a
// sentence nobody should have to read.
func runUnderlay(c *context, args []string) error {
	fs := flags("underlay")
	with := fs.String("with", "", "the file to draw underneath")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *with == "" {
		return fmt.Errorf("expected -with <mark.pdf>")
	}
	if err := wantArgs(fs, 2, "-with <mark.pdf> <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	mark, err := c.open(*with)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Underlay(mark); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runVersion sets the PDF version a document declares.
func runVersion(c *context, args []string) error {
	fs := flags("version")
	set := fs.String("set", "", "the version to declare, such as 1.7")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *set == "" {
		return fmt.Errorf("expected -set <version>")
	}
	if err := wantArgs(fs, 2, "-set <version> <in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	d.SetVersion(*set)
	return save(d, fs.Arg(1))
}

// runDuplex puts a fronts-then-backs scan back in reading order.
func runDuplex(c *context, args []string) error {
	fs := flags("duplex")
	split := fs.Int("split", 0, "where the block of fronts ends; zero means the middle, rounded up")
	// ⛔ The flag is -keep-backs rather than -reverse-backs, so that the
	// DEFAULT is the common case. A stack is turned over as a stack, so the
	// backs come out last-sheet-first; a tool whose default assumed otherwise
	// would quietly put every back on the wrong front, and that reads as "the
	// order is odd" rather than as a reversal.
	keep := fs.Bool("keep-backs", false, "the backs are already in order; do not reverse them")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.DuplexCollate(*split, !*keep); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runDivide cuts each page into smaller pages, each the size of the piece it
// holds.
//
// ⛔ The default is 2 across and 1 down — a spread cut down the middle — and
// NOT poster's 2x2. A page cut into four when the caller meant halves is a
// mistake that looks deliberate, so the default is the job the tool is named
// for.
func runDivide(c *context, args []string) error {
	fs := flags("divide")
	across := fs.Int("across", 2, "how many pieces across each page becomes")
	down := fs.Int("down", 1, "how many pieces down each page becomes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.Divide(*across, *down); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// runDeskew measures how far each page is tilted and turns the crooked ones
// back.
//
// ⛔ -list takes no output file, for the same reason -list exists on deblank:
// the first thing to do with a tool that rewrites every page is to ask it what
// it thinks it has found. It is also the whole tool for anybody who only wants
// the angles — a page's tilt is worth knowing even when nothing is to be done
// about it.
func runDeskew(c *context, args []string) error {
	fs := flags("deskew")
	threshold := fs.Float64("threshold", 0, "degrees of tilt below which a page is left alone; 0 means 0.5")
	dpi := fs.Float64("dpi", 0, "how finely to draw each page to measure it; 0 means 150")
	list := fs.Bool("list", false, "report each page's tilt and write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	want, usage := 2, "<in.pdf> <out.pdf>"
	if *list {
		want, usage = 1, "<in.pdf>"
	}
	if err := wantArgs(fs, want, usage); err != nil {
		return err
	}
	opt := ops.DeskewOptions{Threshold: *threshold, DPI: *dpi}

	report := func(found []ops.PageSkew) {
		corrected := 0
		for _, p := range found {
			switch {
			case p.Err != nil:
				fmt.Fprintf(c.out, "page %d: %v\n", p.Page, p.Err)
			case p.Corrected:
				fmt.Fprintf(c.out, "page %d: %+.2f° corrected\n", p.Page, p.Angle)
				corrected++
			default:
				fmt.Fprintf(c.out, "page %d: %+.2f°\n", p.Page, p.Angle)
			}
		}
		fmt.Fprintf(c.out, "%d page(s), %d corrected\n", len(found), corrected)
	}

	if *list {
		pdf, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return err
		}
		found, err := ops.SkewAngles(pdf, opt)
		if err != nil {
			return err
		}
		report(found)
		return nil
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	found, err := d.Deskew(opt)
	if err != nil {
		return err
	}
	if err := save(d, fs.Arg(1)); err != nil {
		return err
	}
	report(found)
	return nil
}

// runDeblank finds the pages that hold nothing and drops them.
//
// ⛔ -list takes no output file and writes nothing, because the first thing
// anybody should do with a tool that deletes pages is ask it which ones it
// means. BentoPDF's own version of this makes the caller confirm; a command
// cannot ask, so it offers the dry run instead.
func runDeblank(c *context, args []string) error {
	fs := flags("deblank")
	dpi := fs.Float64("dpi", 0, "how finely to draw each page; 0 means 150")
	maxInk := fs.Float64("max-ink", 0, "fraction of a page that may be ink and still count as blank; 0 keeps any page with a mark")
	list := fs.Bool("list", false, "say which pages look blank and write nothing")
	keepAnnots := fs.Bool("annotations", false, "count notes, highlights and form fields as ink")
	if err := fs.Parse(args); err != nil {
		return err
	}
	want := 2
	usage := "<in.pdf> <out.pdf>"
	if *list {
		want, usage = 1, "<in.pdf>"
	}
	if err := wantArgs(fs, want, usage); err != nil {
		return err
	}
	opt := ops.BlankOptions{
		DPI: *dpi, MaxInk: *maxInk, KeepAnnotations: *keepAnnots,
	}
	if *list {
		pdf, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return err
		}
		blank, err := ops.BlankPages(pdf, opt)
		if err != nil {
			return err
		}
		if len(blank) == 0 {
			fmt.Fprintln(c.out, "no blank pages")
			return nil
		}
		for _, n := range blank {
			fmt.Fprintln(c.out, n)
		}
		return nil
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	went, err := d.DropBlank(opt)
	if err != nil {
		return err
	}
	if err := save(d, fs.Arg(1)); err != nil {
		return err
	}
	if len(went) == 0 {
		fmt.Fprintln(c.out, "no blank pages")
		return nil
	}
	fmt.Fprintln(c.out, "dropped", len(went), "page(s):", went)
	return nil
}

// runRepair writes a file back out with its structure rebuilt, and says
// whether rebuilding was needed.
//
// ⛔ The rebuilding is not this verb's doing: go-pdfkit/reader repairs a
// damaged file on its own, quietly, which is the right behaviour for a reader
// — a caller asking for page three wants page three. What was missing was a
// way to SAY it happened and to keep the result, which is the whole of this
// verb. It is also why -check exists: the question "is this file damaged" has
// an answer that is worth having without writing anything.
func runRepair(c *context, args []string) error {
	fs := flags("repair")
	check := fs.Bool("check", false, "say whether the file needed rebuilding and write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	want, usage := 2, "<in.pdf> <out.pdf>"
	if *check {
		want, usage = 1, "<in.pdf>"
	}
	if err := wantArgs(fs, want, usage); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if !d.Repaired() {
		// ⛔ Said out loud, and not an error. A file that did not need
		// repairing is the good case, and reporting it as a failure would
		// make "repair everything in this directory" impossible to script.
		fmt.Fprintln(c.out, "nothing needed rebuilding")
		if *check {
			return nil
		}
		return save(d, fs.Arg(1))
	}
	fmt.Fprintln(c.out, "the structure was rebuilt to read it")
	if *check {
		return nil
	}
	return save(d, fs.Arg(1))
}

// runLabels sets the page labels a viewer shows in its toolbar.
func runLabels(c *context, args []string) error {
	fs := flags("labels")
	var rules stringList
	fs.Var(&rules, "rule", "a label rule: pages=1-3;style=r;prefix=A-;start=1;continue (repeatable)")
	list := fs.Bool("list", false, "say what each page is labelled and write nothing")
	clear := fs.Bool("clear", false, "remove the labels")
	if err := fs.Parse(args); err != nil {
		return err
	}
	want, usage := 2, "<in.pdf> <out.pdf>"
	if *list {
		want, usage = 1, "<in.pdf>"
	}
	if err := wantArgs(fs, want, usage); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *list {
		labels := d.PageLabels()
		if len(labels) == 0 {
			fmt.Fprintln(c.out, "no page labels")
			return nil
		}
		for i, l := range labels {
			// ⛔ The page's POSITION and its label, both: the whole use of
			// this tool is correcting a document where the two disagree, so
			// printing only the labels would hide the thing being looked for.
			fmt.Fprintf(c.out, "%d\t%s\n", i+1, l)
		}
		return nil
	}
	if *clear == (len(rules) > 0) {
		return fmt.Errorf("say either -clear or one or more -rule, not both and not neither")
	}
	parsed := make([]ops.LabelRule, 0, len(rules))
	for i, spec := range rules {
		r, err := parseLabelRule(spec)
		if err != nil {
			return fmt.Errorf("-rule %d: %w", i+1, err)
		}
		parsed = append(parsed, r)
	}
	if err := d.SetPageLabels(parsed); err != nil {
		return err
	}
	return save(d, fs.Arg(1))
}

// parseLabelRule reads pages=1-3;style=r;prefix=A-;start=1;continue.
//
// ⛔ Semicolons separate the settings and not commas, because a page range
// HAS commas in it: "pages=1-9,30-40" is one setting and a comma-separated
// form would have to escape them.
func parseLabelRule(spec string) (ops.LabelRule, error) {
	var r ops.LabelRule
	for _, part := range strings.Split(spec, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, hasValue := strings.Cut(part, "=")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "pages":
			r.Pages = value
		case "style":
			r.Style = ops.LabelStyle(value)
		case "prefix":
			r.Prefix = value
		case "start":
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return r, fmt.Errorf("start=%q is not a number", value)
			}
			r.Start = n
		case "continue":
			// ⛔ A flag, with or without a value: "continue" and
			// "continue=true" both mean it, and "continue=false" means it
			// does not. A setting that only worked one of the two ways would
			// be a trap in a shell script that built the spec.
			r.Continue = !hasValue || value != "false" && value != "0"
		default:
			return r, fmt.Errorf("%q is not a setting: they are pages, style, prefix, start and continue", key)
		}
	}
	return r, nil
}

// runLayers lists or changes a document's optional content.
func runLayers(c *context, args []string) error {
	fs := flags("layers")
	list := fs.Bool("list", false, "say what layers there are and write nothing")
	var showNames, hideNames, addNames, dropNames stringList
	fs.Var(&showNames, "show", "turn a layer on (repeatable)")
	fs.Var(&hideNames, "hide", "turn a layer off (repeatable)")
	fs.Var(&addNames, "add", "add an empty layer, as NAME or PARENT/NAME (repeatable)")
	fs.Var(&dropNames, "drop", "remove a layer (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	changes := len(showNames) + len(hideNames) + len(addNames) + len(dropNames)
	want, usage := 2, "<in.pdf> <out.pdf>"
	if *list {
		want, usage = 1, "<in.pdf>"
	}
	if err := wantArgs(fs, want, usage); err != nil {
		return err
	}
	if *list == (changes > 0) {
		return fmt.Errorf("say either -list or one or more of -show, -hide, -add and -drop")
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if *list {
		layers := d.Layers()
		if len(layers) == 0 {
			fmt.Fprintln(c.out, "no layers")
			return nil
		}
		for _, l := range layers {
			state := "on "
			if !l.Visible {
				state = "off"
			}
			if l.Locked {
				state += " locked"
			}
			// ⛔ The nesting is shown, because a panel of forty layers is
			// unreadable flat and the hierarchy is what a drawing program
			// put there.
			fmt.Fprintf(c.out, "%s%-10s %s\n", strings.Repeat("  ", l.Depth), state, l.Name)
		}
		return nil
	}
	for _, name := range showNames {
		if err := d.SetLayerVisible(name, true); err != nil {
			return err
		}
	}
	for _, name := range hideNames {
		if err := d.SetLayerVisible(name, false); err != nil {
			return err
		}
	}
	for _, spec := range addNames {
		// ⛔ PARENT/NAME, with the slash chosen because a layer name may hold
		// almost anything else — a colon, a comma, a space — and a separator
		// a drawing program can put in a name is not a separator.
		parent, name := "", spec
		if before, after, found := strings.Cut(spec, "/"); found {
			parent, name = before, after
		}
		if err := d.AddLayer(name, parent); err != nil {
			return err
		}
	}
	for _, name := range dropNames {
		if err := d.DropLayer(name); err != nil {
			return err
		}
	}
	return save(d, fs.Arg(1))
}

// runTextColour paints the text one colour, leaving the rest of the page as
// it was.
func runTextColour(c *context, args []string) error {
	fs := flags("textcolour")
	to := fs.String("to", "", "the colour, as #rgb, #rrggbb, or a name: black, white, red, green, blue")
	pages := fs.String("pages", "all", "which pages")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	if *to == "" {
		return fmt.Errorf("-to is required: what colour should the text be?")
	}
	r, g, b, err := parseColour(*to)
	if err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.RecolourText(*pages, r, g, b); err != nil {
		return err
	}
	if err := save(d, fs.Arg(1)); err != nil {
		return err
	}
	// ⛔ Said out loud, and AFTER the write because that is when it is known.
	// A document whose text is all inside Form XObjects would otherwise come
	// back looking converted and be unchanged — the one failure a caller
	// cannot see by opening the result and glancing at it.
	if n := d.UnreachedText(); n > 0 {
		fmt.Fprintf(c.out, "%d drawing(s) were not recoloured: text inside a "+
			"form or an image is shared between pages, so recolouring it for "+
			"one page would change others\n", n)
	}
	return nil
}

// runOutlineText writes the text of the pages as paths.
func runOutlineText(c *context, args []string) error {
	fs := flags("outlinetext")
	pages := fs.String("pages", "all", "which pages")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := wantArgs(fs, 2, "<in.pdf> <out.pdf>"); err != nil {
		return err
	}
	d, err := c.open(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := d.OutlineText(*pages); err != nil {
		return err
	}
	if err := save(d, fs.Arg(1)); err != nil {
		return err
	}
	// Said after the write, because that is when it is known: an annotation's
	// appearance is not rewritten, and a caller who needs no font at all has to
	// hear that one was left.
	if n := d.OutlineSkipped(); n > 0 {
		fmt.Fprintf(c.out, "WARNING: %d annotation(s) still carry live text (a font in an appearance, "+
			"a nested form, or the text of a FreeText or form field): they were NOT outlined, "+
			"and the output is not free of fonts or searchable text\n", n)
	}
	return nil
}

// parseColour reads #rgb, #rrggbb, or one of a few names.
//
// ⛔ The names are the ones a person types when they mean "make it black
// again", and nothing more: a long colour list is a dictionary somebody has
// to maintain, and "#rrggbb" is what a design tool gives you anyway.
func parseColour(s string) (r, g, b float64, err error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "black":
		return 0, 0, 0, nil
	case "white":
		return 1, 1, 1, nil
	case "red":
		return 1, 0, 0, nil
	case "green":
		return 0, 1, 0, nil
	case "blue":
		return 0, 0, 1, nil
	}
	hex := strings.TrimPrefix(strings.TrimSpace(s), "#")
	switch len(hex) {
	case 3:
		// ⛔ Each digit is DOUBLED, not shifted: #f00 is ff0000, so the
		// component is 0xf*17 and not 0xf*16. A shift gives 240/255 for what
		// every browser and design tool calls full red.
		var v [3]int64
		for i := 0; i < 3; i++ {
			n, convErr := strconv.ParseInt(hex[i:i+1], 16, 32)
			if convErr != nil {
				return 0, 0, 0, fmt.Errorf("%q is not a colour", s)
			}
			v[i] = n * 17
		}
		return float64(v[0]) / 255, float64(v[1]) / 255, float64(v[2]) / 255, nil
	case 6:
		var v [3]int64
		for i := 0; i < 3; i++ {
			n, convErr := strconv.ParseInt(hex[i*2:i*2+2], 16, 32)
			if convErr != nil {
				return 0, 0, 0, fmt.Errorf("%q is not a colour", s)
			}
			v[i] = n
		}
		return float64(v[0]) / 255, float64(v[1]) / 255, float64(v[2]) / 255, nil
	}
	return 0, 0, 0, fmt.Errorf("%q is not a colour: say #rgb, #rrggbb, or a name", s)
}
