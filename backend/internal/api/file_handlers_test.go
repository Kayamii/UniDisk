package api

import (
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	ok := []string{
		"report.pdf",
		"My Photos",
		".hidden",
		"..double-dot-prefix",
		"файл.txt",
		"emoji 📁",
		strings.Repeat("a", maxNameBytes),
	}
	for _, name := range ok {
		if err := validateName(name); err != nil {
			t.Errorf("validateName(%q) = %v, want nil", name, err)
		}
	}

	bad := []string{
		"",
		"   ",
		".",
		"..",
		"../escape",
		"a/b",
		`a\b`,
		"nul\x00byte",
		"new\nline",
		"del\x7f",
		strings.Repeat("a", maxNameBytes+1),
	}
	for _, name := range bad {
		if err := validateName(name); err == nil {
			t.Errorf("validateName(%q) = nil, want an error", name)
		}
	}
}
