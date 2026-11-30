package service

import (
	"testing"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
)

// realCommissionText mirrors text extracted from an LIC Agency Commission Bill Voucher (Annexure-A).
const realCommissionText = `
Branch Code: 468
VILLPAKHANNA 
Agent Name : SOUMYAJIT DUTTA
POPAKHANNA 
Agent Code : LIC06649468 
PSBARJORA 
Leader Code : 933
Pin Code : 722208 

Agency Commission - Summary
Summary of Premium and Commission of 10/2026(2nd batch) (see annexure-A for details)
Commission Bill Voucher Processed on 31/10/2026

Agency Commission - Details (annexure-A)

S.No PH Name PolicyNo Pln/Tm DueDt Risk Date CBO Adj.Date Premium Commn.
1 CHAMPA MONDAL 505198414 914-21 11/08/2026 11/08/2023 CBK2 27/10/2026 5969.00 298.45
2 BIKAS BAURI 506869296 914-21 11/09/2026 11/03/2024 CBK2 19/10/2026 1435.00 107.63
7 GOPIKANTA BAURI 508759752 714-21 27/05/2026 27/11/2024 CBK2 19/10/2026 2956.00 221.70
8 GOPIKANTA BAURI 508759752 714-21 27/08/2026 27/11/2024 CBK2 19/10/2026 2956.00 221.70
15 SOMNATH GHOSH 550602201 873-25 03/10/2026 03/09/2026 B041 07/10/2026 10000.00 575.00
`

func TestParseCommissionReport(t *testing.T) {
	header, records, unparsed := parseCommissionReport(realCommissionText)

	if header.AgentCode != "LIC06649468" {
		t.Errorf("expected AgentCode LIC06649468, got %q", header.AgentCode)
	}
	if header.AgentName != "SOUMYAJIT DUTTA" {
		t.Errorf("expected AgentName SOUMYAJIT DUTTA, got %q", header.AgentName)
	}
	if header.BranchCode != "468" {
		t.Errorf("expected BranchCode 468, got %q", header.BranchCode)
	}
	if header.VoucherProcessedOn != "31/10/2026" {
		t.Errorf("expected VoucherProcessedOn 31/10/2026, got %q", header.VoucherProcessedOn)
	}

	if len(records) != 5 {
		t.Fatalf("expected 5 records parsed, got %d", len(records))
	}
	if len(unparsed) != 0 {
		t.Errorf("expected 0 unparsed policy numbers, got %v", unparsed)
	}

	// Verify Gopikanta Bauri has 2 records
	gopiCount := 0
	var gopiDueDates []time.Time
	for _, r := range records {
		if r.PolicyNo == "508759752" {
			gopiCount++
			gopiDueDates = append(gopiDueDates, r.DueDate)
			if r.PolicyHolderName != "GOPIKANTA BAURI" {
				t.Errorf("unexpected name for Gopikanta: %q", r.PolicyHolderName)
			}
			if r.Premium != 2956.00 {
				t.Errorf("unexpected premium for Gopikanta: %f", r.Premium)
			}
		}
	}
	if gopiCount != 2 {
		t.Errorf("expected 2 records for Gopikanta Bauri, got %d", gopiCount)
	}
}

func TestAdvanceDueDateByMode(t *testing.T) {
	tests := []struct {
		name     string
		baseDate time.Time
		mode     string
		expected time.Time
	}{
		{
			name:     "Quarterly from August (Gopikanta Bauri live case)",
			baseDate: time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC),
			mode:     domain.PaymentModeQuarterly,
			expected: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "Monthly from 31 Jan to Feb non-leap year (safe clamp to 28)",
			baseDate: time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC),
			mode:     domain.PaymentModeMonthly,
			expected: time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "Monthly from 31 Jan to Feb leap year (safe clamp to 29)",
			baseDate: time.Date(2028, 1, 31, 0, 0, 0, 0, time.UTC),
			mode:     domain.PaymentModeMonthly,
			expected: time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "Half-Yearly from 31 August to end of Feb next year",
			baseDate: time.Date(2026, 8, 31, 0, 0, 0, 0, time.UTC),
			mode:     domain.PaymentModeHalfYearly,
			expected: time.Date(2027, 2, 28, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "Yearly from 11 August",
			baseDate: time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC),
			mode:     domain.PaymentModeYearly,
			expected: time.Date(2027, 8, 11, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := AdvanceDueDateByMode(tc.baseDate, tc.mode)
			if !got.Equal(tc.expected) {
				t.Errorf("got %v, expected %v", got, tc.expected)
			}
		})
	}
}
