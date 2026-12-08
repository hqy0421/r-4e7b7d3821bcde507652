package replay

import (
	"testing"

	"languagerelay/internal/model"
)

func withdrawalShow() model.Show {
	return model.Show{
		ID: "withdrawal-unit",
		Segments: []model.Segment{
			{ID: "a", Speaker: "reader", Language: "es", AtMS: 0},
		},
		Demands: []model.Demand{
			{ID: "d-de", SegmentID: "a", Target: "de", BudgetMS: 1000},
			{ID: "d-fr", SegmentID: "a", Target: "fr", BudgetMS: 1000},
		},
		Windows: []model.Window{
			{ID: "w-es-en", Booth: "mesa", From: "es", To: "en", StartMS: 0, EndMS: 2000},
			{ID: "w-en-de", Booth: "bruecke", From: "en", To: "de", StartMS: 0, EndMS: 2000},
			{ID: "w-es-fr", Booth: "salon", From: "es", To: "fr", StartMS: 0, EndMS: 2000},
		},
		Handoffs: []model.Handoff{
			{ID: "pivot", SegmentID: "a", Booth: "mesa", From: "es", To: "en", HeardMS: 10, VoicedMS: 20},
			{ID: "relay-de", SegmentID: "a", ParentID: "pivot", Booth: "bruecke", From: "en", To: "de", HeardMS: 30, VoicedMS: 40},
			{ID: "alt-de", SegmentID: "a", ParentID: "pivot", Booth: "bruecke", From: "en", To: "de", HeardMS: 35, VoicedMS: 45},
			{ID: "direct-fr", SegmentID: "a", Booth: "salon", From: "es", To: "fr", HeardMS: 5, VoicedMS: 15},
		},
	}
}

func atPtr(ms int64) *int64 { return &ms }

func resultFor(t *testing.T, report Report, demandID string) Result {
	t.Helper()
	for _, result := range report.Results {
		if result.Demand.ID == demandID {
			return result
		}
	}
	t.Fatalf("demand %s missing from report", demandID)
	return Result{}
}

func TestWithdrawalInertBeforeEffectiveMoment(t *testing.T) {
	show := withdrawalShow()
	wd := []Withdrawal{{ID: "w1", HandoffID: "relay-de", EffectiveMS: 100}}

	// At the chain completion time but before the withdrawal is effective,
	// the original selection is reproduced exactly as without withdrawals.
	with := Run(show, Scope{AtMS: atPtr(40), Withdrawals: wd})
	without := Run(show, Scope{AtMS: atPtr(40)})
	got := resultFor(t, with, "d-de")
	want := resultFor(t, without, "d-de")
	if got.Status != Covered || got.SelectedID != "relay-de" || len(got.Chain) != 2 {
		t.Fatalf("pre-effective replay changed: %+v", got)
	}
	if got.SelectedID != want.SelectedID || got.Status != want.Status || len(got.Candidates) != len(want.Candidates) {
		t.Fatalf("pre-effective report diverged from plain replay: %+v vs %+v", got, want)
	}
	if len(with.Withdrawn) != 0 {
		t.Fatalf("withdrawal should not be active before effective time: %v", with.Withdrawn)
	}
}

func TestWithdrawalOfSelectedOutputSwitchesToValidAlternative(t *testing.T) {
	show := withdrawalShow()
	wd := []Withdrawal{{ID: "w1", HandoffID: "relay-de", EffectiveMS: 40}}

	report := Run(show, Scope{AtMS: atPtr(45), Withdrawals: wd})
	de := resultFor(t, report, "d-de")
	// relay-de (voiced 40) was the earliest valid winner; it is retracted at
	// the inclusive effective moment 40, so the later valid alt-de takes over.
	if de.Status != Covered || de.SelectedID != "alt-de" || len(de.Chain) != 2 {
		t.Fatalf("alternative was not selected: %+v", de)
	}
	if de.Chain[1].ID != "alt-de" {
		t.Fatalf("unexpected chain: %+v", de.Chain)
	}
	var withdrawnCandidate *Candidate
	for i := range de.Candidates {
		if de.Candidates[i].ID == "relay-de" {
			withdrawnCandidate = &de.Candidates[i]
		}
	}
	if withdrawnCandidate == nil || withdrawnCandidate.Fault == nil ||
		withdrawnCandidate.Fault.Code != OutputWithdrawn ||
		withdrawnCandidate.Fault.AtHop != "relay-de" ||
		withdrawnCandidate.Fault.RelatedID != "w1" {
		t.Fatalf("withdrawn candidate verdict wrong: %+v", withdrawnCandidate)
	}
	if len(report.Withdrawn) != 1 || report.Withdrawn[0] != "relay-de" {
		t.Fatalf("report.Withdrawn = %v", report.Withdrawn)
	}
	// The independent French demand never touches the withdrawn chain.
	fr := resultFor(t, report, "d-fr")
	if fr.Status != Covered || fr.SelectedID != "direct-fr" {
		t.Fatalf("unrelated demand affected: %+v", fr)
	}
}

func TestWithdrawalOfUpstreamRetractsEveryDependentChainOnly(t *testing.T) {
	show := withdrawalShow()
	wd := []Withdrawal{{ID: "w-pivot", HandoffID: "pivot", EffectiveMS: 20}}

	report := Run(show, Scope{AtMS: atPtr(45), Withdrawals: wd})
	de := resultFor(t, report, "d-de")
	if de.Status != Broken || de.SelectedID != "" || len(de.Chain) != 0 {
		t.Fatalf("dependent demand should be retracted to broken: %+v", de)
	}
	for _, candidate := range de.Candidates {
		if candidate.Fault == nil || candidate.Fault.Code != OutputWithdrawn ||
			candidate.Fault.AtHop != "pivot" || candidate.Fault.RelatedID != "w-pivot" {
			t.Fatalf("candidate %s not attributed to withdrawn pivot: %+v", candidate.ID, candidate.Fault)
		}
	}
	fr := resultFor(t, report, "d-fr")
	if fr.Status != Covered || fr.SelectedID != "direct-fr" {
		t.Fatalf("non-dependent demand must proceed: %+v", fr)
	}
}

func TestWithdrawalWithoutAlternativeLeavesBrokenVerdict(t *testing.T) {
	show := withdrawalShow()
	// Remove the second German candidate so relay-de is the only de output.
	show.Handoffs = []model.Handoff{
		show.Handoffs[0], show.Handoffs[1], show.Handoffs[3],
	}
	wd := []Withdrawal{{ID: "w1", HandoffID: "relay-de", EffectiveMS: 10}}
	report := Run(show, Scope{AtMS: atPtr(40), Withdrawals: wd})
	de := resultFor(t, report, "d-de")
	if de.Status != Broken || de.SelectedID != "" {
		t.Fatalf("expected broken with no delivery after withdrawal: %+v", de)
	}
	if len(de.Candidates) != 1 || de.Candidates[0].Fault.Code != OutputWithdrawn {
		t.Fatalf("single candidate should carry withdrawal fault: %+v", de.Candidates)
	}
}
