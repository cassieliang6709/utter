package session

import (
	"context"
	"strings"
	"testing"

	"github.com/sgl-project/sglang-omni/Voxt/internal/compose"
	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store"
)

type glossaryUserLLMStub struct {
	lastReq llm.Request
}

func (g *glossaryUserLLMStub) GlossaryInUser() bool { return true }

func (g *glossaryUserLLMStub) Chat(_ context.Context, req llm.Request) (llm.Response, error) {
	g.lastReq = req
	return llm.Response{Text: "<output>ok</output>"}, nil
}

func TestTranscribeInputPassesGlossaryInUserForPinnedSystemLLM(t *testing.T) {
	stub := &glossaryUserLLMStub{}
	s := settings.Defaults()
	s.Dictionary.Enabled = true
	s.Dictionary.Glossary = true

	done := make(chan struct{})
	close(done)
	r := &run{
		ctx:      context.Background(),
		m:        &Manager{cfg: Config{Locale: func() string { return "zh-Hans" }}},
		settings: s,
		sc:       sceneState{done: done},
		terms: []store.Term{
			{Term: "Utter", Aliases: []string{"阿特"}, Enabled: true},
			{Term: "Qwen3", Enabled: true},
		},
		svc: Services{LLM: stub},
	}

	in := r.transcribeInput("我用阿特测试模型")
	if !in.GlossaryInUser {
		t.Fatal("transcribeInput().GlossaryInUser = false, want true for glossaryInUserLLM")
	}
	out, err := compose.Build(in)
	if err != nil {
		t.Fatalf("compose.Build: %v", err)
	}
	if !strings.Contains(out.User, "<glossary>") || !strings.Contains(out.User, "Utter") || !strings.Contains(out.User, "Qwen3") {
		t.Fatalf("expected User prompt to carry <glossary>, got:\n%s", out.User)
	}
}
