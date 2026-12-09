// Package export genera los documentos de las exportaciones (CSV, PDF y ZIP)
// y valida el nombre del archivo de salida. No conoce HTTP ni la base de datos.
package export

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Format es el formato de una exportación.
type Format string

const (
	CSV Format = "csv"
	PDF Format = "pdf"
	ZIP Format = "zip"
)

// Formats son los formatos admitidos.
var Formats = []Format{CSV, PDF, ZIP}

// ParseFormat interpreta un formato sin distinguir mayúsculas ni espacios.
func ParseFormat(s string) (Format, bool) {
	f := Format(strings.ToLower(strings.TrimSpace(s)))
	for _, v := range Formats {
		if f == v {
			return f, true
		}
	}
	return "", false
}

// Extension es la extensión del archivo, con el punto.
func (f Format) Extension() string { return "." + string(f) }

// ContentType es el tipo MIME de la respuesta.
func (f Format) ContentType() string {
	switch f {
	case CSV:
		return "text/csv; charset=utf-8"
	case PDF:
		return "application/pdf"
	case ZIP:
		return "application/zip"
	}
	return "application/octet-stream"
}

// Label es el nombre del formato para mostrarlo en el panel.
func (f Format) Label() string {
	switch f {
	case CSV:
		return "CSV (hoja de cálculo)"
	case PDF:
		return "PDF (resumen)"
	case ZIP:
		return "ZIP (CSV y PDF)"
	}
	return string(f)
}

// Document sabe escribir un mismo contenido en CSV y en PDF.
type Document struct {
	CSV func(io.Writer) error
	PDF func(io.Writer) error
}

// Result es un archivo listo para enviar.
type Result struct {
	ContentType string
	// FileName incluye la extensión.
	FileName string
	Body     []byte
}

// Render genera el archivo en el formato pedido. baseName debe haberse validado
// con SafeBaseName. En ZIP, el archivo contiene <baseName>.csv y <baseName>.pdf
// con la fecha de modificación indicada.
func Render(format Format, baseName string, modified time.Time, doc Document) (*Result, error) {
	var buf bytes.Buffer
	switch format {
	case CSV:
		if err := doc.CSV(&buf); err != nil {
			return nil, fmt.Errorf("generar CSV: %w", err)
		}
	case PDF:
		if err := doc.PDF(&buf); err != nil {
			return nil, fmt.Errorf("generar PDF: %w", err)
		}
	case ZIP:
		zw := zip.NewWriter(&buf)
		for _, entry := range []struct {
			ext   string
			write func(io.Writer) error
		}{{CSV.Extension(), doc.CSV}, {PDF.Extension(), doc.PDF}} {
			w, err := zw.CreateHeader(&zip.FileHeader{Name: baseName + entry.ext, Method: zip.Deflate, Modified: modified})
			if err != nil {
				return nil, fmt.Errorf("crear %s en el ZIP: %w", entry.ext, err)
			}
			if err := entry.write(w); err != nil {
				return nil, fmt.Errorf("generar %s: %w", entry.ext, err)
			}
		}
		if err := zw.Close(); err != nil {
			return nil, fmt.Errorf("cerrar el ZIP: %w", err)
		}
	default:
		return nil, fmt.Errorf("formato no admitido: %q", format)
	}
	return &Result{ContentType: format.ContentType(), FileName: baseName + format.Extension(), Body: buf.Bytes()}, nil
}

// ---------- Nombre del archivo ----------

const maxBaseNameLen = 100

// ErrInvalidName indica un nombre de archivo no permitido.
var ErrInvalidName = errors.New("nombre de archivo no válido")

// reservedNames son nombres de dispositivo de Windows, que no se pueden usar como archivo.
var reservedNames = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true}

func isReserved(base string) bool {
	stem := base
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	stem = strings.ToUpper(strings.TrimSpace(stem))
	if reservedNames[stem] {
		return true
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
		return true
	}
	return false
}

// SafeBaseName valida el nombre que elige el usuario para el archivo de salida
// y devuelve el nombre sin extensión (la extensión la pone el servidor). Si
// input está vacío devuelve fallback, que debe ser un nombre válido.
//
// Se admiten letras (también con acentos), números, espacios, guion, guion bajo
// y punto, hasta 100 caracteres. Se rechazan separadores de ruta, comillas,
// caracteres de control y cualquier otro símbolo, y los nombres que empiezan o
// terminan en punto o espacio, contienen «..» o son nombres reservados de Windows.
// Si el usuario escribe la extensión del formato elegido, se quita para no duplicarla.
func SafeBaseName(input string, format Format, fallback string) (string, error) {
	name := strings.TrimSpace(input)
	if name == "" {
		return fallback, nil
	}
	if ext := format.Extension(); len(name) > len(ext) && strings.EqualFold(name[len(name)-len(ext):], ext) {
		name = strings.TrimSpace(name[:len(name)-len(ext)])
	}
	if name == "" || utf8.RuneCountInString(name) > maxBaseNameLen {
		return "", fmt.Errorf("%w: debe tener entre 1 y %d caracteres", ErrInvalidName, maxBaseNameLen)
	}
	for _, r := range name {
		ok := unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == ' ' || r == '-' || r == '_' || r == '.'
		if !ok {
			return "", fmt.Errorf("%w: solo se admiten letras, números, espacios, guiones, guiones bajos y puntos", ErrInvalidName)
		}
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.Contains(name, "..") {
		return "", fmt.Errorf("%w: no puede empezar ni terminar en punto ni contener «..»", ErrInvalidName)
	}
	if isReserved(name) {
		return "", fmt.Errorf("%w: es un nombre reservado", ErrInvalidName)
	}
	return name, nil
}

// cleanFileName sustituye por «_» todo lo que no debe aparecer en el nombre de
// un archivo descargado: caracteres de control (incluidos saltos de línea),
// de formato (como el que invierte el sentido del texto), separadores de ruta,
// comillas y bytes que no son UTF-8 válido. Un nombre ya validado con
// SafeBaseName no cambia.
func cleanFileName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\"`, r) {
			return '_'
		}
		return r
	}, name)
}

// ContentDisposition construye la cabecera Content-Disposition de una descarga.
// Aunque el nombre ya se valida, aquí se vuelve a sanear y escapar para que
// ninguna entrada pueda romper la cabecera ni proponer una ruta: el nombre ASCII
// sustituye por «_» todo lo que no sea alfanumérico, y el nombre completo va
// codificado según RFC 5987.
func ContentDisposition(fileName string) string {
	var ascii, encoded strings.Builder
	for _, b := range []byte(cleanFileName(fileName)) {
		switch {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b == '.', b == '-', b == '_':
			ascii.WriteByte(b)
			encoded.WriteByte(b)
		case b == ' ':
			ascii.WriteByte(' ')
			fmt.Fprintf(&encoded, "%%%02X", b)
		default:
			// Un carácter no ASCII ocupa varios bytes; solo el primero deja un «_».
			if b < 0x80 || b >= 0xC0 {
				ascii.WriteByte('_')
			}
			fmt.Fprintf(&encoded, "%%%02X", b)
		}
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii.String(), encoded.String())
}
