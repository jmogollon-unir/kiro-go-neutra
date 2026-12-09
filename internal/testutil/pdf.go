// Package testutil reúne utilidades que solo usan las pruebas.
package testutil

import (
	"bytes"
	"compress/zlib"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	streamRE = regexp.MustCompile(`(?s)stream\r?\n(.*?)\r?\nendstream`)
	textRE   = regexp.MustCompile(`\(((?:\\.|[^\\)])*)\)\s*Tj`)
	countRE  = regexp.MustCompile(`/Type /Pages\s*/Kids \[[^\]]*\]\s*/Count (\d+)`)
)

// cp1252High traduce los bytes 0x80-0x9F de Windows-1252 que no coinciden con Latin-1.
var cp1252High = map[byte]rune{0x80: '€', 0x85: '…', 0x91: '‘', 0x92: '’', 0x93: '“', 0x94: '”', 0x96: '–', 0x97: '—'}

func decodeCP1252(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if r, ok := cp1252High[s[i]]; ok {
			b.WriteRune(r)
		} else {
			b.WriteRune(rune(s[i])) // 0x20-0x7E y 0xA0-0xFF coinciden con Unicode
		}
	}
	return b.String()
}

func unescapePDF(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// PDFText devuelve el texto de todas las páginas de un PDF generado con fpdf
// (fuentes estándar en Windows-1252), un fragmento por línea.
func PDFText(t testing.TB, data []byte) string {
	t.Helper()
	var out []string
	for _, m := range streamRE.FindAllSubmatch(data, -1) {
		body := m[1]
		if zr, err := zlib.NewReader(bytes.NewReader(body)); err == nil {
			if inflated, err := io.ReadAll(zr); err == nil {
				body = inflated
			}
		}
		for _, tm := range textRE.FindAllSubmatch(body, -1) {
			out = append(out, decodeCP1252(unescapePDF(string(tm[1]))))
		}
	}
	return strings.Join(out, "\n")
}

// PDFPages devuelve el número de páginas que declara el PDF.
func PDFPages(t testing.TB, data []byte) int {
	t.Helper()
	m := countRE.FindSubmatch(data)
	if m == nil {
		t.Fatal("no se encontró /Count en el PDF")
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// CheckPDF comprueba que los datos tienen la estructura básica de un PDF.
func CheckPDF(t testing.TB, data []byte) {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		t.Fatalf("no empieza por la cabecera de un PDF: %q", data[:min(len(data), 20)])
	}
	if !bytes.HasSuffix(bytes.TrimSpace(data), []byte("%%EOF")) {
		t.Fatal("el PDF no termina con la marca de fin de archivo")
	}
}
