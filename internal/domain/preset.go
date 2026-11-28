package domain

import "time"

type Preset struct {
	ID             string    `json:"id"`
	OwnerUsername  string    `json:"owner_username"`
	Name           string    `json:"name"`
	Currency       string    `json:"currency"`
	Years          []int     `json:"years"`
	Categories     []string  `json:"categories"`
	EnrichOriginal bool      `json:"enrich_original"`
	IncludeDerived bool      `json:"include_derived"`
	BuiltIn        bool      `json:"built_in"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}
