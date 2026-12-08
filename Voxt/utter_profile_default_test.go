//go:build !utter

package main

import (
	"testing"

	"github.com/sgl-project/sglang-omni/Voxt/internal/datadir"
	"github.com/sgl-project/sglang-omni/Voxt/internal/logs"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store/sqlitestore"
)

// TestDefaultProfileFileNames ensures non-Utter builds keep the upstream
// VoxtNew storage and filename conventions unchanged.
func TestDefaultProfileFileNames(t *testing.T) {
	if got := appStorageName(); got != "VoxtNew" {
		t.Fatalf("appStorageName() = %q, want VoxtNew", got)
	}
	if sqlitestore.FileName != "voxtnew.db" {
		t.Fatalf("sqlitestore.FileName = %q, want voxtnew.db", sqlitestore.FileName)
	}
	if datadir.BeforeImport != "voxtnew.db.before-import" {
		t.Fatalf("datadir.BeforeImport = %q, want voxtnew.db.before-import", datadir.BeforeImport)
	}
	if logs.FileName != "voxtnew.log" {
		t.Fatalf("logs.FileName = %q, want voxtnew.log", logs.FileName)
	}
	if utterFileSlug != "voxtnew" {
		t.Fatalf("utterFileSlug = %q, want voxtnew", utterFileSlug)
	}
	a := &app{}
	if got := a.polishModelsModel(); got != nil {
		t.Fatalf("polishModelsModel() in non-Utter build = %+v, want nil", got)
	}
}
