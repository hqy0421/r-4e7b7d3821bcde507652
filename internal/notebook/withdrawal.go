package notebook

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"languagerelay/internal/archive"
	"languagerelay/internal/ingest"
	"languagerelay/internal/model"
)

// ErrWithdrawalCapacity bounds the number of withdrawal entries per show
// notebook, mirroring the follow-up note cap.
var ErrWithdrawalCapacity = errors.New("a show may have up to 100 withdrawal records")

// Withdrawal is a registered retraction of one exact recorded booth output.
// HandoffID is the stable handoff identifier of that output; EffectiveMS is
// the show-clock moment from which the retraction is in force. The entry is
// append-only bookkeeping in the same notebook file as follow-up notes and
// never rewrites the archived show document.
type Withdrawal struct {
	ID          string `json:"id"`
	HandoffID   string `json:"handoff_id"`
	EffectiveMS int64  `json:"effective_at_ms"`
	Reason      string `json:"reason"`
	Created     string `json:"created"`
}

// WithdrawalInput is the client payload for registering a withdrawal.
// Version is the optimistic-concurrency version of the notebook record.
type WithdrawalInput struct {
	Version     int64  `json:"version"`
	HandoffID   string `json:"handoff_id"`
	EffectiveMS *int64 `json:"effective_at_ms"`
	Reason      string `json:"reason"`
}

// NewWithdrawal validates the pointer against the exact archived handoff and
// stamps the registration with wall-clock time. The effective moment itself
// lives on the show clock and drives as-of replay adjudication.
func NewWithdrawal(snap archive.Snapshot, input WithdrawalInput, now time.Time) (Withdrawal, error) {
	if input.EffectiveMS == nil || *input.EffectiveMS < 0 || *input.EffectiveMS > model.MaxMS {
		return Withdrawal{}, Invalid{"choose an effective time on the show clock"}
	}
	if !ingest.ValidKey(input.HandoffID) {
		return Withdrawal{}, Invalid{"point the withdrawal at an exact handoff output id"}
	}
	target := -1
	for index := range snap.Show.Handoffs {
		if snap.Show.Handoffs[index].ID == input.HandoffID {
			target = index
			break
		}
	}
	if target < 0 {
		return Withdrawal{}, Invalid{"withdrawn output is not an exact handoff in this show archive"}
	}
	reason, err := cleanOptionalReason(input.Reason)
	if err != nil {
		return Withdrawal{}, err
	}
	var identity [12]byte
	if _, err := rand.Read(identity[:]); err != nil {
		return Withdrawal{}, fmt.Errorf("issue withdrawal id: %w", err)
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	return Withdrawal{
		ID:          hex.EncodeToString(identity[:]),
		HandoffID:   input.HandoffID,
		EffectiveMS: *input.EffectiveMS,
		Reason:      reason,
		Created:     stamp,
	}, nil
}

func cleanOptionalReason(input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", nil
	}
	return clean(input)
}

func (r *Record) appendWithdrawal(withdrawal Withdrawal) error {
	if len(r.Withdrawals) >= 100 {
		return ErrWithdrawalCapacity
	}
	r.Withdrawals = append(r.Withdrawals, withdrawal)
	r.Version++
	return nil
}
