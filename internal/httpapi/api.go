package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"languagerelay/internal/archive"
	"languagerelay/internal/evidence"
	"languagerelay/internal/ingest"
	"languagerelay/internal/model"
	"languagerelay/internal/notebook"
	"languagerelay/internal/replay"
)

const maxBody = 2 << 20

type API struct {
	store *archive.Store
	notes *notebook.Store
}

func New(store *archive.Store) http.Handler {
	return API{store: store}.Handler()
}

// Handler builds the archive-facing routes. When notes is set (the workbench
// process), replay and evidence also adjudicate registered withdrawals with
// their as-of semantics; with nil notes the routes stay the pure archive
// replay used by tests and embedders.
func (api API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /shows", api.list)
	mux.HandleFunc("POST /shows", api.create)
	mux.HandleFunc("GET /shows/{id}", api.source)
	mux.HandleFunc("GET /shows/{id}/replay", api.review)
	mux.HandleFunc("GET /shows/{id}/evidence", api.export)
	return mux
}

// scopeWithWithdrawals loads the show notebook and attaches every withdrawal
// record to the replay scope; the engine decides which are in force at the
// scope cutoff. A missing notebook file simply means no withdrawals.
func (api API) scopeWithWithdrawals(w http.ResponseWriter, req *http.Request, snap archive.Snapshot, scope replay.Scope) (replay.Scope, bool) {
	if api.notes == nil {
		return scope, true
	}
	sheet, err := api.notes.Load(snap.Show.ID)
	if err != nil {
		noteError(w, err)
		return scope, false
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
	return scope, true
}

func (api API) create(w http.ResponseWriter, req *http.Request) {
	body := http.MaxBytesReader(w, req.Body, maxBody)
	defer body.Close()
	show, err := ingest.Decode(body)
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			problem(w, http.StatusRequestEntityTooLarge, "show document exceeds 2 MiB")
		} else {
			problem(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	snap, err := api.store.Create(show)
	switch {
	case errors.Is(err, archive.ErrExists):
		problem(w, http.StatusConflict, err.Error())
	case err != nil:
		archiveError(w, err)
	default:
		w.Header().Set("Location", "/shows/"+snap.Show.ID)
		writeJSON(w, http.StatusCreated, map[string]string{"id": snap.Show.ID, "snapshot_sha256": snap.SHA256})
	}
}

func (api API) list(w http.ResponseWriter, _ *http.Request) {
	items, err := api.store.List()
	if err != nil {
		archiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]string{"shows": items})
}

func (api API) source(w http.ResponseWriter, req *http.Request) {
	snap, ok := api.load(w, req)
	if ok {
		writeJSON(w, http.StatusOK, snap.Show)
	}
}

func (api API) review(w http.ResponseWriter, req *http.Request) {
	snap, ok := api.load(w, req)
	if !ok {
		return
	}
	scope, ok := parseScope(w, req, snap.Show)
	if !ok {
		return
	}
	scope, ok = api.scopeWithWithdrawals(w, req, snap, scope)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, replay.Run(snap.Show, scope))
}

func (api API) export(w http.ResponseWriter, req *http.Request) {
	snap, ok := api.load(w, req)
	if !ok {
		return
	}
	scope, ok := parseScope(w, req, snap.Show)
	if !ok {
		return
	}
	scope, ok = api.scopeWithWithdrawals(w, req, snap, scope)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename="+snap.Show.ID+"-evidence.csv")
	if err := evidence.WriteCSV(w, snap, scope); err != nil {
		slog.Warn("stream evidence", "error", err, "show", snap.Show.ID)
	}
}

func (api API) load(w http.ResponseWriter, req *http.Request) (archive.Snapshot, bool) {
	id := req.PathValue("id")
	if !ingest.ValidKey(id) {
		problem(w, http.StatusBadRequest, "invalid show id")
		return archive.Snapshot{}, false
	}
	snap, err := api.store.Load(id)
	if errors.Is(err, archive.ErrMissing) {
		problem(w, http.StatusNotFound, err.Error())
	} else if err != nil {
		archiveError(w, err)
	} else {
		w.Header().Set("X-Snapshot-SHA256", snap.SHA256)
	}
	return snap, err == nil
}

func parseScope(w http.ResponseWriter, req *http.Request, show model.Show) (replay.Scope, bool) {
	scope := replay.Scope{}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		problem(w, http.StatusBadRequest, "invalid query encoding")
		return scope, false
	}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			problem(w, http.StatusBadRequest, "expected one value for "+key)
			return scope, false
		}
		switch key {
		case "at_ms":
			ms, err := strconv.ParseInt(values[0], 10, 64)
			if err != nil || ms < 0 || ms > model.MaxMS {
				problem(w, http.StatusBadRequest, "invalid at_ms")
				return scope, false
			}
			scope.AtMS = &ms
		case "segment":
			scope.SegmentID = values[0]
		default:
			problem(w, http.StatusBadRequest, "unknown query parameter "+key)
			return scope, false
		}
	}
	if scope.SegmentID != "" {
		for _, origin := range show.Segments {
			if origin.ID == scope.SegmentID {
				return scope, true
			}
		}
		problem(w, http.StatusNotFound, "segment does not exist")
		return scope, false
	}
	return scope, true
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Warn("write JSON", "error", err)
	}
}

func problem(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"error": message})
}

func archiveError(w http.ResponseWriter, err error) {
	slog.Error("read or write archive", "error", err)
	problem(w, http.StatusInternalServerError, "archive unavailable")
}
