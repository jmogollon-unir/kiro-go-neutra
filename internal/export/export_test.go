package export

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/url"
	"strings"
	"testing"
	"time"

	"ticketflow/internal/models"
)

func TestParseFormat(t *testing.T) {
	for in, want := range map[string]Format{"csv": CSV, "CSV": CSV, " Pdf ": PDF, "zip": ZIP, "ZiP": ZIP} {
		if got, ok := ParseFormat(in); !ok || got != want {
			t.Errorf("ParseFormat(%q) = (%q, %v)", in, got, ok)
		}
	}
	for _, in := range []string{"", "xlsx", "csv,pdf", "csv;", ".csv", "exe", "c sv"} {
		if got, ok := ParseFormat(in); ok {
			t.Errorf("ParseFormat(%q) = %q, debía rechazarse", in, got)
		}
	}
}

func TestFormatMetadata(t *testing.T) {
	want := map[Format][2]string{
		CSV: {".csv", "text/csv; charset=utf-8"},
		PDF: {".pdf", "application/pdf"},
		ZIP: {".zip", "application/zip"},
	}
	for f, w := range want {
		if f.Extension() != w[0] || f.ContentType() != w[1] || f.Label() == "" || f.Label() == string(f) {
			t.Errorf("%s: %q %q %q", f, f.Extension(), f.ContentType(), f.Label())
		}
	}
	if len(Formats) != 3 {
		t.Errorf("formatos: %v", Formats)
	}
}

func sampleDocument(tickets []*models.Ticket) Document {
	return Document{
		CSV: func(w io.Writer) error { return TicketsCSV(w, tickets) },
		PDF: func(w io.Writer) error { return TicketsPDF(w, tickets, meta0) },
	}
}

func TestRenderSingleFormats(t *testing.T) {
	doc := sampleDocument([]*models.Ticket{ticket(1, "Uno")})

	csvRes, err := Render(CSV, "informe", t0, doc)
	if err != nil {
		t.Fatal(err)
	}
	if csvRes.FileName != "informe.csv" || csvRes.ContentType != "text/csv; charset=utf-8" || len(readCSV(t, csvRes.Body)) != 2 {
		t.Errorf("CSV: %q %q", csvRes.FileName, csvRes.ContentType)
	}

	pdfRes, err := Render(PDF, "informe", t0, doc)
	if err != nil {
		t.Fatal(err)
	}
	checkPDF(t, pdfRes.Body)
	if pdfRes.FileName != "informe.pdf" || pdfRes.ContentType != "application/pdf" || !strings.Contains(pdfText(t, pdfRes.Body), "Uno") {
		t.Errorf("PDF: %q %q", pdfRes.FileName, pdfRes.ContentType)
	}
}

