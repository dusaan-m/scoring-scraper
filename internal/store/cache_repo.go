package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func (s *Store) GetCachedCompany(ctx context.Context, mb, currency string) (*domain.CachedCompany, error) {
	var company domain.CachedCompany
	var financialsAt, ownershipAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT mb, currency, internal_id, company_url, resolved_name, skraceni_json,
			kompletni_json, ownership_json, network_json, financials_fetched_at,
			ownership_fetched_at, updated_at
		FROM company_cache WHERE mb = ? AND currency = ?`, mb, currency,
	).Scan(
		&company.MB, &company.Currency, &company.InternalID, &company.CompanyURL,
		&company.ResolvedName, &company.SkraceniJSON, &company.KompletniJSON,
		&company.OwnershipJSON, &company.NetworkJSON, &financialsAt, &ownershipAt,
		&company.UpdatedAt,
	)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get cached company: %w", err)
	}
	company.FinancialsFetchedAt = scannedTime(financialsAt)
	company.OwnershipFetchedAt = scannedTime(ownershipAt)
	company.UpdatedAt = company.UpdatedAt.UTC()
	return &company, nil
}

func (s *Store) UpsertCachedCompany(ctx context.Context, company *domain.CachedCompany) error {
	if company.UpdatedAt.IsZero() {
		company.UpdatedAt = time.Now().UTC()
	} else {
		company.UpdatedAt = company.UpdatedAt.UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO company_cache (
			mb, currency, internal_id, company_url, resolved_name, skraceni_json,
			kompletni_json, ownership_json, network_json, financials_fetched_at,
			ownership_fetched_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(mb, currency) DO UPDATE SET
			internal_id = CASE WHEN excluded.internal_id != '' THEN excluded.internal_id ELSE company_cache.internal_id END,
			company_url = CASE WHEN excluded.company_url != '' THEN excluded.company_url ELSE company_cache.company_url END,
			resolved_name = CASE WHEN excluded.resolved_name != '' THEN excluded.resolved_name ELSE company_cache.resolved_name END,
			skraceni_json = CASE WHEN excluded.skraceni_json != '' THEN excluded.skraceni_json ELSE company_cache.skraceni_json END,
			kompletni_json = CASE WHEN excluded.kompletni_json != '' THEN excluded.kompletni_json ELSE company_cache.kompletni_json END,
			ownership_json = CASE WHEN excluded.ownership_json != '' THEN excluded.ownership_json ELSE company_cache.ownership_json END,
			network_json = CASE WHEN excluded.network_json != '' THEN excluded.network_json ELSE company_cache.network_json END,
			financials_fetched_at = COALESCE(excluded.financials_fetched_at, company_cache.financials_fetched_at),
			ownership_fetched_at = COALESCE(excluded.ownership_fetched_at, company_cache.ownership_fetched_at),
			updated_at = excluded.updated_at`,
		company.MB, company.Currency, company.InternalID, company.CompanyURL, company.ResolvedName,
		company.SkraceniJSON, company.KompletniJSON, company.OwnershipJSON, company.NetworkJSON,
		nullableTime(company.FinancialsFetchedAt), nullableTime(company.OwnershipFetchedAt),
		company.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert cached company: %w", err)
	}
	return nil
}

func IsFinancialsFresh(company *domain.CachedCompany, ttl time.Duration, now time.Time) bool {
	if company == nil || company.FinancialsFetchedAt == nil {
		return false
	}
	return isFresh(true, *company.FinancialsFetchedAt, ttl, now)
}

func IsOwnershipFresh(company *domain.CachedCompany, ttl time.Duration, now time.Time) bool {
	if company == nil || company.OwnershipFetchedAt == nil {
		return false
	}
	return isFresh(true, *company.OwnershipFetchedAt, ttl, now)
}

func isFresh(hasTimestamp bool, fetchedAt time.Time, ttl time.Duration, now time.Time) bool {
	if !hasTimestamp || ttl < 0 {
		return false
	}
	fetchedAt, now = fetchedAt.UTC(), now.UTC()
	return !fetchedAt.After(now) && now.Sub(fetchedAt) <= ttl
}

func (s *Store) CountFreshFinancialsCacheHits(ctx context.Context, mbs []string, currency string, ttl time.Duration, now time.Time) (int, error) {
	return s.countFreshCacheHits(ctx, "financials_fetched_at", mbs, currency, ttl, now)
}

func (s *Store) CountFreshOwnershipCacheHits(ctx context.Context, mbs []string, currency string, ttl time.Duration, now time.Time) (int, error) {
	return s.countFreshCacheHits(ctx, "ownership_fetched_at", mbs, currency, ttl, now)
}

func (s *Store) countFreshCacheHits(ctx context.Context, timestampColumn string, mbs []string, currency string, ttl time.Duration, now time.Time) (int, error) {
	uniqueMBs := make(map[string]struct{}, len(mbs))
	for _, mb := range mbs {
		uniqueMBs[mb] = struct{}{}
	}
	if len(uniqueMBs) == 0 {
		return 0, nil
	}

	mbList := make([]string, 0, len(uniqueMBs))
	for mb := range uniqueMBs {
		mbList = append(mbList, mb)
	}
	count := 0
	const batchSize = 500
	for start := 0; start < len(mbList); start += batchSize {
		end := min(start+batchSize, len(mbList))
		batch := mbList[start:end]
		values := make([]string, len(batch))
		args := make([]any, 0, len(batch)+1)
		args = append(args, currency)
		for i, mb := range batch {
			values[i] = "?"
			args = append(args, mb)
		}
		query := `SELECT ` + timestampColumn + ` FROM company_cache WHERE currency = ? AND mb IN (` +
			strings.Join(values, ",") + `)`
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return 0, fmt.Errorf("count fresh cache hits (%s): %w", timestampColumn, err)
		}
		for rows.Next() {
			var fetchedAt sql.NullTime
			if err := rows.Scan(&fetchedAt); err != nil {
				rows.Close()
				return 0, fmt.Errorf("scan cache timestamp (%s): %w", timestampColumn, err)
			}
			if fetchedAt.Valid && isFresh(true, fetchedAt.Time, ttl, now) {
				count++
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, fmt.Errorf("iterate cache entries (%s): %w", timestampColumn, err)
		}
		if err := rows.Close(); err != nil {
			return 0, fmt.Errorf("close cache rows (%s): %w", timestampColumn, err)
		}
	}
	return count, nil
}
