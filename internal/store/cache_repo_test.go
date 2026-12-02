package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestCompanyCacheUpsertPreservesIndependentData(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2025, 7, 1, 12, 0, 0, 0, time.UTC)
	financialsAt := now.Add(-time.Hour)
	ownershipAt := now.Add(-2 * time.Hour)
	initial := &domain.CachedCompany{
		MB: "123", Currency: "EUR", InternalID: "id-1", CompanyURL: "/company/1",
		ResolvedName: "Original", SkraceniJSON: `{"revenue":1}`,
		KompletniJSON: `{"debt":2}`, OwnershipJSON: `{"owners":["A"]}`,
		NetworkJSON: `{"directors":["B"]}`, FinancialsFetchedAt: &financialsAt,
		OwnershipFetchedAt: &ownershipAt, UpdatedAt: now,
	}
	if err := s.UpsertCachedCompany(ctx, initial); err != nil {
		t.Fatal(err)
	}

	ownershipUpdate := &domain.CachedCompany{
		MB: "123", Currency: "EUR", OwnershipJSON: `{"owners":["C"]}`,
		NetworkJSON: `{"directors":["D"]}`,
	}
	if err := s.UpsertCachedCompany(ctx, ownershipUpdate); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetCachedCompany(ctx, "123", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if got.SkraceniJSON != initial.SkraceniJSON || got.KompletniJSON != initial.KompletniJSON ||
		got.OwnershipJSON != ownershipUpdate.OwnershipJSON || got.NetworkJSON != ownershipUpdate.NetworkJSON ||
		got.FinancialsFetchedAt == nil || !got.FinancialsFetchedAt.Equal(financialsAt) ||
		got.OwnershipFetchedAt == nil || !got.OwnershipFetchedAt.Equal(ownershipAt) {
		t.Fatalf("ownership update damaged cached financials/timestamps: %+v", got)
	}

	financialsUpdate := &domain.CachedCompany{
		MB: "123", Currency: "EUR", SkraceniJSON: `{"revenue":3}`,
		KompletniJSON: `{"debt":4}`, FinancialsFetchedAt: &now,
	}
	if err := s.UpsertCachedCompany(ctx, financialsUpdate); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetCachedCompany(ctx, "123", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if got.SkraceniJSON != financialsUpdate.SkraceniJSON ||
		got.KompletniJSON != financialsUpdate.KompletniJSON ||
		got.OwnershipJSON != ownershipUpdate.OwnershipJSON ||
		got.NetworkJSON != ownershipUpdate.NetworkJSON ||
		got.FinancialsFetchedAt == nil || !got.FinancialsFetchedAt.Equal(now) ||
		got.OwnershipFetchedAt == nil || !got.OwnershipFetchedAt.Equal(ownershipAt) {
		t.Fatalf("financials update damaged cached ownership/timestamp: %+v", got)
	}
	if _, err := s.GetCachedCompany(ctx, "missing", "EUR"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing cache error = %v, want ErrNotFound", err)
	}
}

func TestCacheFreshnessIsIndependentAndCountsDistinctCompanies(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Date(2025, 8, 1, 0, 0, 0, 0, time.UTC)
	freshFinancial := now.Add(-time.Hour)
	staleFinancial := now.Add(-48 * time.Hour)
	freshOwnership := now.Add(-30 * time.Minute)
	companies := []*domain.CachedCompany{
		{MB: "fresh", Currency: "EUR", FinancialsFetchedAt: &freshFinancial, OwnershipFetchedAt: &staleFinancial},
		{MB: "stale", Currency: "EUR", FinancialsFetchedAt: &staleFinancial, OwnershipFetchedAt: &freshOwnership},
		{MB: "ownership-only", Currency: "EUR", OwnershipFetchedAt: &freshOwnership},
		{MB: "other-currency", Currency: "RSD", FinancialsFetchedAt: &freshFinancial},
	}
	for _, company := range companies {
		if err := s.UpsertCachedCompany(ctx, company); err != nil {
			t.Fatal(err)
		}
	}

	fresh, err := s.GetCachedCompany(ctx, "fresh", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if !IsFinancialsFresh(fresh, 24*time.Hour, now) || IsOwnershipFresh(fresh, 24*time.Hour, now) {
		t.Fatalf("financial freshness not independent: %+v", fresh)
	}
	stale, err := s.GetCachedCompany(ctx, "stale", "EUR")
	if err != nil {
		t.Fatal(err)
	}
	if IsFinancialsFresh(stale, 24*time.Hour, now) || !IsOwnershipFresh(stale, 24*time.Hour, now) {
		t.Fatalf("ownership freshness not independent: %+v", stale)
	}
	if IsFinancialsFresh(nil, time.Hour, now) || IsOwnershipFresh(fresh, -time.Hour, now) {
		t.Fatal("nil cache or negative TTL should not be fresh")
	}

	count, err := s.CountFreshFinancialsCacheHits(ctx,
		[]string{"fresh", "fresh", "stale", "ownership-only", "other-currency"}, "EUR",
		24*time.Hour, now,
	)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("fresh cache hits = %d, want 1", count)
	}
	ownCount, err := s.CountFreshOwnershipCacheHits(ctx,
		[]string{"fresh", "stale", "stale", "ownership-only", "other-currency"}, "EUR",
		24*time.Hour, now,
	)
	if err != nil {
		t.Fatal(err)
	}
	if ownCount != 2 {
		t.Fatalf("fresh ownership cache hits = %d, want 2", ownCount)
	}
	emptyCount, err := s.CountFreshFinancialsCacheHits(ctx, nil, "EUR", time.Hour, now)
	if err != nil || emptyCount != 0 {
		t.Fatalf("empty cache count = %d, err=%v; want 0,nil", emptyCount, err)
	}
}