func TestRenderZipContainsCSVAndPDF(t *testing.T) {
	tickets := []*models.Ticket{ticket(1, "Uno"), ticket(2, "Dos")}
	res, err := Render(ZIP, "mi informe", t0, sampleDocument(tickets))
	if err != nil {
		t.Fatal(err)
	}
	if res.FileName != "mi informe.zip" || res.ContentType != "application/zip" {
		t.Errorf("ZIP: %q %q", res.FileName, res.ContentType)
	}

	zr, err := zip.NewReader(bytes.NewReader(res.Body), int64(len(res.Body)))
	if err != nil {
		t.Fatalf("ZIP no válido: %v", err)
	}
	if len(zr.File) != 2 {
		t.Fatalf("el ZIP debe contener un CSV y un PDF, tiene %d archivos", len(zr.File))
	}
	files := map[string][]byte{}
	for _, f := range zr.File {
		if f.Method != zip.Deflate {
			t.Errorf("%s: método %d, se esperaba Deflate", f.Name, f.Method)
		}
		if !f.Modified.Equal(t0) {
			t.Errorf("%s: fecha de modificación %v", f.Name, f.Modified)
		}
		if strings.ContainsAny(f.Name, `/\`) {
			t.Errorf("el nombre de la entrada no debe llevar rutas: %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	csvBody, pdfBody := files["mi informe.csv"], files["mi informe.pdf"]
	if csvBody == nil || pdfBody == nil {
		t.Fatalf("nombres de las entradas: %v", zr.File)
	}
	if rows := readCSV(t, csvBody); len(rows) != 3 || rows[1][2] != "Uno" {
		t.Errorf("CSV del ZIP: %q", rows)
	}
	checkPDF(t, pdfBody)
	if text := pdfText(t, pdfBody); !strings.Contains(text, "Uno") || !strings.Contains(text, "Dos") {
		t.Errorf("PDF del ZIP:\n%s", text)
	}
	// El CSV del ZIP es idéntico al CSV suelto.
	single, _ := Render(CSV, "x", t0, sampleDocument(tickets))
	if !bytes.Equal(single.Body, csvBody) {
		t.Error("el CSV del ZIP debe ser el mismo que el exportado en CSV")
	}
}

func TestRenderErrors(t *testing.T) {
	boom := errors.New("fallo de disco")
	ok := func(io.Writer) error { return nil }
	for name, c := range map[string]struct {
		format Format
		doc    Document
	}{
		"CSV":              {CSV, Document{CSV: func(io.Writer) error { return boom }, PDF: ok}},
		"PDF":              {PDF, Document{CSV: ok, PDF: func(io.Writer) error { return boom }}},
		"ZIP con CSV roto": {ZIP, Document{CSV: func(io.Writer) error { return boom }, PDF: ok}},
		"ZIP con PDF roto": {ZIP, Document{CSV: ok, PDF: func(io.Writer) error { return boom }}},
	} {
		res, err := Render(c.format, "x", t0, c.doc)
		if !errors.Is(err, boom) || res != nil {
			t.Errorf("%s: (%v, %v), se esperaba el error original", name, res, err)
		}
	}
	if _, err := Render("docx", "x", t0, sampleDocument(nil)); err == nil {
		t.Error("un formato desconocido debe fallar")
	}
}

func TestSafeBaseName(t *testing.T) {
	const fallback = "tickets-2025-03-10"
	ok := map[string]string{
		"informe":                "informe",
		"  informe  ":            "informe",
		"Informe de marzo":       "Informe de marzo",
		"tickets-2025_03.v2":     "tickets-2025_03.v2",
		"Año 2025: resumen":      "", // «:» no se admite: va en la lista de rechazados
		"Resumen ñandú":          "Resumen ñandú",
		"日本語の報告":                 "日本語の報告",
		"informe.csv":            "informe", // la extensión del formato elegido se quita
		"INFORME.CSV":            "INFORME",
		"informe.pdf":            "informe.pdf", // otra extensión se conserva como parte del nombre
		"a":                      "a",
		strings.Repeat("ñ", 100): strings.Repeat("ñ", 100),
		"e\u0301":                "e\u0301", // letra con acento combinado
		"":                       fallback,
		"   ":                    fallback,
	}
	for in, want := range ok {
		if want == "" {
			continue
		}
		got, err := SafeBaseName(in, CSV, fallback)
		if err != nil || got != want {
			t.Errorf("SafeBaseName(%q) = (%q, %v), se esperaba %q", in, got, err, want)
		}
	}

	bad := []string{
		"../etc/passwd", "..", "...", "a/b", `a\b`, "/absoluto", `C:\ruta`, "a:b", ".oculto", "termina.", "doble..punto", "a..b",
		"con\nsalto", "con\rretorno", "con\x00nulo", "con\ttab", "comilla\"", "comilla'", "a;b", "a,b", "a=b", "a*b", "a?b", "a<b", "a>b", "a|b",
		"a%2e%2e", "a%00", "$(whoami)", "`ls`", "emoji😀", "a\u202eb", "a\u200bb", // control de dirección y espacio de ancho cero
		strings.Repeat("a", 101), strings.Repeat("ñ", 101),
		"CON", "con", "NUL", "aux", "PRN", "COM1", "lpt9", "CON.txt", "nul.backup",
		".csv", " .csv ", // queda vacío tras quitar la extensión
	}
	for _, in := range bad {
		got, err := SafeBaseName(in, CSV, fallback)
		if err == nil {
			t.Errorf("SafeBaseName(%q) = %q, debía rechazarse", in, got)
		} else if !errors.Is(err, ErrInvalidName) {
			t.Errorf("SafeBaseName(%q): el error debe ser ErrInvalidName: %v", in, err)
		}
	}
	// COM0 y LPT0 no son nombres reservados; COM10 tampoco.
	for _, in := range []string{"COM0", "COM10", "LPT0", "CONSOLA", "auxiliar"} {
		if _, err := SafeBaseName(in, CSV, fallback); err != nil {
			t.Errorf("SafeBaseName(%q) no debería rechazarse: %v", in, err)
		}
	}
	// La extensión que se quita depende del formato elegido.
	if got, _ := SafeBaseName("informe.zip", ZIP, fallback); got != "informe" {
		t.Errorf("informe.zip con formato zip: %q", got)
	}
	if got, _ := SafeBaseName("informe.zip", PDF, fallback); got != "informe.zip" {
		t.Errorf("informe.zip con formato pdf: %q", got)
	}
}

func TestSafeBaseNameResultNeverContainsPathOrControlCharacters(t *testing.T) {
	inputs := []string{"a", "informe de prueba", "x.y.z", "mes 03-2025", "ñ", "a b  c"}
	for _, in := range inputs {
		got, err := SafeBaseName(in, ZIP, "f")
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		for _, r := range got {
			if r < 0x20 || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
				t.Errorf("%q produjo un carácter peligroso %q", in, r)
			}
		}
		if strings.Contains(got, "..") || strings.HasPrefix(got, ".") {
			t.Errorf("%q produjo %q", in, got)
		}
	}
}

func TestContentDisposition(t *testing.T) {
	cases := map[string]string{
		"informe.csv":       `attachment; filename="informe.csv"; filename*=UTF-8''informe.csv`,
		"mi informe.pdf":    `attachment; filename="mi informe.pdf"; filename*=UTF-8''mi%20informe.pdf`,
		"resumen ñandú.zip": `attachment; filename="resumen _and_.zip"; filename*=UTF-8''resumen%20%C3%B1and%C3%BA.zip`,
		"日本.csv":            `attachment; filename="__.csv"; filename*=UTF-8''%E6%97%A5%E6%9C%AC.csv`,
		"a_b-c.d.csv":       `attachment; filename="a_b-c.d.csv"; filename*=UTF-8''a_b-c.d.csv`,
	}
	for in, want := range cases {
		if got := ContentDisposition(in); got != want {
			t.Errorf("ContentDisposition(%q):\n got %s\nwant %s", in, got, want)
		}
	}
}

func TestContentDispositionCannotBeBrokenByHostileNames(t *testing.T) {
	hostile := []string{
		"a\r\nSet-Cookie: x=1", "a\nX-Evil: 1", "a\"; filename=\"evil.exe", "a\\\"b", "x\x00y", "../../etc/passwd",
		"a; filename*=UTF-8''evil.exe", "a%0d%0aX: y", "'comillas'", "\u202e\u2066", strings.Repeat("ñ", 300),
	}
	for _, in := range hostile {
		got := ContentDisposition(in)
		if strings.ContainsAny(got, "\r\n\x00") {
			t.Errorf("%q: la cabecera contiene un salto de línea o un nulo: %q", in, got)
		}
		disp, params, err := mime.ParseMediaType(got)
		if err != nil || disp != "attachment" {
			t.Errorf("%q: cabecera no interpretable (%q, %v): %s", in, disp, err, got)
			continue
		}
		if len(params) != 1 {
			t.Errorf("%q: debe haber un único parámetro de nombre, hay %v", in, params)
		}
		name := params["filename"]
		if strings.ContainsAny(name, "/\\\r\n\"") {
			t.Errorf("%q: el nombre interpretado contiene caracteres peligrosos: %q", in, name)
		}
		// Lo que se envía en las dos formas es el mismo nombre, ya saneado.
		i := strings.Index(got, "filename*=UTF-8''")
		decoded, err := url.PathUnescape(got[i+len("filename*=UTF-8''"):])
		if err != nil || decoded != name {
			t.Errorf("%q: el nombre codificado (%q) y el interpretado (%q) deben coincidir (%v)", in, decoded, name, err)
		}
	}
}

func TestContentDispositionKeepsValidatedNamesUnchanged(t *testing.T) {
	for _, in := range []string{"informe", "Informe de marzo 2025", "resumen ñandú", "日本語の報告", "a_b-c.d", "e\u0301"} {
		name, err := SafeBaseName(in, CSV, "x")
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		got := ContentDisposition(name + ".csv")
		_, params, err := mime.ParseMediaType(got)
		if err != nil || params["filename"] != name+".csv" {
			t.Errorf("%q: el nombre cambió: (%q, %v) en %s", in, params["filename"], err, got)
		}
	}
}

func TestCleanFileName(t *testing.T) {
	for in, want := range map[string]string{
		"informe.csv": "informe.csv", "ñandú": "ñandú", "a/b": "a_b", `a\b`: "a_b", `a"b`: "a_b", "a\nb": "a_b", "a\r\nb": "a__b",
		"a\x00b": "a_b", "a\u202eb": "a_b", "a\xffb": "a_b", "../x": ".._x",
	} {
		if got := cleanFileName(in); got != want {
			t.Errorf("cleanFileName(%q) = %q, se esperaba %q", in, got, want)
		}
	}
}

func TestRenderedFileNameIsAlwaysSafe(t *testing.T) {
	name, err := SafeBaseName("Informe 03.2025", ZIP, "x")
	if err != nil {
		t.Fatal(err)
	}
	res, err := Render(ZIP, name, time.Now(), sampleDocument(nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.FileName != "Informe 03.2025.zip" {
		t.Errorf("nombre: %q", res.FileName)
	}
	if h := ContentDisposition(res.FileName); !strings.Contains(h, `filename="Informe 03.2025.zip"`) {
		t.Errorf("cabecera: %s", h)
	}
}
