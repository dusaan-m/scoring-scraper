package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

const presetColumns = `
	id, owner_username, name, currency, years_json, categories_json,
	enrich_original, include_derived, created_at, updated_at`

func (s *Store) CreatePreset(ctx context.Context, preset *domain.Preset) error {
	preset.OwnerUsername = normalizeOwner(preset.OwnerUsername)
	if preset.Years == nil {
		preset.Years = []int{}
	}
	if preset.Categories == nil {
		preset.Categories = []string{}
	}
	years, err := jsonValue(preset.Years)
	if err != nil {
		return fmt.Errorf("marshal preset years: %w", err)
	}
	categories, err := jsonValue(preset.Categories)
	if err != nil {
		return fmt.Errorf("marshal preset categories: %w", err)
	}
	now := time.Now().UTC()
	if preset.CreatedAt.IsZero() {
		preset.CreatedAt = now
	} else {
		preset.CreatedAt = preset.CreatedAt.UTC()
	}
	if preset.UpdatedAt.IsZero() {
		preset.UpdatedAt = now
	} else {
		preset.UpdatedAt = preset.UpdatedAt.UTC()
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO user_presets (
			id, owner_username, name, currency, years_json, categories_json,
			enrich_original, include_derived, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		preset.ID, preset.OwnerUsername, preset.Name, preset.Currency, years, categories,
		preset.EnrichOriginal, preset.IncludeDerived, preset.CreatedAt, preset.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert preset: %w", err)
	}
	return nil
}

func (s *Store) GetPreset(ctx context.Context, id, ownerUsername string) (*domain.Preset, error) {
	preset, err := scanPreset(s.db.QueryRowContext(ctx,
		`SELECT `+presetColumns+` FROM user_presets WHERE id = ? AND owner_username = ?`,
		id, normalizeOwner(ownerUsername),
	))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get preset: %w", err)
	}
	return preset, nil
}

// GetPresetByID retrieves a preset by its ID regardless of owner.
func (s *Store) GetPresetByID(ctx context.Context, id string) (*domain.Preset, error) {
	preset, err := scanPreset(s.db.QueryRowContext(ctx,
		`SELECT `+presetColumns+` FROM user_presets WHERE id = ?`,
		id,
	))
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get preset by id: %w", err)
	}
	return preset, nil
}

func (s *Store) ListPresetsByOwner(ctx context.Context, ownerUsername string) ([]domain.Preset, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+presetColumns+` FROM user_presets WHERE owner_username = ? ORDER BY created_at DESC`,
		normalizeOwner(ownerUsername),
	)
	if err != nil {
		return nil, fmt.Errorf("list presets: %w", err)
	}
	defer rows.Close()

	presets := make([]domain.Preset, 0)
	for rows.Next() {
		preset, err := scanPreset(rows)
		if err != nil {
			return nil, fmt.Errorf("scan preset: %w", err)
		}
		presets = append(presets, *preset)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate presets: %w", err)
	}
	return presets, nil
}

func (s *Store) UpdatePreset(ctx context.Context, preset *domain.Preset) error {
	preset.OwnerUsername = normalizeOwner(preset.OwnerUsername)
	if preset.Years == nil {
		preset.Years = []int{}
	}
	if preset.Categories == nil {
		preset.Categories = []string{}
	}
	years, err := jsonValue(preset.Years)
	if err != nil {
		return fmt.Errorf("marshal preset years: %w", err)
	}
	categories, err := jsonValue(preset.Categories)
	if err != nil {
		return fmt.Errorf("marshal preset categories: %w", err)
	}
	preset.UpdatedAt = time.Now().UTC()
	result, err := s.db.ExecContext(ctx, `
		UPDATE user_presets SET name = ?, currency = ?, years_json = ?, categories_json = ?,
			enrich_original = ?, include_derived = ?, updated_at = ?
		WHERE id = ? AND owner_username = ?`,
		preset.Name, preset.Currency, years, categories, preset.EnrichOriginal,
		preset.IncludeDerived, preset.UpdatedAt, preset.ID, preset.OwnerUsername,
	)
	if err != nil {
		return fmt.Errorf("update preset: %w", err)
	}
	return requireRowsAffected(result)
}

func (s *Store) DeletePreset(ctx context.Context, id, ownerUsername string) error {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM user_presets WHERE id = ? AND owner_username = ?`,
		id, normalizeOwner(ownerUsername),
	)
	if err != nil {
		return fmt.Errorf("delete preset: %w", err)
	}
	return requireRowsAffected(result)
}

func scanPreset(row interface{ Scan(...any) error }) (*domain.Preset, error) {
	var preset domain.Preset
	var yearsJSON, categoriesJSON string
	err := row.Scan(
		&preset.ID, &preset.OwnerUsername, &preset.Name, &preset.Currency,
		&yearsJSON, &categoriesJSON, &preset.EnrichOriginal, &preset.IncludeDerived,
		&preset.CreatedAt, &preset.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(yearsJSON), &preset.Years); err != nil {
		return nil, fmt.Errorf("unmarshal preset years: %w", err)
	}
	if err := json.Unmarshal([]byte(categoriesJSON), &preset.Categories); err != nil {
		return nil, fmt.Errorf("unmarshal preset categories: %w", err)
	}
	preset.CreatedAt = preset.CreatedAt.UTC()
	preset.UpdatedAt = preset.UpdatedAt.UTC()
	return &preset, nil
}
