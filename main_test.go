package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunGenDomainSpecFlow_RequiresDBGate(t *testing.T) {
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0755); err != nil {
		t.Fatalf("MkdirAll templates: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "templates", "plain.tmpl"), []byte("package plain\n"), 0644); err != nil {
		t.Fatalf("write plain.tmpl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "templates", "db_only.tmpl"), []byte("package dbonly\n"), 0644); err != nil {
		t.Fatalf("write db_only.tmpl: %v", err)
	}

	spec := &DomainSpec{
		Layers: []DomainSpecLayer{
			{ID: "plain", Template: "plain", Dest: "internal/{{.DomainLower}}/plain.go"},
			{ID: "db_only", Template: "db_only", Dest: "internal/{{.DomainLower}}/db_only.go", RequiresDB: true},
		},
	}

	// UseDB=false: the db_only layer must be skipped, the plain layer must not be.
	runGenDomainSpecFlow(spec, dir, "example.com/svc", "svc", "std", "billing", false, false, false)

	if _, err := os.Stat(filepath.Join(dir, "internal", "billing", "plain.go")); err != nil {
		t.Fatalf("expected plain.go to be generated regardless of UseDB: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "billing", "db_only.go")); !os.IsNotExist(err) {
		t.Fatalf("expected db_only.go to be skipped when UseDB is false, stat err = %v", err)
	}

	// UseDB=true: the db_only layer must now be generated.
	runGenDomainSpecFlow(spec, dir, "example.com/svc", "svc", "std", "shipping", true, false, false)

	if _, err := os.Stat(filepath.Join(dir, "internal", "shipping", "db_only.go")); err != nil {
		t.Fatalf("expected db_only.go to be generated when UseDB is true: %v", err)
	}
}

func TestRunGranularDomainSpecFlow_RequiresDBGate(t *testing.T) {
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0755); err != nil {
		t.Fatalf("MkdirAll templates: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "templates", "db_only.tmpl"), []byte("package dbonly\n"), 0644); err != nil {
		t.Fatalf("write db_only.tmpl: %v", err)
	}

	spec := &DomainSpec{
		Layers: []DomainSpecLayer{
			{ID: "db_only", Template: "db_only", Dest: "internal/{{.DomainLower}}/db_only.go", RequiresDB: true},
		},
	}

	// UseDB=false: granular regen of the gated layer must produce no file.
	runGranularDomainSpecFlow(spec, dir, "example.com/svc", "svc", "std", "billing", "db_only", false, false, false)
	if _, err := os.Stat(filepath.Join(dir, "internal", "billing", "db_only.go")); !os.IsNotExist(err) {
		t.Fatalf("expected db_only.go to be skipped when UseDB is false, stat err = %v", err)
	}

	// UseDB=true: it must now be generated.
	runGranularDomainSpecFlow(spec, dir, "example.com/svc", "svc", "std", "billing", "db_only", true, false, false)
	if _, err := os.Stat(filepath.Join(dir, "internal", "billing", "db_only.go")); err != nil {
		t.Fatalf("expected db_only.go to be generated when UseDB is true: %v", err)
	}
}

func TestDomainConfigCarriesUseESB(t *testing.T) {
	dir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0755); err != nil {
		t.Fatalf("MkdirAll templates: %v", err)
	}
	// Template renders .UseESB directly so the test can assert on file content.
	if err := os.WriteFile(filepath.Join(dir, "templates", "esb_flag.tmpl"), []byte("useESB={{.UseESB}}\n"), 0644); err != nil {
		t.Fatalf("write esb_flag.tmpl: %v", err)
	}

	spec := &DomainSpec{
		Layers: []DomainSpecLayer{
			{ID: "esb_flag", Template: "esb_flag", Dest: "internal/{{.DomainLower}}/esb_flag.go"},
		},
	}

	runGenDomainSpecFlow(spec, dir, "example.com/svc", "svc", "std", "billing", false, false, true)

	got, err := os.ReadFile(filepath.Join(dir, "internal", "billing", "esb_flag.go"))
	if err != nil {
		t.Fatalf("expected esb_flag.go to be generated: %v", err)
	}
	if string(got) != "useESB=true\n" {
		t.Fatalf("expected DomainConfig.UseESB to render true, got %q", string(got))
	}
}
