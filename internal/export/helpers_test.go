package export

import (
	"testing"
	"time"

	"ticketflow/internal/models"
	"ticketflow/internal/testutil"
)

var (
	t0    = time.Date(2025, 3, 10, 12, 0, 0, 0, time.UTC)
	meta0 = Meta{GeneratedAt: t0, GeneratedBy: "Ana Pérez"}
)

func ptr(id int64) *int64 { return &id }

func ticket(id int64, title string) *models.Ticket {
	return &models.Ticket{
		ID: id, OrganizationID: 1, OrganizationName: "Acme", Title: title, Description: "Descripción de " + title,
		Priority: models.PriorityMedium, Status: models.StatusOpen, Category: "general", Tags: []string{},
		CreatorID: 3, CreatorName: "Carlos", CreatedAt: time.Date(2025, 2, 1, 14, 45, 0, 0, time.UTC), UpdatedAt: time.Date(2025, 2, 2, 8, 0, 0, 0, time.UTC),
	}
}

// Extracción de texto de un PDF: ver internal/testutil.
func pdfText(t *testing.T, data []byte) string { t.Helper(); return testutil.PDFText(t, data) }
func pdfPages(t *testing.T, data []byte) int   { t.Helper(); return testutil.PDFPages(t, data) }
func checkPDF(t *testing.T, data []byte)       { t.Helper(); testutil.CheckPDF(t, data) }
