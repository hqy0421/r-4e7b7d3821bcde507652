package httpapi

import (
	"log/slog"
	"net/http"
	"net/url"

	"languagerelay/internal/analysis"
	"languagerelay/internal/evidence"
	"languagerelay/internal/replay"
)

func (d workbench) reviewCSV(w http.ResponseWriter, req *http.Request) {
	viewHeaders(w)
	snap, ok := d.load(w, req)
	if !ok {
		return
	}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid query encoding")
		return
	}
	filter, err := parseBriefing(query)
	if err != nil {
		problem(w, http.StatusBadRequest, err.Error())
		return
	}
	scope, ok := parseScope(w, copyQuery(req, query), snap.Show)
	if !ok {
		return
	}
	sheet, err := d.notes.Load(snap.Show.ID)
	if err != nil {
		noteError(w, err)
		return
	}
	scope.Withdrawals = make([]replay.Withdrawal, 0, len(sheet.Withdrawals))
	for _, withdrawal := range sheet.Withdrawals {
		scope.Withdrawals = append(scope.Withdrawals, replay.Withdrawal{
			ID:          withdrawal.ID,
			HandoffID:   withdrawal.HandoffID,
			EffectiveMS: withdrawal.EffectiveMS,
			Reason:      withdrawal.Reason,
		})
	}
	report := analysis.Select(replay.Run(snap.Show, scope), filter)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+snap.Show.ID+"-review.csv")
	if err := evidence.WriteReviewCSV(w, report, snap.SHA256); err != nil {
		slog.Warn("stream review list", "show", snap.Show.ID, "error", err)
	}
}
