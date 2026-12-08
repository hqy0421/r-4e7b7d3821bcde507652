package httpapi_test

import (
	"encoding/json"
	"strings"
	"testing"

	"languagerelay/internal/analysis"
	"languagerelay/internal/notebook"
	"languagerelay/internal/replay"
)

// wdFindResult locates one demand result inside a desk report.
func wdFindResult(t *testing.T, view analysis.DeskReport, demandID string) replay.Result {
	t.Helper()
	for _, result := range view.Replay.Results {
		if result.Demand.ID == demandID {
			return result
		}
	}
	t.Fatalf("demand %s missing from desk report", demandID)
	return replay.Result{}
}

func wdCandidate(result replay.Result, handoffID string) *replay.Candidate {
	for i := range result.Candidates {
		if result.Candidates[i].ID == handoffID {
			return &result.Candidates[i]
		}
	}
	return nil
}

// TestWithdrawalRegistrationAndAsOfReplay drives the full workbench withdrawal
// flow over HTTP: register one exact output with an effective moment, verify
// pre-effective replays keep the original chain, post-effective replays
// retract only dependent results with exact-hop fault attribution, validate
// input/concurrency rules, and survive reopening the notebook store.
func TestWithdrawalRegistrationAndAsOfReplay(t *testing.T) {
	dir := t.TempDir()
	api := openDesk(t, dir)
	checkCode(t, input(api, "POST", "/shows", forum(t)), 201)

	introPath := work + "/view?segment=intro"

	// Baseline: the canonical 1800 ms chain is the delivered German result.
	baseline := decode[analysis.DeskReport](t, request(api, "GET", introPath+"&at_ms=1800", nil))
	baseDE := wdFindResult(t, baseline, "intro-de")
	if baseDE.Status != replay.Covered || baseDE.SelectedID != "intro-relay-de" || len(baseDE.Chain) != 2 {
		t.Fatalf("baseline chain wrong: %+v", baseDE)
	}
	if len(baseline.Replay.Withdrawn) != 0 {
		t.Fatalf("baseline must have no withdrawals: %v", baseline.Replay.Withdrawn)
	}

	// Register exactly one withdrawal against the exact recorded output.
	register := []byte(`{"version":0,"handoff_id":"intro-relay-de","effective_at_ms":2000,` +
		`"reason":"现场通知：德语译出 intro-relay-de 撤回，旧链保留复核"}`)
	created := input(api, "POST", work+"/withdrawals", register)
	checkCode(t, created, 201)
	record := decode[notebook.Record](t, created)
	if record.Version != 1 || len(record.Withdrawals) != 1 {
		t.Fatalf("unexpected record after registration: %+v", record)
	}
	wd := record.Withdrawals[0]
	if wd.ID == "" || wd.HandoffID != "intro-relay-de" || wd.EffectiveMS != 2000 || wd.Reason == "" {
		t.Fatalf("withdrawal record malformed: %+v", wd)
	}

	// The list endpoint returns the same persisted sheet.
	listed := request(api, "GET", work+"/withdrawals", nil)
	checkCode(t, listed, 200)
	sheet := decode[notebook.Record](t, listed)
	if len(sheet.Withdrawals) != 1 || sheet.Withdrawals[0].ID != wd.ID {
		t.Fatalf("list withdrawals mismatch: %+v", sheet.Withdrawals)
	}

	// Before the effective moment (1999 < 2000): the original chain is still
	// adjudicated as historical fact and the withdrawal is not active.
	past := decode[analysis.DeskReport](t, request(api, "GET", introPath+"&at_ms=1999", nil))
	pastDE := wdFindResult(t, past, "intro-de")
	if pastDE.Status != replay.Covered || pastDE.SelectedID != "intro-relay-de" || len(pastDE.Chain) != 2 {
		t.Fatalf("pre-effective replay must preserve original chain: %+v", pastDE)
	}
	if len(past.Replay.Withdrawn) != 0 {
		t.Fatalf("withdrawal active before effective time: %v", past.Replay.Withdrawn)
	}

	// At the inclusive effective moment: the dependent demand is broken, the
	// withdrawn candidate carries output_withdrawn at the exact hop and the
	// withdrawal record id; the other candidate keeps its own original fault.
	now := decode[analysis.DeskReport](t, request(api, "GET", introPath+"&at_ms=2000", nil))
	nowDE := wdFindResult(t, now, "intro-de")
	if nowDE.Status != replay.Broken || nowDE.SelectedID != "" || len(nowDE.Chain) != 0 {
		t.Fatalf("post-effective demand must not deliver: %+v", nowDE)
	}
	wdCand := wdCandidate(nowDE, "intro-relay-de")
	if wdCand == nil || wdCand.Fault == nil ||
		wdCand.Fault.Code != replay.OutputWithdrawn ||
		wdCand.Fault.AtHop != "intro-relay-de" || wdCand.Fault.RelatedID != wd.ID {
		t.Fatalf("withdrawn candidate fault wrong: %+v", wdCand)
	}
	early := wdCandidate(nowDE, "intro-early-de")
	if early == nil || early.Fault == nil || early.Fault.Code != "heard_before_ready" {
		t.Fatalf("non-withdrawn candidate must retain its original verdict: %+v", early)
	}
	if got := strings.Join(now.Replay.Withdrawn, ","); got != "intro-relay-de" {
		t.Fatalf("report withdrawn list = %q", got)
	}

	// At the default latest clock the withdrawal stays in force and demands
	// that never depend on the output proceed exactly as before.
	full := decode[analysis.DeskReport](t, request(api, "GET", work+"/view", nil))
	fullDE := wdFindResult(t, full, "intro-de")
	if fullDE.Status != replay.Broken || fullDE.SelectedID != "" {
		t.Fatalf("latest view still delivers withdrawn chain: %+v", fullDE)
	}
	fr := wdFindResult(t, full, "intro-fr")
	if fr.Status != replay.Covered || fr.SelectedID != "intro-direct-fr" {
		t.Fatalf("unrelated demand changed: %+v", fr)
	}

	// The plain archive replay route mounted under the same workbench mux
	// honors the notebook registration too.
	baseRes := request(api, "GET", "/shows/harbor-forum/replay?segment=intro&at_ms=2000", nil)
	checkCode(t, baseRes, 200)
	var baseReport replay.Report
	if err := json.NewDecoder(baseRes.Body).Decode(&baseReport); err != nil {
		t.Fatal(err)
	}
	var baseRouteDE replay.Result
	for _, r := range baseReport.Results {
		if r.Demand.ID == "intro-de" {
			baseRouteDE = r
		}
	}
	if baseRouteDE.Status != replay.Broken || baseRouteDE.SelectedID != "" {
		t.Fatalf("base replay route ignored withdrawal: %+v", baseRouteDE)
	}

	// Formal briefing: before activation no register; at/after activation the
	// register names the exact output and the Chinese withdrawal verdict.
	pastBrief := request(api, "GET", work+"/briefing?segment=intro&at_ms=1800&target=de", nil)
	checkCode(t, pastBrief, 200)
	if strings.Contains(pastBrief.Body.String(), "撤回登记") {
		t.Fatal("briefing at 1800 must not show an active withdrawal register")
	}
	nowBrief := request(api, "GET", work+"/briefing?segment=intro&at_ms=2000&target=de", nil)
	checkCode(t, nowBrief, 200)
	briefHTML := nowBrief.Body.String()
	for _, want := range []string{"撤回登记", "intro-relay-de", "2000 ms", "该译台输出已被手记撤回"} {
		if !strings.Contains(briefHTML, want) {
			t.Fatalf("briefing missing %q", want)
		}
	}

	// The current-list CSV applies the same retraction.
	csvRes := request(api, "GET", work+"/review.csv?target=de", nil)
	checkCode(t, csvRes, 200)
	if body := csvRes.Body.String(); !strings.Contains(body, "output_withdrawn") ||
		!strings.Contains(body, "intro-de") {
		t.Fatalf("review CSV did not carry withdrawal verdict:\n%s", body)
	}

	// Input validation and optimistic concurrency.
	badTarget := input(api, "POST", work+"/withdrawals",
		[]byte(`{"version":1,"handoff_id":"intro-missing","effective_at_ms":2000}`))
	checkCode(t, badTarget, 400)
	badTime := input(api, "POST", work+"/withdrawals",
		[]byte(`{"version":1,"handoff_id":"intro-relay-de","effective_at_ms":99999999}`))
	checkCode(t, badTime, 400)
	unknownField := input(api, "POST", work+"/withdrawals",
		[]byte(`{"version":1,"handoff_id":"intro-relay-de","effective_at_ms":2000,"bogus":true}`))
	checkCode(t, unknownField, 400)
	stale := input(api, "POST", work+"/withdrawals",
		[]byte(`{"version":0,"handoff_id":"intro-pivot","effective_at_ms":2000}`))
	checkCode(t, stale, 409)
	wrongType := request(api, "POST", work+"/withdrawals", []byte(`{"version":1}`))
	checkCode(t, wrongType, 415)

	// Reopen the workbench against the same directory: the registration is
	// durable and still adjudicated from the persisted notebook.
	reopened := openDesk(t, dir)
	persisted := decode[notebook.Record](t, request(reopened, "GET", work+"/withdrawals", nil))
	if persisted.Version != 1 || len(persisted.Withdrawals) != 1 || persisted.Withdrawals[0].ID != wd.ID {
		t.Fatalf("withdrawal did not survive reopen: %+v", persisted)
	}
	afterRestart := decode[analysis.DeskReport](t,
		request(reopened, "GET", introPath+"&at_ms=2000", nil))
	restartDE := wdFindResult(t, afterRestart, "intro-de")
	restartCand := wdCandidate(restartDE, "intro-relay-de")
	if restartDE.Status != replay.Broken || restartCand == nil ||
		restartCand.Fault == nil || restartCand.Fault.RelatedID != wd.ID {
		t.Fatalf("withdrawal not applied after reopen: %+v", restartDE)
	}
}
