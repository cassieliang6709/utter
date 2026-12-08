package uitext

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/local"
)

func TestResponsesOnlyText(t *testing.T) {
	msg, more := ModelErrorText(&llm.Error{Code: llm.CodeResponsesOnly, Status: 404})
	if !strings.Contains(msg, "API format") || !strings.Contains(more, llm.CodeResponsesOnly) {
		t.Errorf("%q, %q", msg, more)
	}
}

func TestModelErrorTextForTranslator(t *testing.T) {
	translator := i18n.NewTranslator("zh-Hans")
	msg, more := ModelErrorTextFor(translator, local.ErrNotInstalled)
	if msg != translator.T("The model is not installed.") || more != local.ErrNotInstalled.Error() {
		t.Fatalf("translator error text: %q, %q", msg, more)
	}
	speechErr := &asr.Error{Kind: asr.KindConfig, Provider: "omni", Detail: "no model directory", Err: fmt.Errorf("%w: gone", local.ErrNotInstalled)}
	msg, _ = ModelErrorTextFor(translator, speechErr)
	want := translator.T("The speech model files are missing. Download it again in Settings → Speech models.")
	if msg != want {
		t.Fatalf("missing speech model text = %q, want %q", msg, want)
	}
}

func TestPlanErrorTexts(t *testing.T) {
	for code, want := range map[string]string{
		llm.CodeSignIn:      "Sign in again",
		llm.CodeUsageLimit:  "usage limit",
		llm.CodeNotEligible: "cannot use Codex",
	} {
		if msg, _ := ModelErrorText(&llm.Error{Code: code}); !strings.Contains(msg, want) {
			t.Errorf("%s: %q", code, msg)
		}
	}
}
