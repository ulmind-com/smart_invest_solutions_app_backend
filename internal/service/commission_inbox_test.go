package service

import (
	"context"
	"testing"
	"time"

	"github.com/smart-invest-solutions/backend/internal/domain"
	"go.mongodb.org/mongo-driver/v2/bson"
)

/* ---------------------------------------------------------------- fakes */

type fakeImportedPolicyRepo struct {
	domain.ImportedPolicyRepository
	rows      map[bson.ObjectID]*domain.ImportedPolicy
	inserted  []*domain.ImportedPolicy
	dueUpdate map[string]time.Time
}

func newFakeImportedPolicyRepo(rows ...*domain.ImportedPolicy) *fakeImportedPolicyRepo {
	r := &fakeImportedPolicyRepo{
		rows:      map[bson.ObjectID]*domain.ImportedPolicy{},
		dueUpdate: map[string]time.Time{},
	}
	for _, row := range rows {
		if row.ID.IsZero() {
			row.ID = bson.NewObjectID()
		}
		r.rows[row.ID] = row
	}
	return r
}

func (r *fakeImportedPolicyRepo) FindByID(_ context.Context, id bson.ObjectID) (*domain.ImportedPolicy, error) {
	if row, ok := r.rows[id]; ok {
		return row, nil
	}
	return nil, domain.ErrUserNotFound
}

func (r *fakeImportedPolicyRepo) InsertNewOnly(_ context.Context, records []*domain.ImportedPolicy) (int64, error) {
	r.inserted = append(r.inserted, records...)
	return int64(len(records)), nil
}

func (r *fakeImportedPolicyRepo) UpdateNextDueDateByPolicyNo(_ context.Context, _, policyNo string, next time.Time) error {
	r.dueUpdate[policyNo] = next
	return nil
}

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

/* ------------------------------------------------- reading the mode off a voucher */

