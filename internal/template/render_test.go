package template

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResolveName(t *testing.T) {
	if got := ResolveName(Recipient{DisplayName: "Rahul Sharma", Salutation: "Bhai"}); got != "Bhai" {
		t.Fatalf("expected custom salutation, got %q", got)
	}
	if got := ResolveName(Recipient{DisplayName: "Rahul Sharma"}); got != "Rahul" {
		t.Fatalf("expected first name, got %q", got)
	}
	if got := ResolveName(Recipient{DisplayName: "College Friends", IsGroup: true}); got != "everyone" {
		t.Fatalf("expected everyone for group, got %q", got)
	}
	if got := ResolveName(Recipient{DisplayName: "College Friends", Salutation: "team", IsGroup: true}); got != "team" {
		t.Fatalf("expected team for group salutation, got %q", got)
	}
}

func TestRenderVariablesAndSpintax(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.Local)
	tpl := "{Good morning|Happy {{day}}} {{name}} ({{full_name}}) - {{date}}"

	got := Render(tpl, Recipient{DisplayName: "Anita Rao", Salutation: "Anita"}, now)
	if !strings.Contains(got, "Anita (Anita Rao) - Dec 3, 2026") {
		t.Fatalf("unexpected rendered variables: %q", got)
	}
	validPrefixes := []string{"Good morning Anita", "Happy Thursday Anita"}
	matched := slices.ContainsFunc(validPrefixes, func(p string) bool {
		return strings.HasPrefix(got, p)
	})
	if !matched {
		t.Fatalf("expected valid spintax choice, got %q", got)
	}
}

func TestRenderPrompt(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.Local)
	got := RenderPrompt("Sunrise for {{day}} on {{date}}", now)
	if got != "Sunrise for Thursday on Dec 3, 2026" {
		t.Fatalf("unexpected prompt: %q", got)
	}
}
