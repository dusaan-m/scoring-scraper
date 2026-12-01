package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/dusaan-m/scoring-scraper/internal/domain"
)

func TestPresetsCRUDAndCrossUserIsolation(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	base := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	first := &domain.Preset{
		ID: "preset-a", OwnerUsername: " Alice ", Name: "First", Currency: "EUR",
		Years: []int{2023, 2024}, Categories: []string{"Revenue"},
		CreatedAt: base, UpdatedAt: base,
	}
	second := &domain.Preset{
		ID: "preset-b", OwnerUsername: "alice", Name: "Second", Currency: "RSD",
		Years: []int{2024}, Categories: []string{"Profit"},
		CreatedAt: base.Add(time.Hour), UpdatedAt: base.Add(time.Hour),
	}
	other := &domain.Preset{ID: "preset-other", OwnerUsername: "bob", Name: "Other", Currency: "EUR"}
	for _, preset := range []*domain.Preset{first, second, other} {
		if err := s.CreatePreset(ctx, preset); err != nil {
			t.Fatal(err)
		}
	}
	if first.OwnerUsername != "alice" || first.CreatedAt.IsZero() {
		t.Fatalf("preset not normalized/timestamped: %+v", first)
	}
	loaded, err := s.GetPreset(ctx, "preset-a", " ALICE ")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.OwnerUsername != "alice" || !reflect.DeepEqual(loaded.Years, first.Years) ||
		!reflect.DeepEqual(loaded.Categories, first.Categories) {
		t.Fatalf("GetPreset returned wrong data: %+v", loaded)
	}
	if _, err := s.GetPreset(ctx, "preset-a", "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user GetPreset error = %v, want ErrNotFound", err)
	}
	presets, err := s.ListPresetsByOwner(ctx, " ALICE ")
	if err != nil {
		t.Fatal(err)
	}
	if len(presets) != 2 || presets[0].ID != "preset-b" || presets[1].ID != "preset-a" {
		t.Fatalf("owner preset ordering/isolation: %+v", presets)
	}

	unauthorized := *loaded
	unauthorized.Name = "Compromised"
	unauthorized.OwnerUsername = "bob"
	if err := s.UpdatePreset(ctx, &unauthorized); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user UpdatePreset error = %v, want ErrNotFound", err)
	}
	stillOwned, err := s.GetPreset(ctx, "preset-a", "alice")
	if err != nil || stillOwned.Name != "First" {
		t.Fatalf("cross-user update changed preset: preset=%+v err=%v", stillOwned, err)
	}

	loaded.Name = "Updated"
	loaded.Categories = nil
	if err := s.UpdatePreset(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	updated, err := s.GetPreset(ctx, "preset-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Updated" || updated.Categories == nil {
		t.Fatalf("preset update fields/default arrays wrong: %+v", updated)
	}
	if err := s.DeletePreset(ctx, "preset-a", "bob"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user DeletePreset error = %v, want ErrNotFound", err)
	}
	if err := s.DeletePreset(ctx, "preset-a", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePreset(ctx, "preset-a", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing DeletePreset error = %v, want ErrNotFound", err)
	}
	if err := s.UpdatePreset(ctx, &domain.Preset{ID: "missing", OwnerUsername: "alice"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UpdatePreset error = %v, want ErrNotFound", err)
	}
}

func TestGetPresetByID(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	preset := &domain.Preset{
		ID:            "preset-lookup",
		OwnerUsername: "Bob",
		Name:          "Custom Lookup",
		Currency:      "EUR",
		Years:         []int{2024},
		Categories:    []string{"Scoring"},
	}
	if err := s.CreatePreset(ctx, preset); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetPresetByID(ctx, "preset-lookup")
	if err != nil {
		t.Fatalf("GetPresetByID() error = %v", err)
	}
	if got.ID != "preset-lookup" || got.OwnerUsername != "bob" || got.Name != "Custom Lookup" {
		t.Fatalf("GetPresetByID() = %+v", got)
	}
	if _, err := s.GetPresetByID(ctx, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPresetByID(missing) error = %v, want ErrNotFound", err)
	}
}
