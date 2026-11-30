package main

import (
	"fmt"

	"github.com/ledongthuc/pdf"
	"github.com/smart-invest-solutions/backend/internal/service"
)

func main() {
	dueList11Path := "/Users/samiran/.gemini/antigravity/brain/4c0bfe62-3a98-4d2b-ab9e-f16848ae7a49/.user_uploaded/media_1796048209890_591bd35d.pdf"
	dueList06Path := "/Users/samiran/.gemini/antigravity/brain/4c0bfe62-3a98-4d2b-ab9e-f16848ae7a49/.user_uploaded/media_1796048220343_0cc51399.pdf"
	commissionPath := "/Users/samiran/.gemini/antigravity/brain/4c0bfe62-3a98-4d2b-ab9e-f16848ae7a49/.user_uploaded/media_1796048209890_a8158098.pdf"
	postalPath := "/Users/samiran/.gemini/antigravity/brain/4c0bfe62-3a98-4d2b-ab9e-f16848ae7a49/.user_uploaded/media_1796048228832_48cb74b3.pdf"

	fmt.Println("================================================================")
	fmt.Println("AUDIT 1: LIC Premium Due List 11/2026")
	fmt.Println("================================================================")
	auditDueList(dueList11Path)

	fmt.Println("\n================================================================")
	fmt.Println("AUDIT 2: LIC Premium Due List 06/2026")
	fmt.Println("================================================================")
	auditDueList(dueList06Path)

	fmt.Println("\n================================================================")
	fmt.Println("AUDIT 3: LIC Commission Bill Voucher (Annexure-A)")
	fmt.Println("================================================================")
	auditCommission(commissionPath)

	fmt.Println("\n================================================================")
	fmt.Println("AUDIT 4: Postal Deposit Report (8 Pages)")
	fmt.Println("================================================================")
	auditPostal(postalPath)
}

func readPdfText(path string) (string, error) {
	f, r, err := pdf.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var totalText string
	for i := 1; i <= r.NumPage(); i++ {
		p := r.Page(i)
		t, err := p.GetPlainText(nil)
		if err == nil {
			totalText += "\n" + t
		}
	}
	return totalText, nil
}

func auditDueList(path string) {
	text, err := readPdfText(path)
	if err != nil {
		fmt.Printf("Error reading PDF: %v\n", err)
		return
	}
	header, records, unparsed := service.ParseLICDueListExported(text)
	fmt.Printf("Header: DueMonth=%s, AgentCode=%s, AgentName=%s, BranchCode=%s\n", header.DueMonth, header.AgentCode, header.AgentName, header.BranchCode)
	fmt.Printf("Parsed Records: %d\n", len(records))
	fmt.Printf("Unparsed Numbers: %d %v\n", len(unparsed), unparsed)

	var totalPrem float64
	for i, r := range records {
		totalPrem += r.Premium
		fmt.Printf("  [%2d] Policy: %s | Name: %-22s | DOC: %s | Mode: %-4s | FUP: %-7s | Prem: %8.2f | CalcNextDue: %s\n",
			i+1, r.PolicyNo, r.AssuredName, r.DOC, r.Mode, r.FUP, r.Premium, r.CalculatedNextDueDate.Format("02/01/2006"))
	}
	fmt.Printf("Calculated Sum of Installment Premiums: %.2f\n", totalPrem)
}

func auditCommission(path string) {
	text, err := readPdfText(path)
	if err != nil {
		fmt.Printf("Error reading PDF: %v\n", err)
		return
	}
	header, records, unparsed := service.ParseCommissionReportExported(text)
	fmt.Printf("Header: AgentCode=%s, AgentName=%s, BranchCode=%s, BatchMonth=%s, ProcessedOn=%s\n",
		header.AgentCode, header.AgentName, header.BranchCode, header.BatchMonth, header.VoucherProcessedOn)
	fmt.Printf("Parsed Records: %d\n", len(records))
	fmt.Printf("Unparsed Numbers: %d %v\n", len(unparsed), unparsed)

	var totalPrem, totalComm float64
	for i, r := range records {
		totalPrem += r.Premium
		totalComm += r.Commission
		fmt.Printf("  [%2d] Policy: %s | Name: %-22s | DueDt: %s | AdjDt: %s | Prem: %8.2f | Comm: %7.2f\n",
			i+1, r.PolicyNo, r.PolicyHolderName, r.DueDate.Format("02/01/2006"), r.AdjDate.Format("02/01/2006"), r.Premium, r.Commission)
	}
	fmt.Printf("Sum of Premiums: %.2f, Sum of Commissions: %.2f\n", totalPrem, totalComm)
}

func auditPostal(path string) {
	text, err := readPdfText(path)
	if err != nil {
		fmt.Printf("Error reading PDF: %v\n", err)
		return
	}
	res := service.ParsePostalReportExported(text)
	fmt.Printf("Total Accounts Extracted: %d\n", len(res.Records))
	fmt.Printf("Duplicate Accounts: %d %v\n", len(res.DuplicateAccounts), res.DuplicateAccounts)
	fmt.Printf("Unparsed Accounts: %d %v\n", len(res.UnparsedAccounts), res.UnparsedAccounts)

	var totalDeposit, totalMaturity float64
	schemeCounts := make(map[string]int)
	for _, r := range res.Records {
		totalDeposit += r.DepositAmount
		totalMaturity += r.MaturityAmount
		schemeCounts[r.Scheme]++
	}
	fmt.Printf("Total Deposited Amount across all accounts: ₹%.2f\n", totalDeposit)
	fmt.Println("Breakdown by Scheme:")
	for s, c := range schemeCounts {
		fmt.Printf("  Scheme %-10s: %d accounts\n", s, c)
	}
	fmt.Println("Sample First 5 Accounts:")
	for i := 0; i < 5 && i < len(res.Records); i++ {
		r := res.Records[i]
		fmt.Printf("  [%d] A/C: %s | Holder: %-25s | Scheme: %-8s | Deposit: %8.2f | Maturity: %8.2f | Issue: %s | Mat: %s\n",
			i+1, r.AccountNo, r.HolderName, r.Scheme, r.DepositAmount, r.MaturityAmount, r.IssueDate.Format("02/01/2006"), r.MaturityDate.Format("02/01/2006"))
	}
	fmt.Println("Sample Last 5 Accounts:")
	for i := len(res.Records)-5; i < len(res.Records); i++ {
		if i >= 0 {
			r := res.Records[i]
			fmt.Printf("  [%d] A/C: %s | Holder: %-25s | Scheme: %-8s | Deposit: %8.2f | Maturity: %8.2f | Issue: %s | Mat: %s\n",
				i+1, r.AccountNo, r.HolderName, r.Scheme, r.DepositAmount, r.MaturityAmount, r.IssueDate.Format("02/01/2006"), r.MaturityDate.Format("02/01/2006"))
		}
	}
}
