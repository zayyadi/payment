package recon

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// FileSettlementSource reads a settlement CSV exported by hand or by an upstream
// job. The format is a header row followed by
// `reference,amount,status,settled_at`, where `amount` is kobo and `settled_at`
// is optional RFC 3339. The business date argument is ignored: the file is
// assumed to cover the run's date.
type FileSettlementSource struct {
	Path string
}

// Fetch parses the file.
func (s FileSettlementSource) Fetch(_ context.Context, _ time.Time) ([]SettlementRow, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, fmt.Errorf("recon: open settlement file: %w", err)
	}
	defer f.Close()
	return ParseSettlementCSV(f)
}

// ParseSettlementCSV parses settlement rows from a CSV reader.
func ParseSettlementCSV(r io.Reader) ([]SettlementRow, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("recon: read settlement csv: %w", err)
	}
	if len(records) == 0 {
		return nil, nil
	}

	start := 0
	if len(records[0]) > 0 && strings.EqualFold(strings.TrimSpace(records[0][0]), "reference") {
		start = 1 // skip header
	}

	out := make([]SettlementRow, 0, len(records)-start)
	for i := start; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 2 {
			return nil, fmt.Errorf("recon: settlement row %d: need at least reference,amount", i+1)
		}
		amount, err := strconv.ParseInt(strings.TrimSpace(rec[1]), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("recon: settlement row %d: amount: %w", i+1, err)
		}
		row := SettlementRow{Reference: strings.TrimSpace(rec[0]), Amount: amount}
		if len(rec) > 2 {
			row.Status = strings.TrimSpace(rec[2])
		}
		if len(rec) > 3 && strings.TrimSpace(rec[3]) != "" {
			t, err := time.Parse(time.RFC3339, strings.TrimSpace(rec[3]))
			if err != nil {
				return nil, fmt.Errorf("recon: settlement row %d: settled_at: %w", i+1, err)
			}
			row.SettledAt = t
		}
		out = append(out, row)
	}
	return out, nil
}
