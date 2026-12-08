package compose

import (
	"strings"
	"testing"
)

func TestBuildGlossaryInUserForSmallDictionary(t *testing.T) {
	base := Input{
		Task:         Transcribe,
		Cleanup:      true,
		MainLanguage: "zh",
		Text:         "我今天用 sglang 跑了 utter 的测试。",
		Glossary: []Term{
			{Term: "SGLang", Aliases: []string{"sglang"}},
			{Term: "Utter", Aliases: []string{"utter"}},
		},
	}

	// Default behavior preserves glossary in system prompt for <= GlossaryAllUpTo.
	def, err := Build(base)
	if err != nil {
		t.Fatalf("Build(default): %v", err)
	}
	if def.Glossary != "" {
		t.Fatalf("default Build put glossary in User (%q), want empty", def.Glossary)
	}
	if !strings.Contains(def.System, "SGLang") || strings.Contains(def.User, "<glossary>") {
		t.Fatalf("default Build placed glossary unexpectedly:\nSystem: %s\nUser: %s", def.System, def.User)
	}

	// GlossaryInUser=true puts <glossary> in User even for small dictionaries so
	// pinned-system-prompt local models (voxt_polish_cpp) receive it.
	inUser := base
	inUser.GlossaryInUser = true
	out, err := Build(inUser)
	if err != nil {
		t.Fatalf("Build(GlossaryInUser): %v", err)
	}
	if !strings.Contains(out.Glossary, "<glossary>") || !strings.Contains(out.Glossary, "SGLang") || !strings.Contains(out.Glossary, "Utter") {
		t.Fatalf("expected <glossary> block with terms, got: %q", out.Glossary)
	}
	if !strings.Contains(out.User, "<glossary>") || !strings.Contains(out.User, "SGLang") {
		t.Fatalf("expected User message to include <glossary>, got: %q", out.User)
	}

	parts, err := BuildParts(inUser)
	if err != nil {
		t.Fatalf("BuildParts(GlossaryInUser): %v", err)
	}
	if len(parts) == 0 || !strings.Contains(parts[0].User, "<glossary>") {
		t.Fatalf("expected BuildParts user message to include <glossary>, got: %+v", parts)
	}
}
