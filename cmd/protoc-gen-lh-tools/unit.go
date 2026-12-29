package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

// unit is what a unit's registry is checked against: the id and capabilities of its manifest
// (lifeholder.unit.yaml, ADR 0001 §2). Only these two fields are read; the host checks the rest.
type unit struct {
	ID           string   `yaml:"id"`
	Capabilities []string `yaml:"capabilities"`
}

// unitID is the module name rule (ADR 0001 §1).
var unitID = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// mailCapability is the manifest capability that lets a unit's tools read the owner's mail (ADR
// 0001 §7).
const mailCapability = "mail"

// readUnit reads the manifest at path.
func readUnit(path string) (*unit, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	var u unit
	if err := yaml.Unmarshal(b, &u); err != nil {
		return nil, fmt.Errorf("manifest %s: %w", path, err)
	}
	if !unitID.MatchString(u.ID) {
		return nil, fmt.Errorf("manifest %s: id %q must match %s", path, u.ID, unitID)
	}
	return &u, nil
}

func (u *unit) mail() bool { return slices.Contains(u.Capabilities, mailCapability) }
