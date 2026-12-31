package model

import (
	"errors"
	"fmt"
	"regexp"
)

// Placement describes the rules a stack keeps across changes of node.
type Placement struct {
	Strategy   string            `yaml:"strategy,omitempty" json:"strategy,omitempty"`
	Require    map[string]string `yaml:"require,omitempty" json:"require,omitempty"`
	Prefer     map[string]string `yaml:"prefer,omitempty" json:"prefer,omitempty"`
	PreferWith []string          `yaml:"prefer_with,omitempty" json:"prefer_with,omitempty"`
	AvoidWith  []string          `yaml:"avoid_with,omitempty" json:"avoid_with,omitempty"`
}

var labelName = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$")

// Validate checks the placement rules before saving a stack.
func (p Placement) Validate(stack string) error {
	switch p.Strategy {
	case "", "balanced", "consolidate", "spread", "performance":
	default:
		return errors.New("placement.strategy must be balanced, consolidate, spread or performance")
	}
	for _, labels := range []map[string]string{p.Require, p.Prefer} {
		for k, v := range labels {
			if !labelName.MatchString(k) || !labelName.MatchString(v) {
				return errors.New("label names and values need 1 to 32 lowercase letters, digits or internal hyphens")
			}
			if required, ok := p.Require[k]; ok && v != required {
				return fmt.Errorf("the preferred label %s contradicts the required one", k)
			}
		}
	}
	seen := map[string]bool{stack: true}
	for _, names := range [][]string{p.PreferWith, p.AvoidWith} {
		for _, name := range names {
			if !labelName.MatchString(name) || seen[name] {
				return errors.New("placement needs distinct names of other stacks")
			}
			seen[name] = true
		}
	}
	return nil
}
