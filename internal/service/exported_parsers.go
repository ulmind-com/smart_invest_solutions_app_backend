package service

import "github.com/smart-invest-solutions/backend/internal/domain"

// ParseLICDueListExported exports parseLICDueList for audit and testing.
func ParseLICDueListExported(rawText string) (domain.LICDueListHeader, []domain.LICParsedRecord, []string) {
	return parseLICDueList(rawText)
}

// ParseCommissionReportExported exports parseCommissionReport for audit and testing.
func ParseCommissionReportExported(rawText string) (domain.CommissionReportHeader, []domain.CommissionParsedRecord, []string) {
	return parseCommissionReport(rawText)
}

// ParsePostalReportExported exports parsePostalReport for audit and testing.
func ParsePostalReportExported(rawText string) PostalParseResult {
	return parsePostalReport(rawText)
}
