package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Check both locales against the same inventory the Hub returns.
func TestDataDisclosureCountsInDocuments(t *testing.T) {
	d, err := operator.New(boundaryStore(t)).DataDisclosure(store.DefaultRetention(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"API-SURFACE", "API-SURFACE.zh-TW",
		"INTUNE-COVERAGE-MATRIX", "INTUNE-COVERAGE-MATRIX.zh-TW",
		"CONTROL-PLANE-CONTRACT", "CONTROL-PLANE-CONTRACT.zh-TW",
		"FEATURE-INVENTORY", "FEATURE-INVENTORY.zh-TW",
		"OPERATOR-GUIDE",
	} {
		path := "../../docs/" + name + ".md"
		format := "%d data categories cover %d tables with device data. In %d categories, some or all rows expire by age."
		if strings.HasSuffix(name, ".zh-TW") {
			format = "%d 類資料涵蓋 %d 張存有裝置資料的表，其中 %d 類會按時間清除部分或全部資料。"
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(format, len(d.Categories), d.Tables, d.Timed); strings.Count(string(raw), want) != 1 {
			t.Errorf("%s must say once: %s", path, want)
		}
	}
}
