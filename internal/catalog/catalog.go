package catalog

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed word_centers.json
var wordCentersJSON []byte

//go:embed categories.json
var categoriesJSON []byte

type WordCenter struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
}

type Category struct {
	ID    int    `json:"id"`
	Code  string `json:"code"`
	Label string `json:"label"`
}

type Catalog struct {
	Centers        []WordCenter
	CentersByID    map[int]WordCenter
	Categories     []Category
	CategoriesCode map[string]Category
}

func Load() (*Catalog, error) {
	var centers []WordCenter
	if err := json.Unmarshal(wordCentersJSON, &centers); err != nil {
		return nil, fmt.Errorf("parse word_centers.json: %w", err)
	}
	var categories []Category
	if err := json.Unmarshal(categoriesJSON, &categories); err != nil {
		return nil, fmt.Errorf("parse categories.json: %w", err)
	}

	slices.SortFunc(centers, func(a, b WordCenter) int {
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	byID := make(map[int]WordCenter, len(centers))
	for i := range centers {
		centers[i].Name = strings.TrimSpace(centers[i].Name)
		centers[i].Location = strings.TrimSpace(centers[i].Location)
		byID[centers[i].ID] = centers[i]
	}

	byCode := make(map[string]Category, len(categories))
	for _, cat := range categories {
		byCode[cat.Code] = cat
	}

	return &Catalog{
		Centers:        centers,
		CentersByID:    byID,
		Categories:     categories,
		CategoriesCode: byCode,
	}, nil
}

func (c *Catalog) CenterName(id int) string {
	if w, ok := c.CentersByID[id]; ok {
		return w.Name
	}
	return fmt.Sprintf("WORD #%d", id)
}

func (c *Catalog) ValidCenter(id int) bool {
	_, ok := c.CentersByID[id]
	return ok
}

func (c *Catalog) ValidCategory(code string) bool {
	_, ok := c.CategoriesCode[code]
	return ok
}

// AllCenterIDs returns a fresh slice of all known WORD organization IDs.
func (c *Catalog) AllCenterIDs() []int {
	ids := make([]int, len(c.Centers))
	for i, w := range c.Centers {
		ids[i] = w.ID
	}
	return ids
}