// A commission bill has no Mode column, so the only honest source is the gap between the
// installments it actually paid for.
func TestThePaymentModeIsReadFromTheInstallmentGaps(t *testing.T) {
	cases := []struct {
		name string
		due  []time.Time
		want string
	}{
		{"three months apart is quarterly", []time.Time{day(2026, 6, 28), day(2026, 9, 28)}, domain.PaymentModeQuarterly},
		{"six months apart is half-yearly", []time.Time{day(2026, 6, 28), day(2026, 12, 28)}, domain.PaymentModeHalfYearly},
		{"twelve months apart is yearly", []time.Time{day(2026, 6, 28), day(2027, 6, 28)}, domain.PaymentModeYearly},
		{"one month apart is monthly", []time.Time{day(2026, 6, 10), day(2026, 7, 10)}, domain.PaymentModeMonthly},
		{"four even quarters", []time.Time{day(2026, 3, 1), day(2026, 6, 1), day(2026, 9, 1), day(2026, 12, 1)}, domain.PaymentModeQuarterly},
		{"out of order still reads", []time.Time{day(2026, 12, 1), day(2026, 6, 1), day(2026, 9, 1)}, domain.PaymentModeQuarterly},
		{"the same installment twice says nothing extra", []time.Time{day(2026, 6, 1), day(2026, 6, 1), day(2026, 9, 1)}, domain.PaymentModeQuarterly},
	}
	for _, tc := range cases {
		if got := inferModeFromInstallments(tc.due); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Everything that cannot be concluded must come back blank. A guessed mode writes a wrong next due
// date onto a client's policy, which is how a family is reminded of a premium that is not owed.
func TestAnUnreadableModeStaysBlankRatherThanBeingGuessed(t *testing.T) {
	cases := []struct {
		name string
		due  []time.Time
	}{
		{"no installments at all", nil},
		{"a single installment", []time.Time{day(2026, 6, 28)}},
		{"the same date repeated", []time.Time{day(2026, 6, 28), day(2026, 6, 28)}},
		{"uneven gaps — arrears being cleared", []time.Time{day(2026, 1, 1), day(2026, 4, 1), day(2026, 12, 1)}},
		{"a gap matching no LIC mode", []time.Time{day(2026, 1, 1), day(2026, 3, 1)}},
	}
	for _, tc := range cases {
		if got := inferModeFromInstallments(tc.due); got != "" {
			t.Errorf("%s: got %q, want a blank mode", tc.name, got)
		}
	}
}

/* ------------------------------------------------- folding a voucher into policies */

func TestAVoucherIsFoldedIntoOnePolicyPerNumber(t *testing.T) {
	records := []domain.CommissionParsedRecord{
		{PolicyNo: "507594457", PolicyHolderName: "PINTU KHAN", PlanCode: "880", Term: 17,
			DueDate: day(2026, 6, 28), RiskDate: day(2009, 6, 28), AdjDate: day(2026, 7, 2), Premium: 4000, Commission: 200},
		// Second installment of the same policy; the name column happens to be blank on this line.
		{PolicyNo: "507594457", PolicyHolderName: "", PlanCode: "880", Term: 17,
			DueDate: day(2026, 9, 28), RiskDate: day(2009, 6, 28), AdjDate: day(2026, 9, 30), Premium: 4000, Commission: 200},
		{PolicyNo: "550602535", PolicyHolderName: "S DATTA", PlanCode: "714", Term: 25,
			DueDate: day(2026, 5, 15), RiskDate: day(2015, 5, 15), AdjDate: day(2026, 5, 20), Premium: 12000, Commission: 600},
	}

	order, groups := groupCommissionRecords(records)

	if len(order) != 2 || order[0] != "507594457" || order[1] != "550602535" {
		t.Fatalf("policies should keep the order of the document, got %v", order)
	}

	g := groups["507594457"]
	if g.InstallmentsPaid != 2 {
		t.Errorf("installments = %d, want 2", g.InstallmentsPaid)
	}
	if g.TotalPremiumPaid != 8000 || g.TotalCommission != 400 {
		t.Errorf("totals = %v premium / %v commission, want 8000 / 400", g.TotalPremiumPaid, g.TotalCommission)
	}
	if !g.LatestPaidDue.Equal(day(2026, 9, 28)) {
		t.Errorf("latest paid due = %v, want the later installment", g.LatestPaidDue)
	}
	if g.ClientName != "PINTU KHAN" {
		t.Errorf("name = %q — a blank on one line must not erase a name the voucher gave on another", g.ClientName)
	}
	if len(g.PaidDueDates) != 2 {
		t.Errorf("paid due dates = %d, want both installments kept for reading the mode", len(g.PaidDueDates))
	}
}

/* ------------------------------------------------- building the inbox row */

func TestANewPolicyFromACommissionBillCarriesOnlyWhatTheBillStates(t *testing.T) {
	_, groups := groupCommissionRecords([]domain.CommissionParsedRecord{
		{PolicyNo: "507594457", PolicyHolderName: "PINTU KHAN", PlanCode: "880", Term: 17,
			DueDate: day(2026, 6, 28), RiskDate: day(2009, 6, 28), AdjDate: day(2026, 7, 2), Premium: 4000, Commission: 200},
		{PolicyNo: "507594457", PlanCode: "880", Term: 17,
			DueDate: day(2026, 9, 28), RiskDate: day(2009, 6, 28), AdjDate: day(2026, 9, 30), Premium: 4000, Commission: 200},
	})

	row := buildCommissionInboxRow("ADM-ASHA01", "AG-1234", groups["507594457"])

	if row.AgencyID != "ADM-ASHA01" || row.PolicyNo != "507594457" {
		t.Fatalf("row identity = %s / %s", row.AgencyID, row.PolicyNo)
	}
	if row.Source != domain.ImportedPolicySourceCommission {
		t.Errorf("source = %q, want the row to say which PDF it came from", row.Source)
	}
	if row.AssuredName != "PINTU KHAN" || row.PlanCode != "880" || row.Term != 17 {
		t.Errorf("the bill's own columns were not carried: %+v", row)
	}
	if !row.DOC.Equal(day(2009, 6, 28)) {
		t.Errorf("DOC = %v, want the risk date the bill prints", row.DOC)
	}
	if row.InstallmentPremium != 4000 {
		t.Errorf("installment = %v, want the per-installment figure, not the total", row.InstallmentPremium)
	}
	if row.EstimatedCommission != 400 {
		t.Errorf("commission = %v, want both installments", row.EstimatedCommission)
	}
	// Two installments three months apart: quarterly, so the next due is readable.
	if row.Mode != domain.PaymentModeQuarterly {
		t.Errorf("mode = %q, want it read from the installments", row.Mode)
	}
	if !row.NextDueDate.Equal(day(2026, 12, 28)) {
		t.Errorf("next due = %v, want 28 Dec 2026", row.NextDueDate)
	}
	if row.FUP != "12/2026" {
		t.Errorf("FUP = %q, want 12/2026", row.FUP)
	}
}

// The heart of the client's requirement: a field the PDF does not carry is left empty, never filled
// with something that merely looks right.
func TestASingleInstallmentLeavesTheModeAndNextDueBlank(t *testing.T) {
	_, groups := groupCommissionRecords([]domain.CommissionParsedRecord{
		{PolicyNo: "123456789", PolicyHolderName: "LONE ENTRY", PlanCode: "714", Term: 25,
			DueDate: day(2026, 6, 28), RiskDate: day(2015, 6, 28), AdjDate: day(2026, 7, 1), Premium: 9000, Commission: 450},
	})

	row := buildCommissionInboxRow("ADM-ASHA01", "AG-1234", groups["123456789"])

	if row.Mode != "" {
		t.Errorf("mode = %q, want blank — one installment cannot reveal an interval", row.Mode)
	}
	if !row.NextDueDate.IsZero() {
		t.Errorf("next due = %v, want blank when the interval is unknown", row.NextDueDate)
	}
	if row.FUP != "" {
		t.Errorf("FUP = %q, want blank", row.FUP)
	}
	// What the bill does state is still carried.
	if row.AssuredName != "LONE ENTRY" || row.InstallmentPremium != 9000 || row.Term != 25 {
		t.Errorf("the known columns should still be filled: %+v", row)
	}
}

/* ------------------------------------------------- linking: nothing is invented */

type policyLinkFixture struct {
	svc      domain.AgencySyncService
	life     *fakeLifeRepo
	inbox    *fakeImportedPolicyRepo
	admin    *domain.User
	client   *domain.User
	member   *domain.FamilyMember
	dueRow   *domain.ImportedPolicy
	billRow  *domain.ImportedPolicy
	agencyID string
}

// newPolicyLinkFixture gives an agency one row from a due list (every column filled) and one introduced
// by a commission bill (no mode, no term, no DOC) — the two cases linking has to handle.
func newPolicyLinkFixture(t *testing.T) *policyLinkFixture {
	t.Helper()

	f := &policyLinkFixture{agencyID: "ADM-ASHA01"}
	f.admin = &domain.User{ID: bson.NewObjectID(), Name: "Asha Nair", Role: domain.RoleAdmin, IsActive: true, AdminID: f.agencyID}
	f.client = &domain.User{ID: bson.NewObjectID(), Name: "Pintu Khan", Role: domain.RoleClient, IsActive: true, AgencyID: f.agencyID}
	f.member = &domain.FamilyMember{ID: bson.NewObjectID(), UserID: f.client.ID, Name: "Pintu Khan"}

	f.dueRow = &domain.ImportedPolicy{
		ID: bson.NewObjectID(), AgencyID: f.agencyID, PolicyNo: "507594457", AssuredName: "PINTU KHAN",
		DOC: day(2009, 6, 28), PlanCode: "880", Term: 17, Mode: "Half-Yearly", FUP: "06/2026",
		InstallmentPremium: 4000, NextDueDate: day(2026, 6, 28),
		Source: domain.ImportedPolicySourceDueList,
	}
	f.billRow = &domain.ImportedPolicy{
		ID: bson.NewObjectID(), AgencyID: f.agencyID, PolicyNo: "123456789", AssuredName: "LONE ENTRY",
		InstallmentPremium: 9000,
		Source:             domain.ImportedPolicySourceCommission,
	}

	f.life = &fakeLifeRepo{policies: map[bson.ObjectID]*domain.LifeInsurance{}}
	f.inbox = newFakeImportedPolicyRepo(f.dueRow, f.billRow)
	f.svc = NewAgencySyncService(f.life, f.inbox, nil, nil,
		newFakeFamilyRepo(f.member), newFakeUserRepo(f.admin, f.client))
	return f
}

func (f *policyLinkFixture) link(t *testing.T, row *domain.ImportedPolicy, dto *domain.LinkImportedPolicyDTO) (*domain.LifeInsurance, error) {
	t.Helper()
	dto.UserID = f.client.ID.Hex()
	dto.FamilyMemberID = f.member.ID.Hex()
	return f.svc.LinkImportedPolicy(context.Background(), domain.RoleAdmin, f.admin.ID.Hex(), f.agencyID, row.ID.Hex(), dto)
}

// The client's strongest requirement: a sum assured nobody entered must be zero, never a figure
// worked back from the premium. ₹1,50,000 printed next to a real policy number reads as fact.
func TestAnUnspecifiedSumAssuredIsStoredAsZeroNotEstimated(t *testing.T) {
	f := newPolicyLinkFixture(t)

	created, err := f.link(t, f.dueRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if created.PolicyDetails.SumAssured != 0 {
		t.Errorf("sum assured = %v, want 0 — nothing may be estimated from the premium", created.PolicyDetails.SumAssured)
	}
}

func TestAnExplicitZeroSumAssuredSurvivesTheRoundTrip(t *testing.T) {
	f := newPolicyLinkFixture(t)

	created, err := f.link(t, f.dueRow, &domain.LinkImportedPolicyDTO{SumAssured: 0})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if created.PolicyDetails.SumAssured != 0 {
		t.Errorf("sum assured = %v, want the 0 that was sent", created.PolicyDetails.SumAssured)
	}
}

func TestASuppliedSumAssuredIsKeptExactly(t *testing.T) {
	f := newPolicyLinkFixture(t)

	created, err := f.link(t, f.dueRow, &domain.LinkImportedPolicyDTO{SumAssured: 200000})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if created.PolicyDetails.SumAssured != 200000 {
		t.Errorf("sum assured = %v, want 200000", created.PolicyDetails.SumAssured)
	}
}

// PPT and maturity appear on no LIC PDF, so the agent supplies them — and when they do not, the
// fields stay empty instead of being filled with the policy term and a date counted from it.
func TestPPTAndMaturityComeFromTheAgentOrStayBlank(t *testing.T) {
	f := newPolicyLinkFixture(t)

	blank, err := f.link(t, f.billRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if blank.PolicyDetails.PPT != 0 {
		t.Errorf("PPT = %d, want 0 — the policy term is not a premium-paying term", blank.PolicyDetails.PPT)
	}
	if !blank.PolicyDetails.MaturityDate.IsZero() {
		t.Errorf("maturity = %v, want blank when neither DOC nor term is known", blank.PolicyDetails.MaturityDate)
	}
	if blank.PolicyDetails.Term != 0 {
		t.Errorf("term = %d, want 0 rather than a floor of 1", blank.PolicyDetails.Term)
	}

	f2 := newPolicyLinkFixture(t)
	maturity := day(2034, 6, 28)
	filled, err := f2.link(t, f2.dueRow, &domain.LinkImportedPolicyDTO{PPT: 12, MaturityDate: &maturity})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if filled.PolicyDetails.PPT != 12 {
		t.Errorf("PPT = %d, want the 12 the agent entered", filled.PolicyDetails.PPT)
	}
	if !filled.PolicyDetails.MaturityDate.Equal(maturity) {
		t.Errorf("maturity = %v, want the date the agent entered", filled.PolicyDetails.MaturityDate)
	}
}

// Where both the DOC and the term are actually known, maturity is arithmetic, not a guess.
func TestMaturityIsDerivedOnlyWhenTheDOCAndTermAreBothKnown(t *testing.T) {
	f := newPolicyLinkFixture(t)

	created, err := f.link(t, f.dueRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if !created.PolicyDetails.MaturityDate.Equal(day(2026, 6, 28)) {
		t.Errorf("maturity = %v, want DOC + 17 years", created.PolicyDetails.MaturityDate)
	}
}

func TestAPremiumPayingTermLongerThanTheTermIsRefused(t *testing.T) {
	f := newPolicyLinkFixture(t)

	if _, err := f.link(t, f.dueRow, &domain.LinkImportedPolicyDTO{PPT: 30}); err == nil {
		t.Fatal("a PPT of 30 years on a 17-year policy should be refused")
	}
}

// A commission bill prints no Mode. Storing "Yearly" because something had to go in the column is
// how a client ends up with a reminder for a premium that is not due.
func TestAnUnknownPaymentModeIsLeftBlankUnlessTheAgentPicksOne(t *testing.T) {
	f := newPolicyLinkFixture(t)

	blank, err := f.link(t, f.billRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if blank.PremiumDetails.PaymentMode != "" {
		t.Errorf("payment mode = %q, want blank rather than a default", blank.PremiumDetails.PaymentMode)
	}

	f2 := newPolicyLinkFixture(t)
	picked, err := f2.link(t, f2.billRow, &domain.LinkImportedPolicyDTO{PaymentMode: domain.PaymentModeMonthly})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if picked.PremiumDetails.PaymentMode != domain.PaymentModeMonthly {
		t.Errorf("payment mode = %q, want the agent's choice", picked.PremiumDetails.PaymentMode)
	}

	f3 := newPolicyLinkFixture(t)
	fromRow, err := f3.link(t, f3.dueRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if fromRow.PremiumDetails.PaymentMode != domain.PaymentModeHalfYearly {
		t.Errorf("payment mode = %q, want the mode the due list printed", fromRow.PremiumDetails.PaymentMode)
	}
}

/* ------------------------------------------------- editing a half-filled policy */

// The bug the client suspected: having set the sum assured to zero, saving anything else on the
// policy must not be refused, and must not quietly restore a figure.
func TestABlankPolicyCanStillBeEdited(t *testing.T) {
	admin := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdmin, IsActive: true, AdminID: "ADM-ASHA01"}
	client := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleClient, IsActive: true, AgencyID: "ADM-ASHA01"}
	policyID := bson.NewObjectID()

	// Exactly what linking a commission-sourced row leaves behind: no figures, no dates.
	repo := &fakeLifeRepo{policies: map[bson.ObjectID]*domain.LifeInsurance{
		policyID: {
			ID: policyID, UserID: client.ID, ManagedBy: domain.ManagedByAgency,
			PolicyDetails: domain.PolicyDetails{PolicyNo: "123456789"},
		},
	}}
	svc := NewLifeInsuranceService(repo, newFakeUserRepo(admin, client), newFakeFamilyRepo())

	nominee := "Spouse"
	ppt := 12
	if _, err := svc.UpdatePolicy(context.Background(), domain.RoleAdmin, admin.ID.Hex(), policyID.Hex(),
		&domain.UpdateLifeInsuranceDTO{NomineeName: &nominee, PPT: &ppt}); err != nil {
		t.Fatalf("editing a policy with no dates on it was refused: %v", err)
	}
	if repo.lastDTO == nil || repo.lastDTO.NomineeName == nil || *repo.lastDTO.NomineeName != "Spouse" {
		t.Error("the nominee never reached the repository")
	}
}

func TestClearingASumAssuredBackToZeroIsSaved(t *testing.T) {
	admin := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdmin, IsActive: true, AdminID: "ADM-ASHA01"}
	client := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleClient, IsActive: true, AgencyID: "ADM-ASHA01"}
	policyID := bson.NewObjectID()

	repo := &fakeLifeRepo{policies: map[bson.ObjectID]*domain.LifeInsurance{
		policyID: {
			ID: policyID, UserID: client.ID, ManagedBy: domain.ManagedByAgency,
			PolicyDetails: domain.PolicyDetails{
				PolicyNo: "507594457", SumAssured: 150000, Term: 17, PPT: 17,
				DOC: day(2009, 6, 28), MaturityDate: day(2026, 6, 28),
			},
		},
	}}
	svc := NewLifeInsuranceService(repo, newFakeUserRepo(admin, client), newFakeFamilyRepo())

	zero := 0.0
	if _, err := svc.UpdatePolicy(context.Background(), domain.RoleAdmin, admin.ID.Hex(), policyID.Hex(),
		&domain.UpdateLifeInsuranceDTO{SumAssured: &zero}); err != nil {
		t.Fatalf("clearing a wrong sum assured was refused: %v", err)
	}
	if repo.lastDTO == nil || repo.lastDTO.SumAssured == nil || *repo.lastDTO.SumAssured != 0 {
		t.Error("the zero never reached the repository — the estimate would stand")
	}
}

// A policy term of zero is "not known yet", not "zero years", so every PPT does not exceed it.
func TestABlankTermDoesNotMakeEveryPPTInvalid(t *testing.T) {
	admin := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleAdmin, IsActive: true, AdminID: "ADM-ASHA01"}
	client := &domain.User{ID: bson.NewObjectID(), Role: domain.RoleClient, IsActive: true, AgencyID: "ADM-ASHA01"}
	policyID := bson.NewObjectID()

	repo := &fakeLifeRepo{policies: map[bson.ObjectID]*domain.LifeInsurance{
		policyID: {ID: policyID, UserID: client.ID, ManagedBy: domain.ManagedByAgency},
	}}
	svc := NewLifeInsuranceService(repo, newFakeUserRepo(admin, client), newFakeFamilyRepo())

	ppt := 15
	if _, err := svc.UpdatePolicy(context.Background(), domain.RoleAdmin, admin.ID.Hex(), policyID.Hex(),
		&domain.UpdateLifeInsuranceDTO{PPT: &ppt}); err != nil {
		t.Fatalf("a PPT on a policy with no term yet was refused: %v", err)
	}

	// A real conflict is still caught.
	term := 10
	if _, err := svc.UpdatePolicy(context.Background(), domain.RoleAdmin, admin.ID.Hex(), policyID.Hex(),
		&domain.UpdateLifeInsuranceDTO{PPT: &ppt, Term: &term}); err == nil {
		t.Error("a 15-year PPT on a 10-year term should still be refused")
	}
}

// A commission bill that could not show the mode still showed which installment it paid for. Once
// the agent names the mode at link time, that date is enough to schedule the next premium — so the
// client gets a due date instead of the agent having to work one out by hand.
func TestLinkSchedulesNextDueFromTheBillsPaidDate(t *testing.T) {
	fx := newPolicyLinkFixture(t)
	fx.billRow.LastPaidDueDate = day(2026, 10, 3)

	created, err := fx.link(t, fx.billRow, &domain.LinkImportedPolicyDTO{PaymentMode: "Yearly"})
	if err != nil {
		t.Fatalf("link: %v", err)
	}

	want := day(2027, 10, 3)
	if got := created.PremiumDetails.NextDueDate; !got.Equal(want) {
		t.Errorf("next due date = %s, want %s", got.Format("02 Jan 2006"), want.Format("02 Jan 2006"))
	}
	if created.PremiumDetails.PaymentMode != "Yearly" {
		t.Errorf("payment mode = %q, want Yearly", created.PremiumDetails.PaymentMode)
	}
}

// Without a mode there is nothing to count from, so the date stays blank rather than being invented
// from the paid installment alone.
func TestLinkLeavesNextDueBlankWithoutAMode(t *testing.T) {
	fx := newPolicyLinkFixture(t)
	fx.billRow.LastPaidDueDate = day(2026, 10, 3)

	created, err := fx.link(t, fx.billRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if !created.PremiumDetails.NextDueDate.IsZero() {
		t.Errorf("next due date = %s, want blank", created.PremiumDetails.NextDueDate)
	}
	if created.PremiumDetails.PaymentMode != "" {
		t.Errorf("payment mode = %q, want blank", created.PremiumDetails.PaymentMode)
	}
}

// A due list prints the next due date outright; the paid-date fallback must not move it.
func TestLinkKeepsADueListsOwnNextDueDate(t *testing.T) {
	fx := newPolicyLinkFixture(t)
	fx.dueRow.LastPaidDueDate = day(2020, 1, 1) // nonsense, and must be ignored

	created, err := fx.link(t, fx.dueRow, &domain.LinkImportedPolicyDTO{})
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	if want := day(2026, 6, 28); !created.PremiumDetails.NextDueDate.Equal(want) {
		t.Errorf("next due date = %s, want %s", created.PremiumDetails.NextDueDate, want)
	}
}

// The bill's paid date has to survive the write, or the mode the agent supplies later has nothing
// to count from.
func TestCommissionInboxRowKeepsThePaidDueDate(t *testing.T) {
	row := buildCommissionInboxRow("ADM-1", "LIC001", &commissionPolicySummary{
		PolicyNo:         "550602201",
		ClientName:       "SOMNATH GHOSH",
		PaidDueDates:     []time.Time{day(2026, 10, 3)},
		LatestPaidDue:    day(2026, 10, 3),
		InstallmentsPaid: 1,
		TotalPremiumPaid: 10000,
	})
	if !row.LastPaidDueDate.Equal(day(2026, 10, 3)) {
		t.Errorf("last paid due date = %s, want 03 Oct 2026", row.LastPaidDueDate)
	}
	if row.Mode != "" || !row.NextDueDate.IsZero() {
		t.Errorf("a single installment should leave mode and next due blank, got %q / %s", row.Mode, row.NextDueDate)
	}
}
