package charter

import (
	"bytes"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// PersonalityOverlay holds optional, strictly non-authoritative styling and
// visual skin metadata loaded from a separate YAML file (never inside
// charter.yaml). It can never modify tools, permissions, territory globs,
// model slugs, budgets, or constraints.
type PersonalityOverlay struct {
	DisplayName string   `yaml:"display_name,omitempty" json:"display_name,omitempty"`
	Skin        string   `yaml:"skin,omitempty" json:"skin,omitempty"`
	Voice       string   `yaml:"voice,omitempty" json:"voice,omitempty"`
	Greeting    string   `yaml:"greeting,omitempty" json:"greeting,omitempty"`
	StyleNotes  []string `yaml:"style_notes,omitempty" json:"style_notes,omitempty"`
}

// ParsePersonality strictly decodes a separate personality overlay YAML file.
// Any unknown field (such as tools, territory, permissions, forbidden, model,
// or budget), duplicate key, multi-document YAML, control character, Markdown
// heading, or YAML frontmatter delimiter is rejected with ErrInvalidPersonality.
func ParsePersonality(data []byte) (PersonalityOverlay, error) {
	if _, err := parseStrictYAMLMapping(data, ErrInvalidPersonality); err != nil {
		return PersonalityOverlay{}, err
	}
	var p PersonalityOverlay
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&p); err != nil {
		return PersonalityOverlay{}, fmt.Errorf("%w: %v", ErrInvalidPersonality, err)
	}
	if err := p.Validate(); err != nil {
		return PersonalityOverlay{}, err
	}
	return p, nil
}

// LoadPersonalityFile reads and strictly validates a separate personality YAML file.
func LoadPersonalityFile(path string) (PersonalityOverlay, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return PersonalityOverlay{}, fmt.Errorf("%w: reading %s: %v", ErrInvalidPersonality, path, err)
	}
	return ParsePersonality(data)
}

// Validate checks that every populated personality field is safe plain text
// that cannot break YAML frontmatter or spoof RTCC Markdown headings.
func (p PersonalityOverlay) Validate() error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{"display_name", p.DisplayName},
		{"skin", p.Skin},
		{"voice", p.Voice},
		{"greeting", p.Greeting},
	} {
		if field.value == "" {
			continue
		}
		if err := validateSafeText(field.name, field.value, true); err != nil {
			return err
		}
	}
	seen := make(map[string]bool, len(p.StyleNotes))
	for i, note := range p.StyleNotes {
		if err := validateSafeText(fmt.Sprintf("style_notes[%d]", i), note, true); err != nil {
			return err
		}
		trimmed := strings.TrimSpace(note)
		if seen[trimmed] {
			return fmt.Errorf("%w: duplicate style_notes entry %q", ErrInvalidPersonality, trimmed)
		}
		seen[trimmed] = true
	}
	return nil
}

func (p *PersonalityOverlay) renderLines() []string {
	if p == nil {
		return nil
	}
	var lines []string
	if v := strings.TrimSpace(p.DisplayName); v != "" {
		lines = append(lines, fmt.Sprintf("Display name: %s", v))
	}
	if v := strings.TrimSpace(p.Skin); v != "" {
		lines = append(lines, fmt.Sprintf("Skin: %s", v))
	}
	if v := strings.TrimSpace(p.Voice); v != "" {
		lines = append(lines, fmt.Sprintf("Voice: %s", v))
	}
	if v := strings.TrimSpace(p.Greeting); v != "" {
		lines = append(lines, fmt.Sprintf("Greeting: %s", v))
	}
	for _, note := range p.StyleNotes {
		if v := strings.TrimSpace(note); v != "" {
			lines = append(lines, v)
		}
	}
	return lines
}
