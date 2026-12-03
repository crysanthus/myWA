package template

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"time"
)

// Recipient holds personalization inputs for a single target.
type Recipient struct {
	DisplayName string
	Salutation  string
	IsGroup     bool
}

var spintaxRe = regexp.MustCompile(`\{([^{}]+)\}`)

// Render resolves template variables ({{name}}, {{full_name}}, {{day}}, {{date}})
// and single-brace spintax ({Option A|Option B|Option C}) for a recipient.
func Render(body string, rec Recipient, now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	name := ResolveName(rec)
	fullName := strings.TrimSpace(rec.DisplayName)
	if fullName == "" {
		fullName = name
	}

	replacer := strings.NewReplacer(
		"{{name}}", name,
		"{{full_name}}", fullName,
		"{{day}}", now.Format("Monday"),
		"{{date}}", now.Format("Jan 2, 2006"),
	)
	// Resolve double-brace placeholders first so spintax won't touch them.
	out := replacer.Replace(body)

	// Resolve single-brace spintax groups containing '|'.
	out = spintaxRe.ReplaceAllStringFunc(out, func(match string) string {
		inner := match[1 : len(match)-1]
		if !strings.Contains(inner, "|") {
			return match
		}
		parts := strings.Split(inner, "|")
		return strings.TrimSpace(parts[rand.IntN(len(parts))])
	})

	return out
}

// RenderPrompt substitutes {{day}} and {{date}} in an AI image prompt.
func RenderPrompt(prompt string, now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	replacer := strings.NewReplacer(
		"{{day}}", now.Format("Monday"),
		"{{date}}", now.Format("Jan 2, 2006"),
	)
	return replacer.Replace(prompt)
}

// ResolveName returns the personalized salutation or inferred first name.
func ResolveName(rec Recipient) string {
	if sal := strings.TrimSpace(rec.Salutation); sal != "" {
		return sal
	}
	if rec.IsGroup {
		return "everyone"
	}
	disp := strings.TrimSpace(rec.DisplayName)
	if disp == "" {
		return "friend"
	}
	fields := strings.Fields(disp)
	if len(fields) > 0 {
		return fields[0]
	}
	return disp
}
