package recon

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Job runs the reconciler daily. It reconciles the previous WAT (Africa/Lagos)
// calendar day at startup and then once per interval.
type Job struct {
	reconciler *Reconciler
	interval   time.Duration
	now        func() time.Time
	log        *slog.Logger
}

// NewJob builds the daily reconciliation job (default interval 24h).
func NewJob(r *Reconciler, interval time.Duration, log *slog.Logger) *Job {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	if log == nil {
		log = slog.Default()
	}
	return &Job{reconciler: r, interval: interval, now: time.Now, log: log}
}

// Run reconciles until ctx is cancelled.
func (j *Job) Run(ctx context.Context) {
	j.Tick(ctx)
	ticker := time.NewTicker(j.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			j.log.Info("recon job stopped")
			return
		case <-ticker.C:
			j.Tick(ctx)
		}
	}
}

// Tick performs one pass and logs the report.
func (j *Job) Tick(ctx context.Context) {
	report, err := j.RunOnce(ctx)
	if err != nil {
		j.log.Error("recon run failed", "error", err)
		return
	}
	j.log.Info("recon complete",
		"business_date", report.BusinessDate.Format(time.RFC3339),
		"settlement_rows", report.SettlementRows,
		"ledger_rows", report.LedgerRows,
		"matched", report.Matched,
		"auto_resolved", report.AutoResolved,
		"exceptions", len(report.Exceptions))
}

// RunOnce reconciles the previous WAT calendar day. Exported for tests.
func (j *Job) RunOnce(ctx context.Context) (Report, error) {
	day := startOfDayWAT(j.now()).AddDate(0, 0, -1)
	return j.reconciler.Run(ctx, day)
}

// wat is Nigeria time (WAT = UTC+1); Nigeria has no DST, so a fixed zone avoids
// depending on tzdata in the runtime image.
var wat = time.FixedZone("WAT", 60*60)

func startOfDayWAT(now time.Time) time.Time {
	n := now.In(wat)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, wat)
}

// ParseBusinessDate parses "YYYY-MM-DD" as 00:00 WAT.
func ParseBusinessDate(s string) (time.Time, error) {
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), wat)
	if err != nil {
		return time.Time{}, fmt.Errorf("recon: invalid date %q (want YYYY-MM-DD)", s)
	}
	return t, nil
}

// PreviousBusinessDay returns the start of the previous WAT calendar day.
func PreviousBusinessDay(now time.Time) time.Time {
	return startOfDayWAT(now).AddDate(0, 0, -1)
}
