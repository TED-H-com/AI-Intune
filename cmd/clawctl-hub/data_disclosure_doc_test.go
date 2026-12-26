package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The reference documents state how many categories the data disclosure has
// and how many tables they cover. Both numbers follow the declarations.
func TestDataDisclosureCountsInDocuments(t *testing.T) {
	categories, tables := len(operator.DataCategoryKeys()), len(store.MachineDataTables())
	for path, format := range map[string]string{
		"../../docs/API-SURFACE.md":                  "%d data categories cover the %d tables that store `machine_id`",
		"../../docs/INTUNE-COVERAGE-MATRIX.md":       "%d data categories cover the %d tables that store `machine_id`",
		"../../docs/CONTROL-PLANE-CONTRACT.md":       "%d categories of data cover %d tables that store `machine_id`",
		"../../docs/API-SURFACE.zh-TW.md":            "%d 類資料涵蓋 %d 張存著 `machine_id` 的表",
		"../../docs/INTUNE-COVERAGE-MATRIX.zh-TW.md": "%d 類資料涵蓋 %d 張存著 `machine_id` 的表",
		"../../docs/CONTROL-PLANE-CONTRACT.zh-TW.md": "%d 類資料涵蓋 %d 張存著 `machine_id` 的表",
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(format, categories, tables); strings.Count(string(raw), want) != 1 {
			t.Errorf("%s must say once: %s", path, want)
		}
	}
}
