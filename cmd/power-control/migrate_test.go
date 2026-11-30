package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveTargetVersion(t *testing.T) {
	const latest = 4
	tests := []struct {
		step    string
		want    uint
		wantErr bool
	}{
		{step: "latest", want: latest},
		{step: "LATEST", want: latest},
		{step: "0", want: 0},
		{step: "4", want: 4},
		{step: "5", wantErr: true},
		{step: "newest", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.step, func(t *testing.T) {
			got, err := resolveTargetVersion(tt.step, latest)
			if tt.wantErr {
				if err == nil {
					t.Errorf("resolveTargetVersion(%q) = %d, want error", tt.step, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveTargetVersion(%q) unexpected error: %v", tt.step, err)
			}
			if got != tt.want {
				t.Errorf("resolveTargetVersion(%q) = %d, want %d", tt.step, got, tt.want)
			}
		})
	}
}

func TestLatestMigrationVersion(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"1_a.up.sql", "2_b.up.sql", "10_c.up.sql"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("SELECT 1;"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got, err := latestMigrationVersion(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != 10 {
		t.Errorf("latestMigrationVersion() = %d, want 10", got)
	}
}
